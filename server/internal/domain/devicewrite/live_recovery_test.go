package devicewrite_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/block/proto-fleet/server/internal/domain/commandtype"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestLiveRecoveryRequiresCurrentPreviewAndRetainsAudit(t *testing.T) {
	database, org, device, message, _ := queuedFenceFixture(t)
	service := devicewrite.NewService(database.DB)
	attempt, err := service.BeginQueuedHost(t.Context(), message)
	require.NoError(t, err)
	rows, err := service.ListLiveRecovery(t.Context(), org, uuid.Nil, 50)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	id := rows[0].AttemptID
	preview, err := service.PreviewLiveRecovery(t.Context(), org, id)
	require.NoError(t, err)
	_, err = service.ClearLiveRecovery(t.Context(), org, id, "stale", 123, 456)
	require.Error(t, err)
	result, err := service.ClearLiveRecovery(t.Context(), org, id, preview.Token, 123, 456)
	require.NoError(t, err)
	require.Equal(t, preview.Fence.Epoch+1, result.FenceEpoch)
	// A late completion must not erase the operator's resolution.
	require.Error(t, attempt.Finish(context.Background(), nil))
	var status string
	var body []byte
	require.NoError(t, database.DB.QueryRow(`SELECT a.status,r.evidence FROM device_write_attempt a JOIN device_write_recovery r USING(attempt_id) WHERE a.attempt_id=$1`, id).Scan(&status, &body))
	require.Equal(t, "resolved", status)
	var audit map[string]any
	require.NoError(t, json.Unmarshal(body, &audit))
	require.Equal(t, "live_override", audit["mode"])
	require.Equal(t, float64(123), audit["user_id"])
	require.Equal(t, true, audit["late_completion_risk_accepted"])
	require.NotContains(t, audit, "device_quiescence_evidence")
	_, err = service.ClearLiveRecovery(t.Context(), org, id, preview.Token, 123, 456)
	require.Error(t, err)
	rows, err = service.ListLiveRecovery(t.Context(), org, uuid.Nil, 50)
	require.NoError(t, err)
	require.Empty(t, rows)
	drained, err := service.Drained(t.Context(), org, device, result.FenceEpoch)
	require.NoError(t, err)
	require.True(t, drained)
}

func TestLiveRecoveryPreservesOtherAttemptsAndRejectsChangedState(t *testing.T) {
	database, org, device, message, _ := queuedFenceFixture(t)
	service := devicewrite.NewService(database.DB)
	_, err := service.BeginQueuedHost(t.Context(), message)
	require.NoError(t, err)
	rows, err := service.ListLiveRecovery(t.Context(), org, uuid.Nil, 50)
	require.NoError(t, err)
	id := rows[0].AttemptID
	other := uuid.New()
	_, err = database.DB.Exec(`INSERT INTO device_write_attempt(attempt_id,device_id,organization_id,epoch,identity_keys,identity_snapshot,owner_instance_id,operation_kind,command_type,status,finished_at)
 SELECT $2,device_id,organization_id,epoch,identity_keys,identity_snapshot,owner_instance_id,operation_kind,command_type,'unknown',clock_timestamp() FROM device_write_attempt WHERE attempt_id=$1`, id, other)
	require.NoError(t, err)
	p, err := service.PreviewLiveRecovery(t.Context(), org, id)
	require.NoError(t, err)
	_, err = database.DB.Exec(`UPDATE device_write_attempt SET status='unknown',finished_at=clock_timestamp() WHERE attempt_id=$1`, id)
	require.NoError(t, err)
	_, err = service.ClearLiveRecovery(t.Context(), org, id, p.Token, 1, 1)
	require.Error(t, err)
	p, err = service.PreviewLiveRecovery(t.Context(), org, id)
	require.NoError(t, err)
	// Cross-organization inspection and mutation must not reach this attempt.
	_, err = service.PreviewLiveRecovery(t.Context(), org+1000, id)
	require.Error(t, err)
	_, err = service.ClearLiveRecovery(t.Context(), org+1000, id, p.Token, 1, 1)
	require.Error(t, err)
	result, err := service.ClearLiveRecovery(t.Context(), org, id, p.Token, 1, 1)
	require.NoError(t, err)
	rows, err = service.ListLiveRecovery(t.Context(), org, uuid.Nil, 50)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, other, rows[0].AttemptID)
	drained, err := service.Drained(t.Context(), org, device, result.FenceEpoch)
	require.NoError(t, err)
	require.False(t, drained)
}

func TestLiveRecoveryAuditFailureRollsBack(t *testing.T) {
	database, org, _, message, _ := queuedFenceFixture(t)
	service := devicewrite.NewService(database.DB)
	_, err := service.BeginQueuedHost(t.Context(), message)
	require.NoError(t, err)
	rows, err := service.ListLiveRecovery(t.Context(), org, uuid.Nil, 50)
	require.NoError(t, err)
	p, err := service.PreviewLiveRecovery(t.Context(), org, rows[0].AttemptID)
	require.NoError(t, err)
	_, err = database.DB.Exec(`CREATE FUNCTION reject_live_recovery() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'audit unavailable'; END $$; CREATE TRIGGER reject_live_recovery BEFORE INSERT ON device_write_recovery FOR EACH ROW EXECUTE FUNCTION reject_live_recovery()`)
	require.NoError(t, err)
	_, err = service.ClearLiveRecovery(t.Context(), org, p.Attempt.AttemptID, p.Token, 1, 1)
	require.ErrorContains(t, err, "audit unavailable")
	after, err := service.PreviewLiveRecovery(t.Context(), org, p.Attempt.AttemptID)
	require.NoError(t, err)
	require.Equal(t, p.Token, after.Token)
}

func TestLiveRecoveryDoesNotWaitForDeviceBinding(t *testing.T) {
	database, org, device, message, _ := queuedFenceFixture(t)
	service := devicewrite.NewService(database.DB)
	attempt, err := service.BeginQueuedHost(t.Context(), message)
	require.NoError(t, err)
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- service.WithBindingDispatch(attempt.Context(t.Context()), device, func(sqlc.Querier) error { return nil }, func(context.Context) error { close(entered); <-release; return nil })
	}()
	completed := false
	defer func() {
		close(release)
		if !completed {
			require.NoError(t, <-done)
		}
	}()
	select {
	case <-entered:
	case err := <-done:
		completed = true
		t.Fatalf("binding dispatch did not start: %v", err)
	}
	rows, err := service.ListLiveRecovery(t.Context(), org, uuid.Nil, 50)
	require.NoError(t, err)
	p, err := service.PreviewLiveRecovery(t.Context(), org, rows[0].AttemptID)
	require.NoError(t, err)
	_, err = service.ClearLiveRecovery(t.Context(), org, p.Attempt.AttemptID, p.Token, 1, 1)
	require.NoError(t, err, "the hung device callback must not block clearing its saved wait")
}

func TestLiveRecoveryRejectsWorkAdmittedAfterPreview(t *testing.T) {
	database, org, device, message, messages := queuedFenceFixture(t)
	service := devicewrite.NewService(database.DB)
	_, err := service.BeginQueuedHost(t.Context(), message)
	require.NoError(t, err)
	// Retain uncertainty while releasing the queue for another ordinary command.
	_, err = database.DB.Exec(`UPDATE device_write_attempt SET status='unknown',finished_at=clock_timestamp() WHERE queue_message_id=$1`, message.ID)
	require.NoError(t, err)
	_, err = sqlc.New(database.DB).UpdateMessageStatus(t.Context(), sqlc.UpdateMessageStatusParams{ID: message.ID, Status: sqlc.QueueStatusEnumFAILED})
	require.NoError(t, err)
	rows, err := service.ListLiveRecovery(t.Context(), org, uuid.Nil, 50)
	require.NoError(t, err)
	p, err := service.PreviewLiveRecovery(t.Context(), org, rows[0].AttemptID)
	require.NoError(t, err)
	ctx, batch := curtailmentBatch(t, database.DB, org, message.BatchLogUUID, commandtype.BlinkLED, 1)
	require.NoError(t, messages.Enqueue(ctx, batch, commandtype.BlinkLED, []int64{device}, nil))
	claimed, err := messages.Dequeue(ctx, 1)
	require.NoError(t, err)
	require.Len(t, claimed, 1)
	other, err := service.BeginQueuedHost(ctx, claimed[0])
	require.NoError(t, err)
	_, err = service.ClearLiveRecovery(ctx, org, p.Attempt.AttemptID, p.Token, 1, 1)
	require.True(t, fleeterror.IsFailedPreconditionError(err), "%v", err)
	fresh, err := service.PreviewLiveRecovery(ctx, org, p.Attempt.AttemptID)
	require.NoError(t, err)
	kinds := map[string]bool{}
	for _, effect := range fresh.Effects {
		kinds[effect.Kind] = true
	}
	require.True(t, kinds["other active attempt"])
	require.True(t, kinds["processing command"])
	require.NoError(t, other.Recheck(ctx))
	_, err = service.ClearLiveRecovery(ctx, org, fresh.Attempt.AttemptID, fresh.Token, 1, 1)
	require.NoError(t, err)
	require.Error(t, other.Recheck(ctx), "the confirmation describes loss of the old epoch")
	var status string
	require.NoError(t, database.DB.QueryRow(`SELECT status FROM device_write_attempt WHERE queue_message_id=$1`, claimed[0].ID).Scan(&status))
	require.Equal(t, "running", status, "only the selected attempt is resolved")
	require.NoError(t, database.DB.QueryRow(`SELECT status FROM queue_message WHERE id=$1`, claimed[0].ID).Scan(&status))
	require.Equal(t, "PROCESSING", status, "unrelated processing messages remain unchanged")
}

func TestLiveRecoveryLockContentionIsActionableAndAtomic(t *testing.T) {
	for _, phase := range []string{"preview", "apply"} {
		t.Run(phase, func(t *testing.T) {
			database, org, device, message, _ := queuedFenceFixture(t)
			service := devicewrite.NewService(database.DB)
			_, err := service.BeginQueuedHost(t.Context(), message)
			require.NoError(t, err)
			rows, err := service.ListLiveRecovery(t.Context(), org, uuid.Nil, 50)
			require.NoError(t, err)
			p, err := service.PreviewLiveRecovery(t.Context(), org, rows[0].AttemptID)
			require.NoError(t, err)
			tx, err := database.DB.BeginTx(t.Context(), nil)
			require.NoError(t, err)
			defer func() { _ = tx.Rollback() }()
			if phase == "preview" {
				_, err = tx.Exec(`SELECT 1 FROM device_write_fence WHERE device_id=$1 FOR UPDATE`, device)
			} else {
				_, err = tx.Exec(`LOCK TABLE device_write_recovery IN ACCESS EXCLUSIVE MODE`)
			}
			require.NoError(t, err)
			started := time.Now()
			if phase == "preview" {
				_, err = service.PreviewLiveRecovery(t.Context(), org, p.Attempt.AttemptID)
			} else {
				_, err = service.ClearLiveRecovery(t.Context(), org, p.Attempt.AttemptID, p.Token, 1, 1)
			}
			require.True(t, fleeterror.IsFailedPreconditionError(err), "%v", err)
			require.Less(t, time.Since(started), 5*time.Second)
			require.NoError(t, tx.Rollback())
			after, err := service.PreviewLiveRecovery(t.Context(), org, p.Attempt.AttemptID)
			require.NoError(t, err)
			require.Equal(t, p.Token, after.Token)
			var count int
			require.NoError(t, database.DB.QueryRow(`SELECT count(*) FROM device_write_recovery`).Scan(&count))
			require.Zero(t, count)
		})
	}
}

func TestLiveRecoveryRejectsConcurrentDequeue(t *testing.T) {
	database, org, device, message, messages := queuedFenceFixture(t)
	service := devicewrite.NewService(database.DB)
	_, err := service.BeginQueuedHost(t.Context(), message)
	require.NoError(t, err)
	_, err = database.DB.Exec(`UPDATE device_write_attempt SET status='unknown',finished_at=clock_timestamp() WHERE queue_message_id=$1`, message.ID)
	require.NoError(t, err)
	_, err = sqlc.New(database.DB).UpdateMessageStatus(t.Context(), sqlc.UpdateMessageStatusParams{ID: message.ID, Status: sqlc.QueueStatusEnumFAILED})
	require.NoError(t, err)
	rows, err := service.ListLiveRecovery(t.Context(), org, uuid.Nil, 50)
	require.NoError(t, err)
	p, err := service.PreviewLiveRecovery(t.Context(), org, rows[0].AttemptID)
	require.NoError(t, err)
	ctx, batch := curtailmentBatch(t, database.DB, org, message.BatchLogUUID, commandtype.BlinkLED, 1)
	require.NoError(t, messages.Enqueue(ctx, batch, commandtype.BlinkLED, []int64{device}, nil))
	pending, err := sqlc.New(database.DB).GetQueueMessagesByBatch(ctx, batch)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	// Hold the same status transition used by Dequeue until recovery waits on it.
	tx, err := database.DB.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	var pid int
	require.NoError(t, tx.QueryRow(`SELECT pg_backend_pid()`).Scan(&pid))
	_, err = sqlc.New(tx).ClaimMessageForProcessing(ctx, pending[0].ID)
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { _, err := service.ClearLiveRecovery(ctx, org, p.Attempt.AttemptID, p.Token, 1, 1); done <- err }()
	require.Eventually(t, func() bool {
		var waiting bool
		err := database.DB.QueryRow(`SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE $1=ANY(pg_blocking_pids(pid)) AND query LIKE '%LockLiveRecoveryEffects%')`, pid).Scan(&waiting)
		return err == nil && waiting
	}, 750*time.Millisecond, 5*time.Millisecond)
	require.NoError(t, tx.Commit())
	err = <-done
	require.True(t, fleeterror.IsFailedPreconditionError(err), "%v", err)
	var count int
	require.NoError(t, database.DB.QueryRow(`SELECT count(*) FROM device_write_recovery`).Scan(&count))
	require.Zero(t, count)
	fresh, err := service.PreviewLiveRecovery(ctx, org, p.Attempt.AttemptID)
	require.NoError(t, err)
	require.NotEqual(t, p.Token, fresh.Token)
	require.Equal(t, p.Fence.Epoch, fresh.Fence.Epoch)
}

func TestLiveRecoveryQueueResultFailureRollsBack(t *testing.T) {
	database, org, device, message, _ := queuedFenceFixture(t, commandtype.FirmwareUpdate)
	_, err := database.DB.Exec(`INSERT INTO device_status(device_id,status) VALUES($1,'UPDATING') ON CONFLICT(device_id) DO UPDATE SET status='UPDATING'`, device)
	require.NoError(t, err)
	service := devicewrite.NewService(database.DB)
	_, err = service.BeginQueuedHost(t.Context(), message)
	require.NoError(t, err)
	rows, err := service.ListLiveRecovery(t.Context(), org, uuid.Nil, 50)
	require.NoError(t, err)
	preview, err := service.PreviewLiveRecovery(t.Context(), org, rows[0].AttemptID)
	require.NoError(t, err)
	_, err = database.DB.Exec(`CREATE FUNCTION reject_recovery_result() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'result unavailable'; END $$; CREATE TRIGGER reject_recovery_result BEFORE INSERT ON command_on_device_log FOR EACH ROW EXECUTE FUNCTION reject_recovery_result()`)
	require.NoError(t, err)
	_, err = service.ClearLiveRecovery(t.Context(), org, rows[0].AttemptID, preview.Token, 1, 1)
	require.ErrorContains(t, err, "result unavailable")
	after, err := service.PreviewLiveRecovery(t.Context(), org, rows[0].AttemptID)
	require.NoError(t, err)
	require.Equal(t, preview.Token, after.Token)
	var count int
	require.NoError(t, database.DB.QueryRow(`SELECT count(*) FROM device_write_recovery`).Scan(&count))
	require.Zero(t, count)
}

func TestLiveRecoveryCompletedCommandReportsNoLongerBlocking(t *testing.T) {
	database, org, _, message, _ := queuedFenceFixture(t, commandtype.UpdateMiningPools)
	service := devicewrite.NewService(database.DB)
	attempt, err := service.BeginQueuedHost(t.Context(), message)
	require.NoError(t, err)
	rows, err := service.ListLiveRecovery(t.Context(), org, uuid.Nil, 50)
	require.NoError(t, err)
	p, err := service.PreviewLiveRecovery(t.Context(), org, rows[0].AttemptID)
	require.NoError(t, err)
	require.NoError(t, attempt.Finish(t.Context(), nil))
	_, err = service.PreviewLiveRecovery(t.Context(), org, rows[0].AttemptID)
	require.ErrorContains(t, err, "operation is no longer blocking; refresh the list")
	_, err = service.ClearLiveRecovery(t.Context(), org, rows[0].AttemptID, p.Token, 1, 1)
	require.ErrorContains(t, err, "operation is no longer blocking; refresh the list")
}

func TestLiveRecoveryFirmwareStatus(t *testing.T) {
	for _, status := range []string{"UPDATING", "REBOOT_REQUIRED"} {
		t.Run(status, func(t *testing.T) {
			database, org, device, message, _ := queuedFenceFixture(t, commandtype.FirmwareUpdate)
			service := devicewrite.NewService(database.DB)
			_, err := service.BeginQueuedHost(t.Context(), message)
			require.NoError(t, err)
			_, err = database.DB.Exec(`INSERT INTO device_status(device_id,status) VALUES($1,$2) ON CONFLICT(device_id) DO UPDATE SET status=EXCLUDED.status`, device, status)
			require.NoError(t, err)
			rows, err := service.ListLiveRecovery(t.Context(), org, uuid.Nil, 50)
			require.NoError(t, err)
			p, err := service.PreviewLiveRecovery(t.Context(), org, rows[0].AttemptID)
			require.NoError(t, err)
			expected := status
			if status == "UPDATING" {
				expected = "ACTIVE"
			}
			found := false
			for _, effect := range p.Effects {
				if effect.Kind == "firmware status" {
					found = true
					require.Equal(t, status, effect.PriorState)
					require.Equal(t, expected, effect.ResultingState)
				}
			}
			require.True(t, found)
			_, err = service.ClearLiveRecovery(t.Context(), org, rows[0].AttemptID, p.Token, 1, 1)
			require.NoError(t, err)
			var actual string
			require.NoError(t, database.DB.QueryRow(`SELECT status FROM device_status WHERE device_id=$1`, device).Scan(&actual))
			require.Equal(t, expected, actual)
		})
	}
}
