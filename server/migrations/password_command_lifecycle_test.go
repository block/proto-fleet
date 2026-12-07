package migrations_test

import (
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/testutil"
	"github.com/block/proto-fleet/server/migrations"
	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"
)

const (
	passwordCommand = "UpdateMinerPassword"
	legacyPayload   = `{"current_password":"old","new_password":"new"}`
	nodePayload     = `{"encrypted_password_update":{"ciphertext":"dGVzdA=="}}`
)

type passwordQueueFixture struct {
	db       *sql.DB
	user     *testutil.TestUser
	deviceID int64
}

func newPasswordQueueFixture(t *testing.T) passwordQueueFixture {
	t.Helper()
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	service := testutil.NewDatabaseService(t, cfg)
	user := service.CreateSuperAdminUser()
	return passwordQueueFixture{service.DB, user, service.CreateDevice(user.OrganizationID, "proto").DatabaseID}
}

func (f passwordQueueFixture) insert(t *testing.T, kind, status, payload string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `
		WITH batch AS (
		    INSERT INTO command_batch_log (uuid, type, created_by, organization_id, status, devices_count)
		    VALUES ($1, $2, $3, $4, 'PROCESSING', 1) RETURNING uuid
		)
		INSERT INTO queue_message (command_batch_log_uuid, command_type, device_id, status, retry_count,
		    error_info, payload, created_at, updated_at, write_epoch)
		SELECT uuid, $2, $5, $6, 0, 'test detail', $7, '2020-01-01', '2020-01-02', 3
		FROM batch RETURNING id`, uuid.NewString(), kind, f.user.DatabaseID, f.user.OrganizationID,
		f.deviceID, status, payload).Scan(&id))
	return id
}

func (f passwordQueueFixture) check(t *testing.T, id int64, wantStatus, wantPayload string) {
	t.Helper()
	var status string
	var payload sql.NullString
	require.NoError(t, f.db.QueryRowContext(t.Context(),
		`SELECT status, payload::text FROM queue_message WHERE id=$1`, id).Scan(&status, &payload))
	require.Equal(t, wantStatus, status)
	if wantPayload == "" {
		require.False(t, payload.Valid, "expected SQL NULL")
	} else {
		require.True(t, payload.Valid)
		require.JSONEq(t, wantPayload, payload.String)
	}
}

// The snapshot includes every queue column except payload, and both command logs.
func (f passwordQueueFixture) history(t *testing.T) string {
	t.Helper()
	var history string
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT jsonb_build_array(
		(SELECT jsonb_agg(to_jsonb(m) - 'payload' ORDER BY id) FROM queue_message m),
		(SELECT jsonb_agg(to_jsonb(b) ORDER BY id) FROM command_batch_log b),
		(SELECT jsonb_agg(to_jsonb(l) ORDER BY id) FROM command_on_device_log l)
	)::text`).Scan(&history))
	return history
}

func TestPasswordCommandLifecycleMigration(t *testing.T) {
	f := newPasswordQueueFixture(t)
	migrate := func(direction string) {
		t.Helper()
		script, err := migrations.Current.ReadFile("current/001123_shared_password_command_lifecycle." + direction + ".sql")
		require.NoError(t, err)
		_, err = f.db.ExecContext(t.Context(), string(script))
		require.NoError(t, err)
	}
	migrate("down")
	success := f.insert(t, passwordCommand, "SUCCESS", legacyPayload)
	failed := f.insert(t, passwordCommand, "FAILED", nodePayload)
	pending := f.insert(t, passwordCommand, "PENDING", legacyPayload)
	processing := f.insert(t, passwordCommand, "PROCESSING", legacyPayload)
	other := f.insert(t, "Reboot", "FAILED", `{"mode":"test"}`)
	_, err := f.db.ExecContext(t.Context(), `
		INSERT INTO command_on_device_log (command_batch_log_id, device_id, status, org_id, error_info)
		SELECT b.id, m.device_id, 'FAILED', b.organization_id, m.error_info
		FROM queue_message m JOIN command_batch_log b ON b.uuid=m.command_batch_log_uuid WHERE m.id=$1`, failed)
	require.NoError(t, err)
	before := f.history(t)

	migrate("up")
	require.Equal(t, before, f.history(t))
	f.check(t, success, "SUCCESS", "")
	f.check(t, failed, "FAILED", "")
	f.check(t, pending, "PENDING", legacyPayload)
	f.check(t, processing, "PROCESSING", legacyPayload)
	f.check(t, other, "FAILED", `{"mode":"test"}`)

	// A terminal insert or a later payload edit cannot put a payload in history.
	inserted := f.insert(t, passwordCommand, "SUCCESS", nodePayload)
	f.check(t, inserted, "SUCCESS", "")
	var cleared bool
	require.NoError(t, f.db.QueryRowContext(t.Context(),
		`UPDATE queue_message SET payload=$1 WHERE id=$2 RETURNING payload IS NULL`,
		legacyPayload, failed).Scan(&cleared))
	require.True(t, cleared)

	local := f.insert(t, passwordCommand, "PENDING", `{"local_password_ciphertext":"fixture"}`)
	down, err := migrations.Current.ReadFile("current/001123_shared_password_command_lifecycle.down.sql")
	require.NoError(t, err)
	_, err = f.db.ExecContext(t.Context(), string(down))
	require.ErrorContains(t, err, "Finish pending direct password commands")
	_, err = f.db.ExecContext(t.Context(), `UPDATE queue_message SET status='FAILED' WHERE id=$1`, local)
	require.NoError(t, err)
	f.check(t, local, "FAILED", "")
	migrate("down")
	f.check(t, success, "SUCCESS", "")
	afterRollback := f.insert(t, passwordCommand, "SUCCESS", legacyPayload)
	f.check(t, afterRollback, "SUCCESS", legacyPayload)
}

func TestPasswordCommandTerminalTransitions(t *testing.T) {
	f := newPasswordQueueFixture(t)
	q := sqlc.New(f.db)
	ctx := t.Context()
	t.Run("success", func(t *testing.T) {
		id := f.insert(t, passwordCommand, "PROCESSING", nodePayload)
		tx, err := f.db.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer tx.Rollback()
		var cleared bool
		require.NoError(t, tx.QueryRowContext(ctx, `UPDATE queue_message SET status='SUCCESS'
			WHERE id=$1 RETURNING payload IS NULL`, id).Scan(&cleared))
		require.True(t, cleared)
		require.NoError(t, tx.Rollback())
		f.check(t, id, "PROCESSING", nodePayload)
		_, err = q.UpdateMessageStatus(ctx, sqlc.UpdateMessageStatusParams{ID: id, Status: sqlc.QueueStatusEnumSUCCESS})
		require.NoError(t, err)
		f.check(t, id, "SUCCESS", "")
	})
	t.Run("other command type", func(t *testing.T) {
		id := f.insert(t, "Reboot", "PROCESSING", `{"mode":"test"}`)
		_, err := q.UpdateMessageStatus(ctx, sqlc.UpdateMessageStatusParams{ID: id, Status: sqlc.QueueStatusEnumSUCCESS})
		require.NoError(t, err)
		f.check(t, id, "SUCCESS", `{"mode":"test"}`)
	})
	t.Run("permanent failure", func(t *testing.T) {
		id := f.insert(t, passwordCommand, "PROCESSING", nodePayload)
		_, err := q.UpdateMessagePermanentlyFailed(ctx, sqlc.UpdateMessagePermanentlyFailedParams{ID: id})
		require.NoError(t, err)
		f.check(t, id, "FAILED", "")
	})
	t.Run("retry then exhaust", func(t *testing.T) {
		id := f.insert(t, passwordCommand, "PROCESSING", nodePayload)
		params := sqlc.UpdateMessageAfterFailureParams{ID: id, RetryCount: 2}
		_, err := q.UpdateMessageAfterFailure(ctx, params)
		require.NoError(t, err)
		f.check(t, id, "PENDING", nodePayload)
		_, err = q.ClaimMessageForProcessing(ctx, id)
		require.NoError(t, err)
		f.check(t, id, "PROCESSING", nodePayload)
		_, err = q.UpdateMessageAfterFailure(ctx, params)
		require.NoError(t, err)
		f.check(t, id, "FAILED", "")
	})
	for _, reaper := range []struct {
		name         string
		includeFresh bool
		cutoff       time.Time
	}{
		{"timeout", false, time.Now()},
		{"restart", true, time.Unix(0, 0)},
	} {
		t.Run(reaper.name, func(t *testing.T) {
			id := f.insert(t, passwordCommand, "PROCESSING", legacyPayload)
			rows, err := q.ReapMessages(ctx, sqlc.ReapMessagesParams{
				IncludeFresh: reaper.includeFresh, Cutoff: reaper.cutoff, ReapLimit: 5, ErrorInfo: reaper.name,
			})
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Equal(t, id, rows[0].ID)
			f.check(t, id, "FAILED", "")
		})
	}
	for _, cancel := range []struct {
		name string
		run  func() error
	}{
		{"handover", func() error { return q.CancelPendingDeviceWrites(ctx, f.deviceID) }},
		{"deletion", func() error { return q.CancelPendingDeviceWritesForDeletion(ctx, []int64{f.deviceID}) }},
	} {
		t.Run(cancel.name, func(t *testing.T) {
			id := f.insert(t, passwordCommand, "PENDING", nodePayload)
			require.NoError(t, cancel.run())
			f.check(t, id, "FAILED", "")
			var recorded bool
			require.NoError(t, f.db.QueryRowContext(ctx, `SELECT l.status='FAILED' AND l.error_info=m.error_info
				FROM queue_message m JOIN command_batch_log b ON b.uuid=m.command_batch_log_uuid
				JOIN command_on_device_log l ON l.command_batch_log_id=b.id AND l.device_id=m.device_id
				WHERE m.id=$1`, id).Scan(&recorded))
			require.True(t, recorded)
		})
	}
}

func TestPasswordCommandUpgradeLocksPendingRowsInOrder(t *testing.T) {
	f := newPasswordQueueFixture(t)
	ctx := t.Context()
	f.insert(t, passwordCommand, "PENDING", nodePayload)
	f.insert(t, passwordCommand, "PROCESSING", legacyPayload)
	f.insert(t, "Reboot", "PENDING", legacyPayload)
	first := f.insert(t, passwordCommand, "PENDING", `{"new_password":"new"}`)
	second := f.insert(t, passwordCommand, "PENDING", `{"current_password":"old"}`)
	mixed := f.insert(t, passwordCommand, "PENDING", `{"encrypted_password_update":{},"new_password":""}`)
	before := f.history(t)

	tx, err := f.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer tx.Rollback()
	q := sqlc.New(tx)
	rows, err := q.LockLegacyPasswordCommands(ctx, 1)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, first, rows[0].ID)
	require.Equal(t, f.deviceID, rows[0].DeviceID)

	// A competing reader must wait for the first row, not skip it.
	other, err := f.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer other.Rollback()
	_, err = other.ExecContext(ctx, `SET LOCAL lock_timeout='100ms'`)
	require.NoError(t, err)
	_, err = sqlc.New(other).LockLegacyPasswordCommands(ctx, 1)
	require.ErrorContains(t, err, "lock timeout")
	require.NoError(t, other.Rollback())

	params := sqlc.ReplaceLegacyPasswordCommandPayloadParams{
		ID: first, Payload: pqtype.NullRawMessage{RawMessage: json.RawMessage(`{"replacement":true}`), Valid: true},
	}
	n, err := q.ReplaceLegacyPasswordCommandPayload(ctx, params)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	rows, err = q.LockLegacyPasswordCommands(ctx, 2)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, second, rows[0].ID)
	require.Equal(t, mixed, rows[1].ID)
	require.NoError(t, tx.Commit())
	require.Equal(t, before, f.history(t), "conversion must not change queue timestamps or order")
	f.check(t, first, "PENDING", `{"replacement":true}`)
}
