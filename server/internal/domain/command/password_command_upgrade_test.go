package command

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/commandtype"
	"github.com/block/proto-fleet/server/internal/domain/miner/dto"
	"github.com/block/proto-fleet/server/internal/infrastructure/id"
	"github.com/block/proto-fleet/server/internal/infrastructure/queue"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

const legacyPasswordCommand = `{"current_password":"old-password","new_password":"new-password"}`

// queueLegacyPasswordCommands queues plaintext password commands for one
// device in one batch, as an earlier release did.
func queueLegacyPasswordCommands(t *testing.T, conn *sql.DB, deviceID int64, count int) (*queue.DatabaseMessageQueue, string) {
	t.Helper()
	ctx := t.Context()
	batch := id.GenerateID()
	kind := commandtype.UpdateMinerPassword
	q := sqlc.New(conn)
	user, err := q.CreateUser(ctx, sqlc.CreateUserParams{UserID: id.GenerateID(), Username: "command-owner", PasswordHash: "unused", CreatedAt: time.Now()})
	require.NoError(t, err)
	_, err = q.CreateCommandBatchLog(ctx, sqlc.CreateCommandBatchLogParams{
		Uuid: batch, Type: kind.String(), CreatedBy: user, CreatedAt: time.Now(), Status: sqlc.BatchStatusEnumPENDING,
		DevicesCount: 1, OrganizationID: sql.NullInt64{Int64: 1, Valid: true},
	})
	require.NoError(t, err)
	messages := queue.NewDatabaseMessageQueue(&queue.Config{MaxFailureRetries: 3}, conn)
	for range count {
		require.NoError(t, messages.Enqueue(ctx, batch, kind, []int64{deviceID}, json.RawMessage(legacyPasswordCommand)))
	}
	return messages, batch
}

func passwordCommandRows(t *testing.T, conn *sql.DB, batch string, count int) []sqlc.GetQueueMessagesByBatchRow {
	t.Helper()
	rows, err := sqlc.New(conn).GetQueueMessagesByBatch(t.Context(), batch)
	require.NoError(t, err)
	require.Len(t, rows, count)
	return rows
}

func TestPendingPasswordCommandSurvivesUpgrade(t *testing.T) {
	es, conn, keys, deviceID, identifier := setupPasswordCommandDevice(t, "antminer", true)
	ctx := t.Context()
	messages, batch := queueLegacyPasswordCommands(t, conn, deviceID, 1)
	read := func() sqlc.GetQueueMessagesByBatchRow {
		t.Helper()
		return passwordCommandRows(t, conn, batch, 1)[0]
	}

	// A temporary key failure must keep the original work available for
	// the next start. A successful restart must not encrypt it twice.
	es.encryptService = nil
	require.Error(t, es.upgradePendingPasswordCommands(ctx))
	require.JSONEq(t, legacyPasswordCommand, string(read().Payload.RawMessage))
	es.encryptService = keys
	require.NoError(t, es.upgradePendingPasswordCommands(ctx))
	upgraded := read()
	require.Equal(t, sqlc.QueueStatusEnumPENDING, upgraded.Status)
	require.NotContains(t, string(upgraded.Payload.RawMessage), "old-password")
	require.NotContains(t, string(upgraded.Payload.RawMessage), "new-password")
	require.NoError(t, es.upgradePendingPasswordCommands(ctx))
	require.Equal(t, upgraded, read())

	wirePasswordCommandMocks(t, gomock.NewController(t), es, deviceID, identifier, "antminer")
	es.messageQueue = messages
	claimed, err := messages.Dequeue(ctx, 1)
	require.NoError(t, err)
	require.Len(t, claimed, 1)
	es.workerProcessCommand(ctx, claimed[0])
	done := read()
	require.Equal(t, sqlc.QueueStatusEnumSUCCESS, done.Status)
	require.Empty(t, done.Payload.RawMessage)
}

// A worker fails a plaintext command permanently, and the queue then clears
// its payload. Start must thus convert the command before a worker can take it.
func TestStartUpgradesPendingPasswordCommandsBeforeWorkersRun(t *testing.T) {
	es, conn, keys, deviceID, identifier := setupPasswordCommandDevice(t, "antminer", true)
	ctx := t.Context()
	messages, batch := queueLegacyPasswordCommands(t, conn, deviceID, 1)
	wirePasswordCommandMocks(t, gomock.NewController(t), es, deviceID, identifier, "antminer")
	es.messageQueue = messages
	es.config.MasterPollingInterval = 10 * time.Millisecond
	es.config.WorkerExecutionTimeout = 10 * time.Second
	t.Cleanup(func() { require.NoError(t, es.Stop(context.Background())) })

	es.encryptService = nil
	require.ErrorContains(t, es.Start(ctx), "upgrade pending password commands")
	require.False(t, es.IsRunning())
	pending := passwordCommandRows(t, conn, batch, 1)[0]
	require.Equal(t, sqlc.QueueStatusEnumPENDING, pending.Status)
	require.JSONEq(t, legacyPasswordCommand, string(pending.Payload.RawMessage))

	es.encryptService = keys
	require.NoError(t, es.Start(ctx))
	q := sqlc.New(conn)
	require.Eventually(t, func() bool {
		rows, err := q.GetQueueMessagesByBatch(ctx, batch)
		return err == nil && len(rows) == 1 &&
			rows[0].Status != sqlc.QueueStatusEnumPENDING && rows[0].Status != sqlc.QueueStatusEnumPROCESSING
	}, 10*time.Second, 20*time.Millisecond)
	done := passwordCommandRows(t, conn, batch, 1)[0]
	require.Equal(t, sqlc.QueueStatusEnumSUCCESS, done.Status)
	require.Empty(t, done.Payload.RawMessage)
}

func TestPasswordCommandUpgradeContinuesAfterFullBatch(t *testing.T) {
	es, conn, keys, deviceID, _ := setupPasswordCommandDevice(t, "antminer", true)
	const count = passwordCommandUpgradeBatchSize + 1
	_, batch := queueLegacyPasswordCommands(t, conn, deviceID, count)

	require.NoError(t, es.upgradePendingPasswordCommands(t.Context()))

	want := dto.UpdateMinerPasswordPayload{CurrentPassword: "old-password", NewPassword: "new-password"}
	for _, row := range passwordCommandRows(t, conn, batch, count) {
		got, ok := openPasswordUpdate(keys, deviceID, row.Payload.RawMessage)
		require.True(t, ok)
		require.Equal(t, want, got)
	}
}

func TestInvalidPendingPasswordCommandDoesNotBlockUpgrade(t *testing.T) {
	es := &ExecutionService{encryptService: newPasswordTestSecrets(t)}
	for _, raw := range []string{
		`{"current_password":"fixture"}`,
		`{"current_password":"fixture","new_password":"other","encrypted_password_update":{}}`,
	} {
		payload, err := es.upgradePasswordCommandPayload(1, json.RawMessage(raw))
		require.NoError(t, err)
		require.NotContains(t, string(payload), "fixture")
		_, valid := openPasswordUpdate(es.encryptService, 1, payload)
		require.False(t, valid)
	}
}
