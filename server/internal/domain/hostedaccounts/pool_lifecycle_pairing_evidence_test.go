package hostedaccounts_test

import (
	"context"
	"testing"
	"time"

	hostedpb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestContainerPairingWaitsForInventoryFromCurrentCycle(t *testing.T) {
	f, worker, device, _, captured, _, controller, emptyModule, _ := newContainerPairingInventoryFixture(t, true)
	_, err := f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET removed_at=clock_timestamp() WHERE device_id=$1 AND removed_at IS NULL`, controller)
	require.NoError(t, err)
	_, err = f.db.ExecContext(t.Context(), `UPDATE hashboard_slot s SET occupancy='empty',hashboard_id=NULL FROM container_module m,container_tank tank WHERE s.module_id=m.id AND m.tank_id=tank.id AND tank.device_id=$1`, controller)
	require.NoError(t, err)
	publishPairingEvidence(t, f, controller, "0 seconds")
	q := sqlc.New(f.db)
	for _, status := range []sqlc.PairingStatusEnum{sqlc.PairingStatusEnumUNPAIRED, sqlc.PairingStatusEnumPAIRED} {
		_, err := q.UpsertDevicePairing(t.Context(), sqlc.UpsertDevicePairingParams{DeviceID: controller, PairingStatus: status})
		require.NoError(t, err)
	}
	var parent uuid.UUID
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT transition_id FROM pool_lifecycle_transition WHERE device_id=$1 AND asset_kind=0 AND state='pending'`, controller).Scan(&parent))
	err = worker.ProcessLifecycle(t.Context(), parent)
	require.ErrorIs(t, err, fleeterror.NewFailedPreconditionError("container inventory is incomplete or stale; waiting for confirmed slots and board ownership"))
	before, err := q.GetPoolLifecycleTransition(t.Context(), parent)
	require.NoError(t, err)
	require.Equal(t, "pending", before.State)
	var children int
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM pool_lifecycle_transition WHERE device_id=$1 AND asset_kind=7 AND pairing_cycle_id=$2`, controller, before.PairingCycleID).Scan(&children))
	require.Zero(t, children, "the previous cycle's empty slots cannot finish the new parent")
	_, err = f.db.ExecContext(t.Context(), `DELETE FROM hashboard_slot WHERE module_id=$1 AND position=1`, emptyModule)
	require.NoError(t, err)
	board := f.miningBoard(t, emptyModule, controller, 1)
	publishPairingEvidence(t, f, controller, "0 seconds")
	require.NoError(t, worker.ProcessLifecycle(t.Context(), parent))
	assertContainerPairingExpansion(t, f, controller, parent, captured, 1)
	var childBoard int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT asset_id FROM pool_lifecycle_transition WHERE device_id=$1 AND asset_kind=7 AND pairing_cycle_id=$2`, controller, before.PairingCycleID).Scan(&childBoard))
	require.Equal(t, board, childBoard)
	after, err := q.GetPoolLifecycleTransition(t.Context(), parent)
	require.NoError(t, err)
	require.JSONEq(t, string(before.PairingDefaults), string(after.PairingDefaults))
	require.Zero(t, device.writes)
}

func TestContainerPairingRejectsInventoryThatExpiresDuringLockWait(t *testing.T) {
	f, worker, device, _, _, _, controller, _, parent := newContainerPairingInventoryFixture(t, true)
	publishPairingEvidence(t, f, controller, "118 seconds")
	var historicalParent uuid.UUID
	require.NoError(t, f.db.QueryRowContext(t.Context(), `INSERT INTO pool_lifecycle_transition(organization_id,device_id,asset_kind,asset_id,reason,pairing_cycle_id,pairing_defaults,created_at) SELECT p.organization_id,p.device_id,p.asset_kind,p.asset_id,p.reason,p.pairing_cycle_id,p.pairing_defaults,inventory.observed_at-INTERVAL '1 second' FROM pool_lifecycle_transition p JOIN container_inventory inventory ON inventory.device_id=p.device_id WHERE p.transition_id=$1 RETURNING transition_id`, parent).Scan(&historicalParent))
	_, err := f.db.ExecContext(t.Context(), `UPDATE pool_lifecycle_transition SET state='superseded' WHERE transition_id=$1`, parent)
	require.NoError(t, err)
	parent = historicalParent
	blocker, err := f.db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer blocker.Rollback()
	var blockerPID int
	require.NoError(t, blocker.QueryRowContext(t.Context(), `SELECT pg_backend_pid()`).Scan(&blockerPID))
	require.NoError(t, sqlc.New(blocker).LockHostedAccountAssetInventory(t.Context(), []int64{controller}))
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	finished := make(chan error, 1)
	go func() { finished <- worker.ProcessLifecycle(ctx, parent) }()
	require.Eventually(t, func() bool {
		var waiting bool
		err := f.db.QueryRowContext(t.Context(), `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE datname=current_database() AND $1=ANY(pg_blocking_pids(pid)))`, blockerPID).Scan(&waiting)
		return err == nil && waiting
	}, time.Second, 10*time.Millisecond, "the worker must start its transaction before inventory expires")
	require.Eventually(t, func() bool {
		var expired bool
		err := f.db.QueryRowContext(t.Context(), `SELECT clock_timestamp()>observed_at+INTERVAL '2 minutes' FROM container_inventory WHERE device_id=$1`, controller).Scan(&expired)
		return err == nil && expired
	}, 3*time.Second, 10*time.Millisecond)
	require.NoError(t, blocker.Commit())
	select {
	case err := <-finished:
		require.ErrorIs(t, err, fleeterror.NewFailedPreconditionError("container inventory is incomplete or stale; waiting for confirmed slots and board ownership"))
	case <-ctx.Done():
		t.Fatal("pool preparation did not finish after the inventory lock was released")
	}
	row, err := sqlc.New(f.db).GetPoolLifecycleTransition(t.Context(), parent)
	require.NoError(t, err)
	require.Equal(t, "pending", row.State)
	var children int
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM pool_lifecycle_transition WHERE device_id=$1 AND asset_kind=7 AND reason='pairing'`, controller).Scan(&children))
	require.Zero(t, children)
	require.Zero(t, device.writes)
}

func TestContainerPairingDefaultWithDisabledGroupsSkipsOnlyConfirmedEmptyModules(t *testing.T) {
	for _, scenario := range []string{"confirmed empty", "unknown slot", "mixed ownership"} {
		t.Run(scenario, func(t *testing.T) {
			f, worker, device, _, captured, module, controller, emptyModule, parent := newContainerPairingInventoryFixture(t, true)
			device.result.Enabled = false
			_, err := f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET metadata=jsonb_build_object('macAddress','02:00:00:00:00:0'||position) WHERE device_id=$1`, controller)
			require.NoError(t, err)
			if scenario == "mixed ownership" {
				var board int64
				require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT hashboard_id FROM hashboard_installation WHERE module_id=$1 AND removed_at IS NULL ORDER BY position LIMIT 1`, module).Scan(&board))
				require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(7, board, 0)))
				q := sqlc.New(f.db)
				for _, status := range []sqlc.PairingStatusEnum{sqlc.PairingStatusEnumUNPAIRED, sqlc.PairingStatusEnumPAIRED} {
					_, err := q.UpsertDevicePairing(t.Context(), sqlc.UpsertDevicePairingParams{DeviceID: controller, PairingStatus: status})
					require.NoError(t, err)
				}
				require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT transition_id FROM pool_lifecycle_transition WHERE device_id=$1 AND asset_kind=0 AND state='pending'`, controller).Scan(&parent))
			}
			publishPairingEvidence(t, f, controller, "0 seconds")
			require.NoError(t, worker.ProcessLifecycle(t.Context(), parent))
			if scenario == "unknown slot" {
				_, err := f.db.ExecContext(t.Context(), `UPDATE hashboard_slot SET occupancy='unknown' WHERE module_id=$1 AND position=3`, emptyModule)
				require.NoError(t, err)
			}
			var child uuid.UUID
			require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT transition_id FROM pool_lifecycle_transition WHERE device_id=$1 AND asset_kind=7 AND reason='pairing' AND owner_account_id=0 AND state='pending' ORDER BY asset_id LIMIT 1`, controller).Scan(&child))
			err = worker.ProcessLifecycle(t.Context(), child)
			if scenario != "confirmed empty" {
				require.Error(t, err)
				if scenario == "mixed ownership" {
					require.True(t, fleeterror.IsForbiddenError(err), "empty modules must not hide another board's owner")
				} else {
					require.ErrorContains(t, err, "missing or conflicting locations")
				}
				row, err := sqlc.New(f.db).GetPoolLifecycleTransition(t.Context(), child)
				require.NoError(t, err)
				require.Equal(t, "pending", row.State)
				require.False(t, row.OperationID.Valid)
				require.Zero(t, device.writes)
				return
			}
			require.NoError(t, err, "the captured default must pass whole-container authorization")
			var operationChild uuid.UUID
			require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT transition_id FROM pool_lifecycle_transition WHERE device_id=$1 AND asset_kind=7 AND operation_id IS NOT NULL`, controller).Scan(&operationChild))
			row, err := sqlc.New(f.db).GetPoolLifecycleTransition(t.Context(), operationChild)
			require.NoError(t, err)
			require.Equal(t, poolconfigurations.TargetDevice, row.TargetKind)
			require.Equal(t, captured.ID, row.ConfigurationID.String)
			require.NoError(t, worker.Execute(t.Context(), f.org, row.OperationID.String, poolconfigurations.AssignmentTarget{Kind: row.TargetKind, ID: row.TargetID, DeviceID: controller}))
			require.Equal(t, 1, device.writes)
			require.Equal(t, "captured", device.pools[0].Username)
			var state string
			require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT state FROM pool_configuration_operation_target WHERE operation_id=$1`, row.OperationID.String).Scan(&state))
			require.Equal(t, "verified", state)
		})
	}
}

func publishPairingEvidence(t *testing.T, f poolStepUpFixture, controller int64, age string) {
	t.Helper()
	_, err := f.db.ExecContext(t.Context(), `UPDATE container_inventory SET observed_at=clock_timestamp()-$2::interval,hashboard_inventory_complete=true,unlocated_hashboards='[]' WHERE device_id=$1`, controller, age)
	require.NoError(t, err)
	for _, statement := range []string{
		`UPDATE container_module m SET last_seen_at=inventory.observed_at FROM container_tank tank,container_inventory inventory WHERE tank.id=m.tank_id AND inventory.device_id=tank.device_id AND tank.device_id=$1`,
		`UPDATE hashboard_slot s SET observed_at=m.last_seen_at FROM container_module m,container_tank tank WHERE s.module_id=m.id AND tank.id=m.tank_id AND tank.device_id=$1`,
	} {
		_, err := f.db.ExecContext(t.Context(), statement, controller)
		require.NoError(t, err)
	}
}
