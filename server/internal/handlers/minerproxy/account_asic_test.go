package minerproxy

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"connectrpc.com/authn"
	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	gatewaypb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/block/proto-fleet/server/internal/domain/session"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

const accountASICBody = `{"asics":[{"index":0,"temperatureDc":615,"voltageMv":300,"hashrateGhs10":1250,"frequencyMhz":500,"passRateBp":9950}],"layout":{"asicsPerStack":52,"entries":[{"index":0,"stackId":1,"stackIndex":2,"x":3,"y":4}]}}`

type accountASICNode struct {
	t     *testing.T
	calls int
}

func (n *accountASICNode) SupportsWebViewForDispatch(int64, commonpb.DeviceClass) bool { return true }
func (n *accountASICNode) SendMinerWeb(_ context.Context, _ int64, cmd *gatewaypb.ControlCommand) (*http.Response, error) {
	n.calls++
	var payload gatewaypb.AgentCommand
	require.NoError(n.t, proto.Unmarshal(cmd.Payload, &payload))
	require.Equal(n.t, "/api/v2/hashboards/aa:bb:cc:00:00:01/asics", payload.GetMinerWeb().Path)
	require.Equal(n.t, http.MethodGet, payload.GetMinerWeb().Method)
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(accountASICBody))}, nil
}

func TestAccountASICSnapshotAuthorizationAndTransport(t *testing.T) {
	for _, remote := range []bool{false, true} {
		name := "direct"
		if remote {
			name = "node"
		}
		t.Run(name, func(t *testing.T) {
			database, org, device, h, original := proxyFenceFixture(t)
			ctx := t.Context()
			conn := database.DB
			q := sqlc.New(conn)
			require.NoError(t, q.UpdateDeviceInfo(ctx, sqlc.UpdateDeviceInfoParams{OrgID: org, DeviceIdentifier: original.deviceIdentifier, SerialNumber: "controller-b"}))
			var actor int64
			require.NoError(t, conn.QueryRowContext(ctx, `SELECT user_id FROM user_organization WHERE organization_id=$1 LIMIT 1`, org).Scan(&actor))
			_, err := conn.ExecContext(ctx, `UPDATE discovered_device SET device_class=2,model='CT1' WHERE id=(SELECT discovered_device_id FROM device WHERE id=$1)`, device)
			require.NoError(t, err)
			_, err = conn.ExecContext(ctx, `INSERT INTO container_inventory(device_id,org_id,observed_at) VALUES($1,$2,clock_timestamp())`, device, org)
			require.NoError(t, err)
			require.NoError(t, q.EnsureDeviceWriteFences(ctx, []int64{device}))
			_, err = conn.ExecContext(ctx, `INSERT INTO container_mining_group_state(device_id,organization_id,observed,observed_at)
    VALUES($1,$2,'{"supported":true,"enabled":true,"suspended":false,"pending":false,"revision":1}',clock_timestamp())`, device, org)
			require.NoError(t, err)
			var tank, module, board, installation int64
			require.NoError(t, conn.QueryRowContext(ctx, `INSERT INTO container_tank(device_id,position,first_seen_at,last_seen_at) VALUES($1,1,now(),now()) RETURNING id`, device).Scan(&tank))
			require.NoError(t, conn.QueryRowContext(ctx, `INSERT INTO container_module(tank_id,position,first_seen_at,last_seen_at,reported_id,identity_confirmed) VALUES($1,1,now(),now(),'module-1',true) RETURNING id`, tank).Scan(&module))
			require.NoError(t, conn.QueryRowContext(ctx, `INSERT INTO hashboard(org_id,first_seen_at,last_seen_at) VALUES($1,now(),now()) RETURNING id`, org).Scan(&board))
			_, err = conn.ExecContext(ctx, `INSERT INTO hashboard_identity(org_id,kind,value,hashboard_id) VALUES($1,'mac','aa:bb:cc:00:00:01',$2)`, org, board)
			require.NoError(t, err)
			require.NoError(t, conn.QueryRowContext(ctx, `INSERT INTO hashboard_installation(hashboard_id,module_id,position,installed_at,last_seen_at) VALUES($1,$2,1,now(),now()) RETURNING id`, board, module).Scan(&installation))
			_, err = conn.ExecContext(ctx, `INSERT INTO hashboard_slot(module_id,hashboard_id,position,occupancy,observed_at) VALUES($1,$2,1,'occupied',now())`, module, board)
			require.NoError(t, err)
			_, err = conn.ExecContext(ctx, `INSERT INTO hashboard_observation(hashboard_id,device_id,last_seen_at) VALUES($1,$2,now())`, board, device)
			require.NoError(t, err)
			var root string
			require.NoError(t, conn.QueryRowContext(ctx, `SELECT account_id FROM hosted_account WHERE organization_id=$1 AND depth=0`, org).Scan(&root))
			accounts := hostedaccounts.NewService(conn, nil)
			account, err := accounts.CreateChild(ctx, actor, org, root, "Customer", actor, hostedaccounts.AllCapabilities)
			require.NoError(t, err)
			other, err := accounts.CreateChild(ctx, actor, org, root, "Other", actor, hostedaccounts.AllCapabilities)
			require.NoError(t, err)
			_, assignErr := accounts.AssignAssets(ctx, actor, org, &pb.AssignAccountAssetsRequest{
				AccountId: root, ChildAccountId: account.AccountID, Intent: pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN,
				Assets: []*pb.MiningAssetSelection{{Kind: pb.MiningAssetKind_MINING_ASSET_KIND_HASHBOARD, Id: board}},
			})
			require.NoError(t, assignErr)
			calls := 0
			identityChecks := 0
			h.httpClient = &http.Client{Transport: proxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/api/v2/system/info" {
					identityChecks++
					return controllerInfoResponse(), nil
				}
				calls++
				require.Equal(t, http.MethodGet, r.Method)
				require.Equal(t, "/api/v2/hashboards/aa:bb:cc:00:00:01/asics", r.URL.Path)
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(accountASICBody))}, nil
			})}
			node := &accountASICNode{t: t}
			if remote {
				fleetNode, err := q.CreateFleetNode(ctx, sqlc.CreateFleetNodeParams{OrgID: org, Name: "snapshot-node", IdentityPubkey: []byte{1}, EncryptionPubkey: bytes.Repeat([]byte{1}, 32)})
				require.NoError(t, err)
				_, err = q.SetFleetNodeEnrollmentStatus(ctx, sqlc.SetFleetNodeEnrollmentStatusParams{ID: fleetNode.ID, OrgID: org, EnrollmentStatus: "CONFIRMED"})
				require.NoError(t, err)
				_, err = q.PairDeviceToFleetNode(ctx, sqlc.PairDeviceToFleetNodeParams{FleetNodeID: fleetNode.ID, DeviceID: device, OrgID: org})
				require.NoError(t, err)
				_, err = q.TransferDiscoveredDeviceAttribution(ctx, sqlc.TransferDiscoveredDeviceAttributionParams{FleetNodeID: fleetNode.ID, DeviceID: device, OrgID: org})
				require.NoError(t, err)
				h.nodeSender = node
			}
			call := func(accountID string, target, install int64, method session.AuthMethod) (*pb.GetAccountBoardASICReadingsResponse, error) {
				scoped, err := hostedaccounts.WithRequestAccountID(authn.SetInfo(ctx, &session.Info{UserID: actor, OrganizationID: org, AuthMethod: method}), accountID)
				require.NoError(t, err)
				return h.GetAccountBoardASICReadings(scoped, actor, org, target, install)
			}
			for range 2 {
				result, err := call(account.AccountID, board, installation, session.AuthMethodSession)
				require.NoError(t, err)
				require.Len(t, result.Asics, 1)
				require.Equal(t, 61.5, result.Asics[0].TemperatureC)
				require.Equal(t, 125.0, result.Asics[0].HashrateGhs)
				require.EqualValues(t, 3, result.Asics[0].Position.X)
			}
			if remote {
				require.Equal(t, 2, node.calls)
				require.Zero(t, calls)
			} else {
				require.Equal(t, 2, calls)
			}
			if !remote {
				// Hold the snapshot body open while another account changes its site
				// policy. The observation must not retain the organization read lock.
				reader, writer := io.Pipe()
				h.httpClient = &http.Client{Transport: proxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
					if r.URL.Path == "/api/v2/system/info" {
						identityChecks++
						return controllerInfoResponse(), nil
					}
					return &http.Response{StatusCode: http.StatusOK, Body: reader}, nil
				})}
				finished := make(chan error, 1)
				go func() {
					_, err := call(account.AccountID, board, installation, session.AuthMethodSession)
					finished <- err
				}()
				// Writing the first byte waits until the handler starts reading.
				_, err := writer.Write([]byte(accountASICBody[:1]))
				require.NoError(t, err)
				writeErr := accounts.ConfigureSites(ctx, actor, org, other.AccountID, true, nil)
				_, err = writer.Write([]byte(accountASICBody[1:]))
				require.NoError(t, err)
				require.NoError(t, writer.Close())
				require.NoError(t, <-finished)
				require.NoError(t, writeErr, "account writes must finish while the snapshot is still open")
			}
			for _, invalid := range []struct {
				account        string
				board, install int64
			}{
				{other.AccountID, board, installation}, {account.AccountID, board + 99999, installation},
				{account.AccountID, board, installation + 99999},
			} {
				_, err := call(invalid.account, invalid.board, invalid.install, session.AuthMethodSession)
				require.True(t, fleeterror.IsNotFoundError(err), "%v", err)
			}
			_, err = call(account.AccountID, board, installation, session.AuthMethodAPIKey)
			require.True(t, fleeterror.IsForbiddenError(err), "%v", err)
			require.NoError(t, accounts.ConfigureSites(ctx, actor, org, account.AccountID, true, nil))
			_, err = call(account.AccountID, board, installation, session.AuthMethodSession)
			require.Error(t, err)
			require.NoError(t, accounts.ConfigureSites(ctx, actor, org, account.AccountID, false, nil))
			_, err = conn.ExecContext(ctx, `DELETE FROM hosted_account_membership WHERE account_id=$1 AND user_id=$2`, account.ID, actor)
			require.NoError(t, err)
			_, err = call(account.AccountID, board, installation, session.AuthMethodSession)
			require.Error(t, err)
			require.Equal(t, 2, calls+node.calls, "denied requests never contact a controller")
			if !remote {
				require.Equal(t, 3, identityChecks, "each allowed direct read verifies identity; denied reads do not contact the controller")
			}
			assertNoProxyAttempt(t, database, device)
		})
	}
}

func TestAccountASICSnapshotRejectsInvalidResponse(t *testing.T) {
	for _, body := range []string{`not-json`, `{"asics":[{"index":0},{"index":0}]}`, `{"layout":{"entries":[{"index":0},{"index":0}]}}`} {
		_, err := decodeAccountASICSnapshot(1, []byte(body))
		require.Error(t, err)
	}
}

func TestAccountASICSnapshotPreservesLayoutWithdrawal(t *testing.T) {
	for _, test := range []struct {
		body    string
		cleared bool
	}{
		{`{"asics":[]}`, false},
		{`{"layout":null,"asics":[]}`, false},
		{`{"layout":{"entries":[]},"asics":[]}`, true},
		{`{"layout":{"entries":[{"index":0}]},"asics":[]}`, false},
		{`{"layout":{"entries":[]},"asics":[{"index":0}]}`, false},
	} {
		result, err := decodeAccountASICSnapshot(1, []byte(test.body))
		require.NoError(t, err)
		require.Equal(t, test.cleared, result.LayoutCleared, test.body)
	}
}
