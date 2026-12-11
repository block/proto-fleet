package command_test

import (
	"net/http"
	"strconv"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/minercommand/v1"
	"github.com/block/proto-fleet/server/generated/grpc/minercommand/v1/minercommandv1connect"
	"github.com/block/proto-fleet/server/internal/testutil"
	"github.com/block/proto-fleet/server/migrations"
)

func TestBatchOriginSurvivesCredentialRevocationAndWorkerRetries(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	f := testutil.InitializeDBServiceInfrastructure(t)
	user := f.DatabaseService.CreateSuperAdminUser()
	ctx := t.Context()
	client := minercommandv1connect.NewMinerCommandServiceClient(http.DefaultClient, f.InfrastructureProvider.ServerURL)
	dispatch := func(header, credential string) string {
		t.Helper()
		device := f.DatabaseService.CreateDevice(user.OrganizationID, "proto")
		req := connect.NewRequest(&pb.BlinkLEDRequest{DeviceSelector: &pb.DeviceSelector{
			SelectionType: &pb.DeviceSelector_IncludeDevices{IncludeDevices: &commonpb.DeviceIdentifierList{DeviceIdentifiers: []string{device.ID}}},
		}})
		req.Header().Set(header, credential)
		resp, err := client.BlinkLED(ctx, req)
		require.NoError(t, err)
		return resp.Msg.BatchIdentifier
	}

	sessions := f.ServiceProvider.SessionService
	sess, err := sessions.Create(ctx, user.DatabaseID, user.OrganizationID, "", "")
	require.NoError(t, err)
	persisted, err := sessions.Validate(ctx, sess.SessionID)
	require.NoError(t, err)
	sessionBatch := dispatch("Cookie", sessions.CreateCookie(sess.SessionID).String())
	require.NoError(t, sessions.Revoke(ctx, sess.SessionID))

	type expectedOrigin struct{ kind, id string }
	expected := map[string]expectedOrigin{sessionBatch: {"session", strconv.FormatInt(persisted.ID, 10)}}
	keys := f.ServiceProvider.ApiKeyService
	for _, name := range []string{"monitor", "maintenance"} {
		secret, key, err := keys.Create(ctx, user.DatabaseID, user.OrganizationID, "owner", user.Username, name, nil)
		require.NoError(t, err)
		batch := dispatch("Authorization", "Bearer "+secret)
		expected[batch] = expectedOrigin{"api_key", key.KeyID}
		require.NoError(t, keys.Revoke(ctx, key.KeyID, user.OrganizationID, "owner", user.Username))
	}
	require.Len(t, expected, 3)

	// No miner plugin runs in this fixture. Each worker retries its command.
	// A fresh service reads the finished batch without the issuing credential.
	reader := newResultsTestService(f.DatabaseService.DB)
	readCtx := testutil.MockAuthContextForTesting(ctx, user.DatabaseID, user.OrganizationID)
	for id, want := range expected {
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			resp, err := reader.GetCommandBatchDeviceResults(readCtx, &pb.GetCommandBatchDeviceResultsRequest{BatchIdentifier: id})
			require.NoError(c, err)
			require.Equal(c, "finished", resp.Status)
			require.Equal(c, want.kind, resp.Origin.GetKind())
			require.Equal(c, want.id, resp.Origin.GetIdentifier())
		}, 30*time.Second, 100*time.Millisecond)
		var retries int
		require.NoError(t, f.DatabaseService.DB.QueryRowContext(ctx, `SELECT retry_count FROM queue_message WHERE command_batch_log_uuid = $1`, id).Scan(&retries))
		require.Positive(t, retries)
	}
}

func TestBatchOriginUpgradePreservesHistoricalResults(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	database := testutil.NewDatabaseService(t, nil)
	user := database.CreateSuperAdminUser()
	device := database.CreateDevice(user.OrganizationID, "proto")
	ctx := t.Context()
	const migration = "current/001124_shared_command_batch_origin"
	apply := func(direction string) {
		t.Helper()
		body, err := migrations.Current.ReadFile(migration + direction + ".sql")
		require.NoError(t, err)
		_, err = database.DB.ExecContext(ctx, string(body))
		require.NoError(t, err)
	}
	apply(".down")
	const batch = "pre-origin-batch"
	var id int64
	require.NoError(t, database.DB.QueryRowContext(ctx, `INSERT INTO command_batch_log
		(uuid, type, created_by, organization_id, status, devices_count)
		VALUES ($1, 'Reboot', $2, $3, 'FINISHED', 1) RETURNING id`, batch, user.DatabaseID, user.OrganizationID).Scan(&id))
	_, err := database.DB.ExecContext(ctx, `INSERT INTO command_on_device_log
		(command_batch_log_id, device_id, status, org_id) VALUES ($1, $2, 'SUCCESS', $3)`, id, device.DatabaseID, user.OrganizationID)
	require.NoError(t, err)
	apply(".up")

	reader := newResultsTestService(database.DB)
	results, err := reader.GetCommandBatchDeviceResults(testutil.MockAuthContextForTesting(ctx, user.DatabaseID, user.OrganizationID),
		&pb.GetCommandBatchDeviceResultsRequest{BatchIdentifier: batch})
	require.NoError(t, err)
	require.Nil(t, results.Origin)
	require.Equal(t, "finished", results.Status)
	require.Len(t, results.DeviceResults, 1)
	require.Equal(t, device.ID, results.DeviceResults[0].DeviceIdentifier)
	require.Equal(t, "success", results.DeviceResults[0].Status)
}
