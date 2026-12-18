package mininggroups

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func expireActivationDeadline(t *testing.T, f retryFixture) {
	t.Helper()
	_, err := f.conn.ExecContext(t.Context(), `UPDATE device_write_attempt SET created_at=clock_timestamp()-INTERVAL '6 minutes' WHERE attempt_id=$1`, f.state(t).AttemptID.UUID)
	require.NoError(t, err)
}

func TestActivationPreparationTimeout(t *testing.T) {
	for _, phase := range []string{"isolated boards", "lost stop reply", "controller offline", "Default unavailable", "permission revoked", "unsent activation"} {
		t.Run(phase, func(t *testing.T) {
			ctx, f := newRetryFixture(t)
			switch phase {
			case "isolated boards":
				f.miner.mining = true
				f.miner.activeBoards = 3
				f.miner.holdStop = true
				f.reconcile(t, ctx)
				f.reconcile(t, ctx)
				f.reconcile(t, ctx)
			case "lost stop reply":
				f.reconcile(t, ctx)
				f.miner.loseStop = true
				f.reconcile(t, ctx)
			case "controller offline":
				f.miner.fail = true
				f.reconcile(t, ctx)
			case "Default unavailable":
				f.miner.statusErr = true
				f.reconcile(t, ctx)
			case "permission revoked":
				f.reconcile(t, ctx)
				setMiningGroupPermissions(t, ctx, f, nil)
			case "unsent activation":
				f.prepareActivation(t, ctx)
			}
			require.NotEqual(t, "failed", f.state(t).Status)
			expireActivationDeadline(t, f)
			f.service = NewService(f.conn, f.miner, f.service.pools, f.service.secrets)
			calls := len(f.miner.calls)
			f.reconcile(t, ctx)
			ended := f.state(t)
			require.Equal(t, "failed", ended.Status)
			require.Contains(t, ended.Message, "five minutes")
			require.False(t, ended.Step.Valid)
			require.Len(t, f.miner.calls, calls, "expiration needs no controller reads or writes")
			var activeAttempts int
			require.NoError(t, f.conn.QueryRowContext(ctx, `SELECT count(*) FROM device_write_attempt WHERE attempt_id=$1 AND status='running'`, ended.AttemptID.UUID).Scan(&activeAttempts))
			require.Zero(t, activeAttempts)
			f.miner.fail, f.miner.statusErr, f.miner.holdStop = false, false, false
			f.miner.mining, f.miner.activeBoards = false, 0
			f.reconcile(t, ctx)
			require.False(t, f.miner.enabled, "later shutdown must not resume activation")
			if phase == "permission revoked" {
				setMiningGroupPermissions(t, ctx, f, []string{authz.PermSiteRead, authz.PermFleetRead, authz.PermMinerRead, authz.PermMinerActivateMiningGroups, authz.PermMinerStartMining, authz.PermMinerStopMining})
			}
			_, err := f.service.Activate(ctx, f.target.DeviceIdentifier, uuid.NewString())
			require.NoError(t, err, "timeout releases the reservation for a new user attempt")
			for range 5 {
				f.reconcile(t, ctx)
			}
			require.Equal(t, statusComplete, f.state(t).Status)
		})
	}
}

func TestActivationTimeoutPreservesConfirmedActivation(t *testing.T) {
	for _, lost := range []bool{false, true} {
		t.Run(map[bool]string{false: "confirmed", true: "lost reply"}[lost], func(t *testing.T) {
			ctx, f := newRetryFixture(t)
			f.prepareActivation(t, ctx)
			f.miner.loseActivate = lost
			f.reconcile(t, ctx)
			expireActivationDeadline(t, f)
			for range 3 {
				f.reconcile(t, ctx)
			}
			require.Equal(t, statusComplete, f.state(t).Status)
			require.True(t, f.miner.enabled)
		})
	}
}

func TestActivationPreparationTimeoutKeepsContainerPools(t *testing.T) {
	ctx, f, miner, _, _, _, _ := newActivationPoolFixture(t)
	_, err := f.service.Activate(ctx, f.target.DeviceIdentifier, uuid.NewString())
	require.NoError(t, err)
	params := sqlc.GetPoolConfigurationAssignmentParams{OrganizationID: f.target.OrganizationID, TargetKind: poolconfigurations.TargetDevice, TargetID: f.target.DeviceID}
	writes := miner.writes
	before, err := f.service.queries.GetPoolConfigurationAssignment(ctx, params)
	require.NoError(t, err)
	expireActivationDeadline(t, f)
	miner.observeErr = true
	f.reconcile(t, ctx)
	require.Equal(t, "failed", f.state(t).Status)
	after, err := f.service.queries.GetPoolConfigurationAssignment(ctx, params)
	require.NoError(t, err)
	require.Equal(t, before, after)
	require.Equal(t, writes, miner.writes)
}

func TestActivationPreparationTimeoutDoesNotForgetDispatchHistory(t *testing.T) {
	ctx, f := newRetryFixture(t)
	f.prepareActivation(t, ctx)
	row := f.state(t)
	_, err := f.service.queries.MarkMiningGroupStepDispatch(ctx, sqlc.MarkMiningGroupStepDispatchParams{StepKey: row.StepKey.UUID, AttemptID: row.AttemptID.UUID, DispatchToken: uuid.New()})
	require.NoError(t, err)
	// A revision conflict can clear the current step without deleting history.
	_, err = f.conn.ExecContext(ctx, `UPDATE container_mining_group_state SET step=NULL,step_key=NULL WHERE device_id=$1`, row.DeviceID)
	require.NoError(t, err)
	expireActivationDeadline(t, f)
	f.miner.fail = true
	f.reconcile(t, ctx)
	require.Equal(t, "blocked", f.state(t).Status)
}

func TestActivationTimeoutPreservesUnknownSavedRequest(t *testing.T) {
	ctx, f := newRetryFixture(t)
	f.prepareActivation(t, ctx)
	_, err := f.conn.ExecContext(ctx, `DELETE FROM mining_group_step_dispatch WHERE step_key=$1`, f.state(t).StepKey.UUID)
	require.NoError(t, err)
	expireActivationDeadline(t, f)
	f.miner.fail = true
	f.reconcile(t, ctx)
	require.Equal(t, "blocked", f.state(t).Status)
	require.True(t, f.state(t).Step.Valid)
}

func TestActivationPreparationTimeoutAfterRouteChange(t *testing.T) {
	ctx, f := newRetryFixture(t)
	f.reconcile(t, ctx)
	_, err := f.conn.ExecContext(ctx, `UPDATE discovered_device SET ip_address='192.0.2.99' WHERE id=(SELECT discovered_device_id FROM device WHERE id=$1)`, f.target.DeviceID)
	require.NoError(t, err)
	expireActivationDeadline(t, f)
	calls := len(f.miner.calls)
	f.reconcile(t, ctx)
	require.Equal(t, "failed", f.state(t).Status)
	require.Len(t, f.miner.calls, calls)
	var running int
	require.NoError(t, f.conn.QueryRowContext(ctx, `SELECT count(*) FROM device_write_attempt WHERE attempt_id=$1 AND status='running'`, f.state(t).AttemptID.UUID).Scan(&running))
	require.Zero(t, running)
}

func TestActivationTimeoutPreservesDispatchedRequest(t *testing.T) {
	for _, reason := range []string{"wait for 2 factory run-in reservations to be released before activating groups", "connection lost"} {
		t.Run(reason, func(t *testing.T) {
			ctx, f := newRetryFixture(t)
			f.prepareActivation(t, ctx)
			f.miner.activationErr = errors.New(reason)
			f.reconcile(t, ctx)
			before := f.state(t)
			expireActivationDeadline(t, f)
			f.service = NewService(f.conn, f.miner, f.service.pools, f.service.secrets)
			f.reconcile(t, ctx)
			after := f.state(t)
			require.Equal(t, "blocked", after.Status)
			require.Equal(t, before.StepKey, after.StepKey)
			require.Equal(t, before.Step, after.Step)
			var physicalStatus string
			require.NoError(t, f.conn.QueryRowContext(ctx, `SELECT status FROM device_write_attempt WHERE attempt_id=$1`, after.AttemptID.UUID).Scan(&physicalStatus))
			require.Equal(t, "running", physicalStatus)
			_, err := f.service.Activate(ctx, f.target.DeviceIdentifier, uuid.NewString())
			require.Error(t, err, "an uncertain activation still blocks a new request")
			f.miner.activationErr = nil
			for range 5 {
				f.reconcile(t, ctx)
			}
			require.Equal(t, statusComplete, f.state(t).Status)
		})
	}
}

func TestActivationPreparationDeadlineScheduling(t *testing.T) {
	for _, phase := range []string{"preparation", "dispatched", "confirmed", "unknown dispatch", "expired", "cleanup failed", "enabled", "handoff complete", "other operation"} {
		t.Run(phase, func(t *testing.T) {
			ctx, f := newRetryFixture(t)
			f.prepareActivation(t, ctx)
			switch phase {
			case "dispatched", "confirmed":
				if phase == "dispatched" {
					f.miner.activationErr = errors.New("connection lost")
				}
				f.reconcile(t, ctx)
			case "unknown dispatch":
				_, err := f.conn.ExecContext(ctx, `DELETE FROM mining_group_step_dispatch WHERE step_key=$1`, f.state(t).StepKey.UUID)
				require.NoError(t, err)
			case "enabled":
				_, err := f.conn.ExecContext(ctx, `UPDATE container_mining_group_state SET step=NULL,step_key=NULL,observed=jsonb_set(observed,'{enabled}','true') WHERE device_id=$1`, f.target.DeviceID)
				require.NoError(t, err)
			case "handoff complete":
				_, err := f.conn.ExecContext(ctx, `UPDATE mining_group_pool_handoff SET completed_at=clock_timestamp() WHERE operation_id=$1`, f.state(t).OperationID.UUID)
				require.NoError(t, err)
			case "other operation":
				_, err := f.conn.ExecContext(ctx, `UPDATE container_mining_group_state SET operation_kind='deactivate' WHERE device_id=$1`, f.target.DeviceID)
				require.NoError(t, err)
			}
			row := f.state(t)
			_, err := f.conn.ExecContext(ctx, `UPDATE device_write_attempt SET created_at=clock_timestamp()-INTERVAL '4 minutes 50 seconds' WHERE attempt_id=$1`, row.AttemptID.UUID)
			require.NoError(t, err)
			if phase == "expired" || phase == "cleanup failed" {
				expireActivationDeadline(t, f)
			}
			require.NoError(t, f.service.queries.ScheduleMiningGroupReconciliation(ctx, sqlc.ScheduleMiningGroupReconciliationParams{OrganizationID: row.OrganizationID, DeviceID: row.DeviceID, AttemptID: row.AttemptID, Failed: true, FailureDelayMs: 300000, PreparationCleanupFailed: phase == "cleanup failed"}))
			var onTime, backedOff bool
			require.NoError(t, f.conn.QueryRowContext(ctx, `SELECT s.next_reconcile_at <= a.created_at+INTERVAL '5 minutes',s.next_reconcile_at > clock_timestamp()+INTERVAL '4 minutes' FROM container_mining_group_state s JOIN device_write_attempt a ON a.attempt_id=s.attempt_id WHERE s.device_id=$1`, row.DeviceID).Scan(&onTime, &backedOff))
			require.Equal(t, phase == "preparation" || phase == "expired", onTime)
			require.Equal(t, phase != "preparation" && phase != "expired", backedOff)
		})
	}
}

func TestActivationPreparationTimeoutExemptions(t *testing.T) {
	for _, phase := range []string{"enabled", "handoff complete"} {
		t.Run(phase, func(t *testing.T) {
			ctx, f := newRetryFixture(t)
			f.prepareActivation(t, ctx)
			if phase == "enabled" {
				_, err := f.conn.ExecContext(ctx, `UPDATE container_mining_group_state SET step=NULL,step_key=NULL,observed=jsonb_set(observed,'{enabled}','true') WHERE device_id=$1`, f.target.DeviceID)
				require.NoError(t, err)
			} else {
				_, err := f.conn.ExecContext(ctx, `UPDATE mining_group_pool_handoff SET completed_at=clock_timestamp() WHERE operation_id=$1`, f.state(t).OperationID.UUID)
				require.NoError(t, err)
			}
			expireActivationDeadline(t, f)
			ended, err := f.service.expireActivation(ctx, f.state(t))
			require.NoError(t, err)
			require.False(t, ended)
		})
	}
}

func TestActivationPreparationExpiresWhenReadCrossesDeadline(t *testing.T) {
	ctx, f := newRetryFixture(t)
	// Expire only after the fake enters the read. Runner speed cannot consume
	// the deadline before reconciliation begins.
	started := false
	f.miner.calls = nil
	f.miner.onRequest = func(request sdk.MiningGroupRequest) {
		if !started {
			started = true
			expireActivationDeadline(t, f)
		}
	}
	f.miner.wait = true
	row := f.makeDue(t)
	row.RetryCount = 7
	err := f.service.reconcileScheduledWithTimeout(ctx, row, time.Second)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.True(t, started, "the controller read must start before expiry")
	ended := f.state(t)
	require.Equal(t, "failed", ended.Status)
	require.Contains(t, ended.Message, "Fleet did not send the activation request")
	var physicalStatus string
	require.NoError(t, f.conn.QueryRowContext(ctx, `SELECT status FROM device_write_attempt WHERE attempt_id=$1`, ended.AttemptID.UUID).Scan(&physicalStatus))
	require.Equal(t, "resolved", physicalStatus)
}

func TestActivationPreparationCleanupFailureRetainsBackoff(t *testing.T) {
	ctx, f := newRetryFixture(t)
	expireActivationDeadline(t, f)
	_, err := f.conn.ExecContext(ctx, `CREATE FUNCTION reject_test_expiry() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.status='resolved' THEN RAISE EXCEPTION 'test cleanup failure'; END IF; RETURN NEW; END $$;
CREATE TRIGGER reject_test_expiry BEFORE UPDATE ON device_write_attempt FOR EACH ROW EXECUTE FUNCTION reject_test_expiry();`)
	require.NoError(t, err)
	row := f.makeDue(t)
	row.RetryCount = 7
	require.ErrorContains(t, f.service.reconcileScheduled(ctx, row), "test cleanup failure")
	current := f.state(t)
	require.NotEqual(t, "failed", current.Status)
	var backedOff bool
	require.NoError(t, f.conn.QueryRowContext(ctx, `SELECT next_reconcile_at > clock_timestamp()+INTERVAL '3 minutes' FROM container_mining_group_state WHERE device_id=$1`, current.DeviceID).Scan(&backedOff))
	require.True(t, backedOff, "failed cleanup must not cause a retry on every worker tick")
}

func TestActivationDeadlinePreventsDispatchAfterSuccessfulLateRead(t *testing.T) {
	ctx, f := newRetryFixture(t)
	f.prepareActivation(t, ctx)
	f.miner.calls = nil
	started := false
	f.miner.onRequest = func(request sdk.MiningGroupRequest) {
		if request.Action == "mining_status" {
			started = true
			expireActivationDeadline(t, f)
		}
	}
	// The successful read says mining stopped, but activation must remain unsent.
	_ = f.service.reconcileScheduled(ctx, f.makeDue(t))
	require.True(t, started)
	require.Equal(t, "failed", f.state(t).Status)
	for _, call := range f.miner.calls {
		require.NotEqual(t, operationActivate, call.Action)
	}
	deadline, err := f.service.queries.GetMiningGroupActivationDeadline(ctx, f.state(t).AttemptID.UUID)
	require.NoError(t, err)
	require.False(t, deadline.Dispatched)
}
