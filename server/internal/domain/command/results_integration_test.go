package command_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/block/proto-fleet/server/generated/grpc/minercommand/v1"
	"github.com/block/proto-fleet/server/generated/grpc/minercommand/v1/minercommandv1connect"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/command"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	commandhandler "github.com/block/proto-fleet/server/internal/handlers/command"
	"github.com/block/proto-fleet/server/internal/handlers/interceptors"
	db2 "github.com/block/proto-fleet/server/internal/infrastructure/db"
	"github.com/block/proto-fleet/server/internal/infrastructure/id"
	"github.com/block/proto-fleet/server/internal/testutil"
)

// Integration coverage for GetCommandBatchDeviceResults. Exercises the
// authorization, details_pruned, and truncation semantics end-to-end against
// a real Postgres.

// newResultsTestService supplies the dependencies for reading batch results.
func newResultsTestService(conn *sql.DB) *command.Service {
	return command.NewService(
		&command.Config{},
		conn,
		nil, // executionService
		nil, // messageQueue
		command.NewStatusService(conn, nil),
		nil, // encryptService
		nil, // filesService
		nil, // deviceStore
		nil, // userStore
		nil, // credentialsVerifier
		nil, // telemetryListener
		nil, // capabilitiesProvider
		nil, // activitySvc
	)
}

func TestStreamCommandBatchUpdatesChecksOrganization(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping database integration test in short mode")
	}

	conn, dbService, owner := setupRetentionTest(t)
	otherUser := dbService.CreateSuperAdminUser2()
	batchID := id.GenerateID()
	device := dbService.CreateDevice(owner.OrganizationID, "proto")
	seedBatchInState(t, conn, batchID, owner.DatabaseID, owner.OrganizationID, 1, sqlc.BatchStatusEnumFINISHED)
	queries := sqlc.New(conn)
	require.NoError(t, queries.UpsertCommandOnDeviceLog(t.Context(), sqlc.UpsertCommandOnDeviceLogParams{
		Uuid:      batchID,
		DeviceID:  device.DatabaseID,
		Status:    sqlc.DeviceCommandStatusEnumSUCCESS,
		UpdatedAt: time.Now(),
	}))
	svc := newResultsTestService(conn)
	req := &pb.StreamCommandBatchUpdatesRequest{BatchIdentifier: batchID}

	t.Run("canceled admission returns Canceled", func(t *testing.T) {
		authCtx := testutil.MockAuthContextForTesting(t.Context(), owner.DatabaseID, owner.OrganizationID)
		ctx, cancel := context.WithCancel(authCtx)
		cancel()
		updates, err := svc.StreamCommandBatchUpdates(ctx, req)
		require.ErrorIs(t, err, fleeterror.NewCanceledError())
		require.Nil(t, updates)
	})

	t.Run("batches outside the organization return NotFound", func(t *testing.T) {
		_, handler := minercommandv1connect.NewMinerCommandServiceHandler(
			commandhandler.NewHandler(svc),
			connect.WithInterceptors(interceptors.NewErrorMappingInterceptor()),
		)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := testutil.MockAuthContextForTesting(r.Context(), otherUser.DatabaseID, otherUser.OrganizationID)
			handler.ServeHTTP(w, r.WithContext(ctx))
		}))
		t.Cleanup(server.Close)
		client := minercommandv1connect.NewMinerCommandServiceClient(server.Client(), server.URL)

		for name, identifier := range map[string]string{"other organization": batchID, "missing": id.GenerateID()} {
			t.Run(name, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				stream, err := client.StreamCommandBatchUpdates(ctx, connect.NewRequest(
					&pb.StreamCommandBatchUpdatesRequest{BatchIdentifier: identifier},
				))
				require.NoError(t, err)
				require.False(t, stream.Receive(), "the stream must return no updates")
				require.Equal(t, connect.CodeNotFound, connect.CodeOf(stream.Err()))
			})
		}
	})

	t.Run("poll query excludes other organizations", func(t *testing.T) {
		_, err := queries.GetBatchStatusAndDeviceCounts(t.Context(), sqlc.GetBatchStatusAndDeviceCountsParams{
			Uuid:           batchID,
			OrganizationID: otherUser.OrganizationID,
		})
		require.ErrorIs(t, err, sql.ErrNoRows)
	})

	t.Run("own organization gets the update", func(t *testing.T) {
		ctx := testutil.MockAuthContextForTesting(t.Context(), owner.DatabaseID, owner.OrganizationID)
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		updates, err := svc.StreamCommandBatchUpdates(ctx, req)
		require.NoError(t, err)

		select {
		case update, ok := <-updates:
			require.True(t, ok, "stream closed before the update")
			require.Equal(t, batchID, update.GetCommandBatchIdentifier())
			status := update.GetStatus()
			require.Equal(t, pb.CommandBatchUpdateStatus_COMMAND_BATCH_UPDATE_STATUS_TYPE_FINISHED, status.GetCommandBatchUpdateStatus())
			count := status.GetCommandBatchDeviceCount()
			require.Equal(t, int64(1), count.GetTotal())
			require.Equal(t, int64(1), count.GetSuccess())
			require.Equal(t, []string{device.ID}, count.GetSuccessDeviceIdentifiers())
		case <-ctx.Done():
			t.Fatal("timed out waiting for the batch update")
		}
	})
}

// seedBatchInState creates a command_batch_log in the given state + org. Used
// by the results-RPC tests instead of seedFinishedBatch because several tests
// need PENDING / PROCESSING.
func seedBatchInState(t *testing.T, conn *sql.DB, batchUUID string, userID, orgID int64, deviceCount int32, status sqlc.BatchStatusEnum) {
	seedBatchOfTypeInState(t, conn, batchUUID, "REBOOT", userID, orgID, deviceCount, status)
}

func seedBatchOfTypeInState(t *testing.T, conn *sql.DB, batchUUID, commandType string, userID, orgID int64, deviceCount int32, status sqlc.BatchStatusEnum) {
	t.Helper()
	ctx := context.Background()
	err := db2.WithTransactionNoResult(ctx, conn, func(q sqlc.Querier) error {
		_, err := q.CreateCommandBatchLog(ctx, sqlc.CreateCommandBatchLogParams{
			Uuid:           batchUUID,
			Type:           commandType,
			CreatedBy:      userID,
			CreatedAt:      time.Now(),
			Status:         status,
			DevicesCount:   deviceCount,
			Payload:        pqtype.NullRawMessage{Valid: false},
			OrganizationID: sql.NullInt64{Int64: orgID, Valid: orgID != 0},
		})
		return err
	})
	require.NoError(t, err)
	if status == sqlc.BatchStatusEnumFINISHED {
		_, err := conn.ExecContext(ctx,
			`UPDATE command_batch_log SET finished_at = NOW() WHERE uuid = $1`, batchUUID)
		require.NoError(t, err)
	}
}

func TestGetCommandBatchLogBundle_NotFoundForCrossOrg(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping database integration test in short mode")
	}

	// Arrange
	conn, dbService, orgAUser := setupRetentionTest(t)
	orgBUser := dbService.CreateSuperAdminUser2()
	batchUUID := "log-bundle-cross-org-1"
	seedBatchOfTypeInState(t, conn, batchUUID, "DownloadLogs", orgAUser.DatabaseID, orgAUser.OrganizationID, 1, sqlc.BatchStatusEnumFINISHED)
	svc := newResultsTestService(conn)
	ctx := testutil.MockAuthContextForTesting(context.Background(), orgBUser.DatabaseID, orgBUser.OrganizationID)

	// Act
	_, err := svc.GetCommandBatchLogBundle(ctx, batchUUID)

	// Assert
	require.Error(t, err)
	var fleetErr fleeterror.FleetError
	require.True(t, errors.As(err, &fleetErr), "expected FleetError, got %T", err)
	assert.Equal(t, connect.CodeNotFound, fleetErr.GRPCCode)
}

func TestGetCommandBatchLogBundle_NotFoundForWrongCommandType(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping database integration test in short mode")
	}

	// Arrange
	conn, _, user := setupRetentionTest(t)
	batchUUID := "log-bundle-wrong-type-1"
	seedBatchInState(t, conn, batchUUID, user.DatabaseID, user.OrganizationID, 1, sqlc.BatchStatusEnumFINISHED)
	svc := newResultsTestService(conn)
	ctx := testutil.MockAuthContextForTesting(context.Background(), user.DatabaseID, user.OrganizationID)

	// Act
	_, err := svc.GetCommandBatchLogBundle(ctx, batchUUID)

	// Assert
	require.Error(t, err)
	var fleetErr fleeterror.FleetError
	require.True(t, errors.As(err, &fleetErr), "expected FleetError, got %T", err)
	assert.Equal(t, connect.CodeNotFound, fleetErr.GRPCCode)
}

func TestGetCommandBatchDeviceResults_HappyPath(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping database integration test in short mode")
	}

	conn, dbService, user := setupRetentionTest(t)
	dev1 := dbService.CreateDevice(user.OrganizationID, "proto")
	dev2 := dbService.CreateDevice(user.OrganizationID, "proto")

	batchUUID := "results-happy-1"
	seedBatchInState(t, conn, batchUUID, user.DatabaseID, user.OrganizationID, 2, sqlc.BatchStatusEnumFINISHED)
	seedDeviceLog(t, conn, batchUUID, dev1.DatabaseID, sqlc.DeviceCommandStatusEnumSUCCESS, time.Now())
	seedDeviceLog(t, conn, batchUUID, dev2.DatabaseID, sqlc.DeviceCommandStatusEnumFAILED, time.Now())
	_, err := conn.ExecContext(context.Background(),
		`UPDATE command_on_device_log SET error_info = 'plugin exploded' WHERE device_id = $1`, dev2.DatabaseID)
	require.NoError(t, err)

	svc := newResultsTestService(conn)
	ctx := testutil.MockAuthContextForTesting(context.Background(), user.DatabaseID, user.OrganizationID)

	resp, err := svc.GetCommandBatchDeviceResults(ctx, &pb.GetCommandBatchDeviceResultsRequest{
		BatchIdentifier: batchUUID,
	})
	require.NoError(t, err)
	assert.Equal(t, batchUUID, resp.BatchIdentifier)
	assert.Equal(t, "REBOOT", resp.CommandType)
	assert.Equal(t, "finished", resp.Status)
	assert.Equal(t, int32(2), resp.TotalCount)
	assert.Equal(t, int32(1), resp.SuccessCount)
	assert.Equal(t, int32(1), resp.FailureCount)
	assert.Len(t, resp.DeviceResults, 2)
	assert.False(t, resp.DetailsPruned, "FINISHED with rows must not be pruned")
	assert.False(t, resp.Truncated, "2 rows must not trigger the 5000 cap")

	// Confirm the FAILED row carries its error_info through to the RPC.
	var failure *pb.CommandBatchDeviceResult
	for _, r := range resp.DeviceResults {
		if r.Status == "failed" {
			failure = r
		}
	}
	require.NotNil(t, failure)
	require.NotNil(t, failure.ErrorMessage)
	assert.Equal(t, "plugin exploded", *failure.ErrorMessage)
}

func TestGetCommandBatchDeviceResults_NotFoundForCrossOrg(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping database integration test in short mode")
	}

	conn, dbService, orgAUser := setupRetentionTest(t)
	orgBUser := dbService.CreateSuperAdminUser2()

	batchUUID := "results-cross-org-1"
	seedBatchInState(t, conn, batchUUID, orgAUser.DatabaseID, orgAUser.OrganizationID, 1, sqlc.BatchStatusEnumFINISHED)

	svc := newResultsTestService(conn)
	// Caller is in Org B; the batch was recorded under Org A.
	ctx := testutil.MockAuthContextForTesting(context.Background(), orgBUser.DatabaseID, orgBUser.OrganizationID)

	_, err := svc.GetCommandBatchDeviceResults(ctx, &pb.GetCommandBatchDeviceResultsRequest{
		BatchIdentifier: batchUUID,
	})
	require.Error(t, err)
	// Whether wrapped or surfaced directly, the error maps to connect.CodeNotFound.
	var fleetErr fleeterror.FleetError
	require.True(t, errors.As(err, &fleetErr), "expected FleetError, got %T", err)
	assert.Equal(t, connect.CodeNotFound, fleetErr.GRPCCode)
}

func TestGetCommandBatchDeviceResults_DetailsPrunedWhenFinishedWithNoRows(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping database integration test in short mode")
	}

	conn, _, user := setupRetentionTest(t)

	batchUUID := "results-pruned-1"
	seedBatchInState(t, conn, batchUUID, user.DatabaseID, user.OrganizationID, 3, sqlc.BatchStatusEnumFINISHED)

	svc := newResultsTestService(conn)
	ctx := testutil.MockAuthContextForTesting(context.Background(), user.DatabaseID, user.OrganizationID)

	resp, err := svc.GetCommandBatchDeviceResults(ctx, &pb.GetCommandBatchDeviceResultsRequest{
		BatchIdentifier: batchUUID,
	})
	require.NoError(t, err)
	assert.True(t, resp.DetailsPruned, "FINISHED with devices_count>0 and no codl rows must be pruned")
	assert.Empty(t, resp.DeviceResults)
	assert.Equal(t, int32(3), resp.TotalCount)
}

func TestGetCommandBatchDeviceResults_NotPrunedWhilePending(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping database integration test in short mode")
	}

	conn, _, user := setupRetentionTest(t)

	batchUUID := "results-pending-1"
	seedBatchInState(t, conn, batchUUID, user.DatabaseID, user.OrganizationID, 2, sqlc.BatchStatusEnumPENDING)

	svc := newResultsTestService(conn)
	ctx := testutil.MockAuthContextForTesting(context.Background(), user.DatabaseID, user.OrganizationID)

	resp, err := svc.GetCommandBatchDeviceResults(ctx, &pb.GetCommandBatchDeviceResultsRequest{
		BatchIdentifier: batchUUID,
	})
	require.NoError(t, err)
	assert.False(t, resp.DetailsPruned, "mid-run batches must not report pruned")
}

func TestGetCommandBatchDeviceResults_NotPrunedForEmptySelector(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping database integration test in short mode")
	}

	conn, _, user := setupRetentionTest(t)

	batchUUID := "results-empty-selector-1"
	// devices_count=0 -- a FINISHED batch that matched no miners. We must not
	// claim its details are pruned.
	seedBatchInState(t, conn, batchUUID, user.DatabaseID, user.OrganizationID, 0, sqlc.BatchStatusEnumFINISHED)

	svc := newResultsTestService(conn)
	ctx := testutil.MockAuthContextForTesting(context.Background(), user.DatabaseID, user.OrganizationID)

	resp, err := svc.GetCommandBatchDeviceResults(ctx, &pb.GetCommandBatchDeviceResultsRequest{
		BatchIdentifier: batchUUID,
	})
	require.NoError(t, err)
	assert.False(t, resp.DetailsPruned, "devices_count=0 batches never had details to prune")
	assert.Equal(t, int32(0), resp.TotalCount)
}

// TestGetCommandBatchDeviceResults_TruncatesLargeBatchesWithConsistentCounts
// exercises the SQL-enforced LIMIT: the query reads at most
// maxBatchDeviceResults+1 rows, so truncation is detected server-side (via
// `len(rows) > cap`) without materializing the full list in driver memory.
// Aggregate counts come from GetBatchStatusAndDeviceCounts and therefore
// remain accurate regardless of truncation.
func TestGetCommandBatchDeviceResults_TruncatesLargeBatchesWithConsistentCounts(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping database integration test in short mode")
	}

	conn, dbService, user := setupRetentionTest(t)
	const deviceCount = 5100 // over the 5000 cap; SQL reads 5001 and Go slices to 5000

	batchUUID := "results-truncate-1"
	seedBatchInState(t, conn, batchUUID, user.DatabaseID, user.OrganizationID, int32(deviceCount), sqlc.BatchStatusEnumFINISHED)

	devs := make([]testutil.DeviceIdentification, 0, deviceCount)
	for range deviceCount {
		devs = append(devs, dbService.CreateDevice(user.OrganizationID, "proto"))
	}

	// Bulk-insert codl rows in chunks so the test doesn't hammer sqlc one-by-one.
	ctx := context.Background()
	err := db2.WithTransactionNoResult(ctx, conn, func(q sqlc.Querier) error {
		for _, dev := range devs {
			if err := q.UpsertCommandOnDeviceLog(ctx, sqlc.UpsertCommandOnDeviceLogParams{
				Uuid:      batchUUID,
				DeviceID:  dev.DatabaseID,
				Status:    sqlc.DeviceCommandStatusEnumSUCCESS,
				UpdatedAt: time.Now(),
			}); err != nil {
				return fmt.Errorf("upserting codl for device %d: %w", dev.DatabaseID, err)
			}
		}
		return nil
	})
	require.NoError(t, err)

	svc := newResultsTestService(conn)
	rpcCtx := testutil.MockAuthContextForTesting(context.Background(), user.DatabaseID, user.OrganizationID)

	resp, err := svc.GetCommandBatchDeviceResults(rpcCtx, &pb.GetCommandBatchDeviceResultsRequest{
		BatchIdentifier: batchUUID,
	})
	require.NoError(t, err)
	assert.True(t, resp.Truncated)
	assert.Len(t, resp.DeviceResults, 5000, "device_results must be capped at maxBatchDeviceResults")
	assert.Equal(t, int32(deviceCount), resp.TotalCount)
	assert.Equal(t, int32(deviceCount), resp.SuccessCount)
	assert.Equal(t, int32(0), resp.FailureCount)
	assert.Equal(t, resp.TotalCount, resp.SuccessCount+resp.FailureCount,
		"counts must sum to TotalCount regardless of truncation")
}

// TestGetCommandBatchDeviceResults_DeviceSnapshot exercises the audit-capture
// feature end-to-end: the first Upsert records the raw device-identity fields
// (custom_name, manufacturer, model, IP, MAC) onto the codl row, and later
// Upserts for the same terminal result update error_info but must never
// overwrite those captured values, even if the underlying device is
// renamed or moves to a new IP between the two writes.
func TestGetCommandBatchDeviceResults_DeviceSnapshot(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping database integration test in short mode")
	}

	conn, dbService, user := setupRetentionTest(t)
	// testutil.CreateDevice seeds manufacturer=TestCorp, model=TestMiner,
	// mac=00-1A-2B-3C-4D-5E, and an org-unique 127.0.x.y IP. custom_name is
	// unset, so the composed fallback (manufacturer + " " + model) applies.
	dev := dbService.CreateDevice(user.OrganizationID, "proto")

	batchUUID := "results-snapshot"
	seedBatchInState(t, conn, batchUUID, user.DatabaseID, user.OrganizationID, 1, sqlc.BatchStatusEnumFINISHED)

	ctx := context.Background()
	upsert := func(status sqlc.DeviceCommandStatusEnum, errInfo sql.NullString) {
		require.NoError(t, db2.WithTransactionNoResult(ctx, conn, func(q sqlc.Querier) error {
			return q.UpsertCommandOnDeviceLog(ctx, sqlc.UpsertCommandOnDeviceLogParams{
				Uuid:      batchUUID,
				DeviceID:  dev.DatabaseID,
				Status:    status,
				UpdatedAt: time.Now(),
				ErrorInfo: errInfo,
			})
		}))
	}

	// 1. First write captures the identity.
	upsert(sqlc.DeviceCommandStatusEnumFAILED, sql.NullString{String: "initial failure", Valid: true})

	// 2. Rename the device and move it to a new IP. Represents a legitimate
	// operator action that happens between the first Upsert and the reaper's
	// follow-up.
	_, err := conn.ExecContext(ctx, `UPDATE device SET custom_name = 'renamed-after-action' WHERE id = $1`, dev.DatabaseID)
	require.NoError(t, err)
	_, err = conn.ExecContext(ctx,
		`UPDATE discovered_device SET ip_address = '10.99.99.99' WHERE id = (SELECT discovered_device_id FROM device WHERE id = $1)`,
		dev.DatabaseID)
	require.NoError(t, err)

	// 3. A retry of the same terminal result updates the error, not the snapshot.
	upsert(sqlc.DeviceCommandStatusEnumFAILED, sql.NullString{String: "reaper timeout", Valid: true})

	svc := newResultsTestService(conn)
	rpcCtx := testutil.MockAuthContextForTesting(context.Background(), user.DatabaseID, user.OrganizationID)
	resp, err := svc.GetCommandBatchDeviceResults(rpcCtx, &pb.GetCommandBatchDeviceResultsRequest{
		BatchIdentifier: batchUUID,
	})
	require.NoError(t, err)
	require.Len(t, resp.DeviceResults, 1)
	row := resp.DeviceResults[0]

	// Status and error_info reflect the second write.
	assert.Equal(t, "failed", row.Status)
	require.NotNil(t, row.ErrorMessage)
	assert.Equal(t, "reaper timeout", *row.ErrorMessage)

	// Snapshot reflects the first-write identity, unaffected by the rename/IP move.
	require.NotNil(t, row.DeviceName)
	assert.Equal(t, "TestCorp TestMiner", *row.DeviceName, "name uses manufacturer+model fallback when custom_name is unset")
	require.NotNil(t, row.IpAddress)
	assert.True(t, strings.HasPrefix(*row.IpAddress, "127.0."),
		"snapshot must preserve the first-write IP (testutil seeds 127.0.x.y), got %q", *row.IpAddress)
	assert.NotEqual(t, "10.99.99.99", *row.IpAddress)
	require.NotNil(t, row.MacAddress)
	assert.Equal(t, "00-1A-2B-3C-4D-5E", *row.MacAddress)
}

// TestGetCommandBatchDeviceResults_HistoricalRowsOmitSnapshot covers backward
// compatibility: rows written before the 000037 migration have NULL snapshot
// columns; the RPC must surface them as unset proto optionals so the frontend
// can fall back to the UUID.
func TestGetCommandBatchDeviceResults_HistoricalRowsOmitSnapshot(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping database integration test in short mode")
	}

	conn, dbService, user := setupRetentionTest(t)
	dev := dbService.CreateDevice(user.OrganizationID, "proto")

	batchUUID := "results-snapshot-historical"
	seedBatchInState(t, conn, batchUUID, user.DatabaseID, user.OrganizationID, 1, sqlc.BatchStatusEnumFINISHED)

	// Insert a codl row directly, bypassing UpsertCommandOnDeviceLog, so the
	// snapshot columns stay NULL like a pre-migration row would. org_id is
	// NOT NULL after migration 000047 and pulled from the device row;
	// site_id stays NULL to mirror the pre-multi-site shape.
	ctx := context.Background()
	_, err := conn.ExecContext(ctx, `
		INSERT INTO command_on_device_log (command_batch_log_id, device_id, status, updated_at, org_id)
		SELECT cbl.id, d.id, 'SUCCESS', NOW(), d.org_id
		FROM command_batch_log cbl, device d
		WHERE cbl.uuid = $1 AND d.id = $2`, batchUUID, dev.DatabaseID)
	require.NoError(t, err)

	svc := newResultsTestService(conn)
	rpcCtx := testutil.MockAuthContextForTesting(context.Background(), user.DatabaseID, user.OrganizationID)
	resp, err := svc.GetCommandBatchDeviceResults(rpcCtx, &pb.GetCommandBatchDeviceResultsRequest{
		BatchIdentifier: batchUUID,
	})
	require.NoError(t, err)
	require.Len(t, resp.DeviceResults, 1)
	row := resp.DeviceResults[0]

	assert.Nil(t, row.DeviceName, "pre-migration rows must surface as unset")
	assert.Nil(t, row.IpAddress, "pre-migration rows must surface as unset")
	assert.Nil(t, row.MacAddress, "pre-migration rows must surface as unset")
	assert.Equal(t, dev.ID, row.DeviceIdentifier, "UUID remains available as frontend fallback")
}

func TestGetCommandBatchDeviceResults_InvalidArgumentOnEmptyIdentifier(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping database integration test in short mode")
	}

	conn, _, user := setupRetentionTest(t)

	svc := newResultsTestService(conn)
	ctx := testutil.MockAuthContextForTesting(context.Background(), user.DatabaseID, user.OrganizationID)

	_, err := svc.GetCommandBatchDeviceResults(ctx, &pb.GetCommandBatchDeviceResultsRequest{
		BatchIdentifier: "   ",
	})
	require.Error(t, err)
	var fleetErr fleeterror.FleetError
	require.True(t, errors.As(err, &fleetErr), "expected FleetError, got %T", err)
	assert.Equal(t, connect.CodeInvalidArgument, fleetErr.GRPCCode)
}
