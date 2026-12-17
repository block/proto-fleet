package hostedaccounts_test

import (
	"sync"
	"testing"

	"connectrpc.com/connect"
	hostedpb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/poolconfigurations/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	domain "github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/block/proto-fleet/server/migrations"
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

func TestPortalPoolSubmissionReplayAndIsolation(t *testing.T) {
	f := newRPCFixture(t)
	account := f.account(t, "Portal", f.host, domain.AllCapabilities)
	board := portalBoard(t, f, account.ID)
	key, err := f.client.CreateAccountKey(t.Context(), rpcRequest(&hostedpb.CreateAccountKeyRequest{AccountId: account.AccountID, Name: "Portal", Capabilities: 7}, f.cookie, account.AccountID))
	require.NoError(t, err)
	request := &pb.SetHashboardPoolsRequest{AccountId: account.AccountID, RequestId: uuid.NewString(), HashboardIds: []int64{board}, Pools: []*pb.HashboardPoolInput{{Url: "stratum+tcp://pool.example.com:3333", Username: "customer", Password: "secret"}}}
	result, err := f.configurations.SetHashboardPools(t.Context(), keyRequest(request, key.Msg.Secret, account.AccountID))
	require.NoError(t, err)
	require.NotEmpty(t, result.Msg.OperationId)
	again, err := f.configurations.SetHashboardPools(t.Context(), keyRequest(request, key.Msg.Secret, account.AccountID))
	require.NoError(t, err)
	require.Equal(t, result.Msg.OperationId, again.Msg.OperationId)
	var configs, defaults int
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT count(*),count(*) FILTER (WHERE is_default) FROM pool_configuration WHERE account_id=$1`, account.ID).Scan(&configs, &defaults))
	require.Equal(t, 1, configs)
	require.Zero(t, defaults)
	status, err := f.configurations.GetHashboardPoolStatus(t.Context(), keyRequest(&pb.GetHashboardPoolStatusRequest{AccountId: account.AccountID, HashboardIds: []int64{board}}, key.Msg.Secret, account.AccountID))
	require.NoError(t, err)
	require.Len(t, status.Msg.Boards, 1)
	require.Equal(t, "pending", status.Msg.Boards[0].State)
	require.Equal(t, result.Msg.OperationId, status.Msg.Boards[0].OperationId)
	require.Len(t, status.Msg.Boards[0].Expected, 1)
	require.NotContains(t, string(mustProtoJSON(t, status.Msg)), "secret")
	request.Pools[0].Password = "changed"
	_, err = f.configurations.SetHashboardPools(t.Context(), keyRequest(request, key.Msg.Secret, account.AccountID))
	require.Equal(t, connect.CodeAlreadyExists, connect.CodeOf(err))
	request.RequestId = uuid.NewString()
	request.HashboardIds = append(request.HashboardIds, 9223372036854775807)
	_, err = f.configurations.SetHashboardPools(t.Context(), keyRequest(request, key.Msg.Secret, account.AccountID))
	require.Error(t, err)
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM pool_configuration WHERE account_id=$1`, account.ID).Scan(&configs))
	require.Equal(t, 1, configs)
	readKey, err := f.client.CreateAccountKey(t.Context(), rpcRequest(&hostedpb.CreateAccountKeyRequest{AccountId: account.AccountID, Name: "Read", Capabilities: 1}, f.cookie, account.AccountID))
	require.NoError(t, err)
	request.HashboardIds = []int64{board}
	_, err = f.configurations.SetHashboardPools(t.Context(), keyRequest(request, readKey.Msg.Secret, account.AccountID))
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	_, err = f.configurations.GetOperation(t.Context(), keyRequest(&pb.GetOperationRequest{AccountId: account.AccountID, OperationId: result.Msg.OperationId}, readKey.Msg.Secret, account.AccountID))
	require.NoError(t, err)
	down, err := migrations.Current.ReadFile("current/001126_shared_portal_hashboard_pools.down.sql")
	require.NoError(t, err)
	_, err = f.db.ExecContext(t.Context(), string(down))
	require.ErrorContains(t, err, "portal pool history")
}

func TestPortalConcurrentReplayAndAccountBoundaries(t *testing.T) {
	f := newRPCFixture(t)
	account := f.account(t, "Portal concurrent", f.host, domain.AllCapabilities)
	sibling := f.account(t, "Other customer", f.host, domain.AllCapabilities)
	first, second := portalBoard(t, f, account.ID), portalBoard(t, f, account.ID)
	foreign := portalBoard(t, f, sibling.ID)
	key, err := f.client.CreateAccountKey(t.Context(), rpcRequest(&hostedpb.CreateAccountKeyRequest{AccountId: account.AccountID, Name: "Portal", Capabilities: 7}, f.cookie, account.AccountID))
	require.NoError(t, err)
	request := &pb.SetHashboardPoolsRequest{AccountId: account.AccountID, RequestId: uuid.NewString(), HashboardIds: []int64{first, second}, Pools: []*pb.HashboardPoolInput{{Url: "stratum+tcp://pool.example.com", Username: "payout"}}}
	var wg sync.WaitGroup
	results, failures := make([]string, 4), make([]error, 4)
	for i := range results {
		wg.Go(func() {
			req := &pb.SetHashboardPoolsRequest{AccountId: request.AccountId, RequestId: request.RequestId, HashboardIds: request.HashboardIds, Pools: request.Pools}
			if i%2 == 1 {
				req.HashboardIds = []int64{second, first}
			}
			response, err := f.configurations.SetHashboardPools(t.Context(), keyRequest(req, key.Msg.Secret, account.AccountID))
			failures[i] = err
			if err == nil {
				results[i] = response.Msg.OperationId
			}
		})
	}
	wg.Wait()
	for i, err := range failures {
		require.NoError(t, err)
		require.Equal(t, results[0], results[i])
	}
	var configs int
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM pool_configuration WHERE account_id=$1`, account.ID).Scan(&configs))
	require.Equal(t, 1, configs)
	request.RequestId = uuid.NewString()
	request.HashboardIds = []int64{first, foreign}
	_, err = f.configurations.SetHashboardPools(t.Context(), keyRequest(request, key.Msg.Secret, account.AccountID))
	require.Error(t, err)
	_, err = f.configurations.GetHashboardPoolStatus(t.Context(), keyRequest(&pb.GetHashboardPoolStatusRequest{AccountId: account.AccountID, HashboardIds: []int64{foreign}}, key.Msg.Secret, account.AccountID))
	require.Error(t, err)
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM pool_configuration WHERE account_id=$1`, account.ID).Scan(&configs))
	require.Equal(t, 1, configs)
	// The first ordinary library configuration still becomes the default.
	created, err := f.configurations.CreateConfiguration(t.Context(), rpcRequest(&pb.CreateConfigurationRequest{AccountId: account.AccountID, Configuration: &pb.ConfigurationInput{Name: "Library", Pools: []*pb.PoolInput{{Url: "stratum+tcp://library.example.com", Username: "library"}}}}, f.cookie, account.AccountID))
	require.NoError(t, err)
	var defaultID string
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT configuration_id FROM pool_configuration WHERE account_id=$1 AND is_default`, account.ID).Scan(&defaultID))
	require.Equal(t, created.Msg.Configuration.ConfigurationId, defaultID)
	_, err = f.configurations.ArchiveConfiguration(t.Context(), rpcRequest(&pb.ArchiveConfigurationRequest{AccountId: account.AccountID, ConfigurationId: defaultID, ExpectedVersion: created.Msg.Configuration.Version}, f.cookie, account.AccountID))
	require.NoError(t, err)
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM pool_configuration WHERE account_id=$1 AND is_default`, account.ID).Scan(&configs))
	require.Zero(t, configs, "portal configurations cannot become defaults")
	var siteID int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `INSERT INTO site(name,org_id,slug) VALUES('Restricted',$1,'portal-restricted') RETURNING id`, f.org).Scan(&siteID))
	require.NoError(t, f.accounts.ConfigureSites(t.Context(), f.host, f.org, account.AccountID, true, []int64{siteID}))
	request.RequestId = ""
	// Replay still checks the current site policy before exposing its operation.
	var replayID string
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT request_id::text FROM pool_portal_request WHERE account_id=$1`, account.ID).Scan(&replayID))
	request.RequestId = replayID
	request.HashboardIds = []int64{first, second}
	_, err = f.configurations.SetHashboardPools(t.Context(), keyRequest(request, key.Msg.Secret, account.AccountID))
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))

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
