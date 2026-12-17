package mininggroups

import (
	"errors"
	"testing"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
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
			if lost {
				require.Equal(t, "failed", f.state(t).Status)
				require.Contains(t, f.state(t).Message, "unconfirmed")
			} else {
				require.Equal(t, statusComplete, f.state(t).Status)
			}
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
	require.Equal(t, "failed", f.state(t).Status)
	require.Contains(t, f.state(t).Message, "unconfirmed")
}

func TestActivationTimeoutEndsUnknownSavedRequest(t *testing.T) {
	ctx, f := newRetryFixture(t)
	f.prepareActivation(t, ctx)
	_, err := f.conn.ExecContext(ctx, `DELETE FROM mining_group_step_dispatch WHERE step_key=$1`, f.state(t).StepKey.UUID)
	require.NoError(t, err)
	expireActivationDeadline(t, f)
	f.miner.fail = true
	f.reconcile(t, ctx)
	require.Equal(t, "failed", f.state(t).Status)
	require.Contains(t, f.state(t).Message, "unconfirmed")
	require.False(t, f.state(t).Step.Valid)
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

func TestActivationRetryTimeout(t *testing.T) {
	for _, reason := range []string{"wait for 2 factory run-in reservations to be released before activating groups", "connection lost"} {
		t.Run(reason, func(t *testing.T) {
			ctx, f := newRetryFixture(t)
			f.prepareActivation(t, ctx)
			f.miner.activationErr = errors.New(reason)
			f.reconcile(t, ctx)
			require.Equal(t, "blocked", f.state(t).Status)
			f.reconcile(t, ctx)
			require.Equal(t, "blocked", f.state(t).Status, "retry before the deadline")
			expireActivationDeadline(t, f)
			f.service = NewService(f.conn, f.miner, f.service.pools, f.service.secrets)
			calls := len(f.miner.calls)
			f.reconcile(t, ctx)
			ended := f.state(t)
			require.Equal(t, "failed", ended.Status)
			require.Contains(t, ended.Message, "unconfirmed")
			require.False(t, ended.Step.Valid)
			require.Len(t, f.miner.calls, calls)
			var physicalStatus, outcome string
			require.NoError(t, f.conn.QueryRowContext(ctx, `SELECT status,write_outcome::text FROM device_write_attempt WHERE attempt_id=$1`, ended.AttemptID.UUID).Scan(&physicalStatus, &outcome))
			require.Equal(t, "resolved", physicalStatus)
			require.Contains(t, outcome, "unconfirmed")
			f.miner.activationErr = nil
			f.reconcile(t, ctx)
			require.False(t, f.miner.enabled, "clearing the prerequisite does not resume the ended request")
			_, err := f.service.Activate(ctx, f.target.DeviceIdentifier, uuid.NewString())
			require.NoError(t, err)
			for range 5 {
				f.reconcile(t, ctx)
			}
			require.Equal(t, statusComplete, f.state(t).Status)
		})
	}
}

func TestActivationRetryBackoffStopsAtDeadline(t *testing.T) {
	for _, confirmed := range []bool{false, true} {
		t.Run(map[bool]string{false: "unconfirmed", true: "confirmed"}[confirmed], func(t *testing.T) {
			ctx, f := newRetryFixture(t)
			f.prepareActivation(t, ctx)
			if !confirmed {
				f.miner.activationErr = errors.New("wait for 2 factory run-in reservations to be released before activating groups")
			}
			f.reconcile(t, ctx)
			row := f.state(t)
			_, err := f.conn.ExecContext(ctx, `UPDATE device_write_attempt SET created_at=clock_timestamp()-INTERVAL '4 minutes 50 seconds' WHERE attempt_id=$1`, row.AttemptID.UUID)
			require.NoError(t, err)
			require.NoError(t, f.service.queries.ScheduleMiningGroupReconciliation(ctx, sqlc.ScheduleMiningGroupReconciliationParams{OrganizationID: row.OrganizationID, DeviceID: row.DeviceID, AttemptID: row.AttemptID, Failed: true, FailureDelayMs: 300000}))
			var onTime bool
			require.NoError(t, f.conn.QueryRowContext(ctx, `SELECT s.next_reconcile_at <= a.created_at+INTERVAL '5 minutes' FROM container_mining_group_state s JOIN device_write_attempt a ON a.attempt_id=s.attempt_id WHERE s.device_id=$1`, row.DeviceID).Scan(&onTime))
			require.Equal(t, !confirmed, onTime, "cap only unconfirmed activation retries at the deadline")
		})
	}
}
