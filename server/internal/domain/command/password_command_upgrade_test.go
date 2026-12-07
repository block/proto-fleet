package command

import (
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/commandtype"
	"github.com/block/proto-fleet/server/internal/infrastructure/id"
	"github.com/block/proto-fleet/server/internal/infrastructure/queue"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestPendingPasswordCommandSurvivesUpgrade(t *testing.T) {
	es, conn, keys, deviceID, identifier := setupPasswordCommandDevice(t, "antminer", true)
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
	legacy := json.RawMessage(`{"current_password":"old-password","new_password":"new-password"}`)
	messages := queue.NewDatabaseMessageQueue(&queue.Config{MaxFailureRetries: 3}, conn)
	require.NoError(t, messages.Enqueue(ctx, batch, kind, []int64{deviceID}, legacy))
	read := func() sqlc.GetQueueMessagesByBatchRow {
		t.Helper()
		rows, err := q.GetQueueMessagesByBatch(ctx, batch)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		return rows[0]
	}

	// A temporary key failure must keep the original work available for
	// the next start. A successful restart must not encrypt it twice.
	es.encryptService = nil
	require.Error(t, es.upgradePendingPasswordCommands(ctx))
	require.JSONEq(t, string(legacy), string(read().Payload.RawMessage))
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
