package hostedaccounts_test

import (
	"testing"

	"connectrpc.com/connect"
	hostedpb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	domain "github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func portalBoard(t *testing.T, f rpcFixture, accountID int64) int64 {
	t.Helper()
	ctx := t.Context()
	identifier := uuid.NewString()
	var discovery, device, tank, module, board int64
	require.NoError(t, f.db.QueryRowContext(ctx, `INSERT INTO discovered_device(org_id,device_identifier,ip_address,port,url_scheme,driver_name,device_class) VALUES($1,$2,'192.0.2.1','9095','http','proto',2) RETURNING id`, f.org, identifier).Scan(&discovery))
	require.NoError(t, f.db.QueryRowContext(ctx, `INSERT INTO device(org_id,device_identifier,discovered_device_id,mac_address) VALUES($1,$2,$3,'02:00:00:00:00:99') RETURNING id`, f.org, identifier, discovery).Scan(&device))
	_, err := f.db.ExecContext(ctx, `INSERT INTO container_inventory(device_id,org_id,observed_at) VALUES($1,$2,now())`, device, f.org)
	require.NoError(t, err)
	require.NoError(t, f.db.QueryRowContext(ctx, `INSERT INTO container_tank(device_id,position,first_seen_at,last_seen_at) VALUES($1,1,now(),now()) RETURNING id`, device).Scan(&tank))
	require.NoError(t, f.db.QueryRowContext(ctx, `INSERT INTO container_module(tank_id,position,reported_id,first_seen_at,last_seen_at) VALUES($1,1,'module',now(),now()) RETURNING id`, tank).Scan(&module))
	require.NoError(t, f.db.QueryRowContext(ctx, `INSERT INTO hashboard(org_id,first_seen_at,last_seen_at) VALUES($1,now(),now()) RETURNING id`, f.org).Scan(&board))
	_, err = f.db.ExecContext(ctx, `INSERT INTO hashboard_installation(hashboard_id,module_id,position,installed_at,last_seen_at,metadata) VALUES($1,$2,1,now(),now(),'{"macAddress":"02:00:00:00:00:01"}')`, board, module)
	require.NoError(t, err)
	_, err = f.db.ExecContext(ctx, `INSERT INTO hashboard_slot(module_id,hashboard_id,position,occupancy,observed_at) VALUES($1,$2,1,'occupied',now()),($1,NULL,2,'empty',now()),($1,NULL,3,'empty',now())`, module, board)
	require.NoError(t, err)
	for _, statement := range []string{
		`UPDATE container_module SET last_seen_at=(SELECT observed_at FROM container_inventory WHERE device_id=$1) WHERE id=$2`,
		`UPDATE hashboard_slot SET observed_at=(SELECT observed_at FROM container_inventory WHERE device_id=$1) WHERE module_id=$2`,
		`INSERT INTO hashboard_observation(hashboard_id,device_id,last_seen_at) SELECT hashboard_id,$1,now() FROM hashboard_installation WHERE module_id=$2 AND removed_at IS NULL`,
	} {
		_, err := f.db.ExecContext(ctx, statement, device, module)
		require.NoError(t, err)
	}
	require.NoError(t, sqlc.New(f.db).EnsureDeviceWriteFences(ctx, []int64{device}))
	_, err = f.db.ExecContext(ctx, `INSERT INTO container_mining_group_state(device_id,organization_id,observed,observed_at) VALUES($1,$2,'{"supported":true,"enabled":true,"max_groups":4}',now())`, device, f.org)
	require.NoError(t, err)

	_, err = f.db.ExecContext(ctx, `INSERT INTO hosted_account_asset(organization_id,kind,asset_id,device_id,hashboard_id,client_id) VALUES($1,7,$2,$3,$2,$4)`, f.org, board, device, accountID)
	require.NoError(t, err)
	return board
}

func TestPortalInventoryReadKey(t *testing.T) {
	f := newRPCFixture(t)
	account := f.account(t, "Portal inventory", f.host, domain.AllCapabilities)
	portalBoard(t, f, account.ID)
	key, err := f.client.CreateAccountKey(t.Context(), rpcRequest(&hostedpb.CreateAccountKeyRequest{AccountId: account.AccountID, Name: "Read", Capabilities: 1}, f.cookie, account.AccountID))
	require.NoError(t, err)
	response, err := f.client.ListAccountAssets(t.Context(), keyRequest(&hostedpb.ListAccountAssetsRequest{AccountId: account.AccountID, HashboardsOnly: true}, key.Msg.Secret, account.AccountID))
	require.NoError(t, err)
	require.NotEmpty(t, response.Msg.Assets)
	_, err = f.client.ListAccountAssets(t.Context(), keyRequest(&hostedpb.ListAccountAssetsRequest{AccountId: account.AccountID, OwnerAccountId: &account.AccountID}, key.Msg.Secret, account.AccountID))
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	_, err = f.client.ReplaceAccountHashboard(t.Context(), keyRequest(&hostedpb.ReplaceAccountHashboardRequest{AccountId: account.AccountID}, key.Msg.Secret, account.AccountID))
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
}
