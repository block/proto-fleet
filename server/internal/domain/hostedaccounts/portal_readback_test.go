package hostedaccounts_test

import (
	"errors"
	"testing"
	"time"

	hostedpb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/block/proto-fleet/server/internal/domain/poolapplications"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
)

func TestPortalReadbackSharesControllerAndPreservesEvidence(t *testing.T) {
	f := newPoolStepUpFixture(t)
	_, _, _, cipher, _ := poolFixture(t, f.fixture)
	ctx, err := hostedaccounts.WithRequestAccountID(f.sessionContext(t), f.account.AccountID)
	require.NoError(t, err)
	module, controller := f.miningModule(t)
	_, err = f.db.ExecContext(ctx, `UPDATE hashboard_installation SET metadata=jsonb_build_object('macAddress','board-' || id::text) WHERE module_id=$1`, module)
	require.NoError(t, err)
	require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(6, module, 0)))
	// The allocation's automatic clear has settled before this observation.
	_, err = f.db.ExecContext(ctx, `UPDATE pool_lifecycle_transition SET state='superseded' WHERE organization_id=$1`, f.org)
	require.NoError(t, err)
	rows, err := sqlc.New(f.db).ListPoolSelectionBoards(ctx, sqlc.ListPoolSelectionBoardsParams{OrgID: f.org, ModuleIds: []int64{module}})
	require.NoError(t, err)
	require.Len(t, rows, 3)
	ids, macs := []int64{}, []string{}
	for _, row := range rows {
		ids = append(ids, row.HashboardID)
		macs = append(macs, row.MacAddress)
	}
	device := &poolContainer{result: sdk.MiningGroupResult{Supported: true, Enabled: true, Groups: []sdk.MiningGroup{{MACs: macs, Pools: []sdk.MiningGroupPool{{URL: "stratum+tcp://pool.example", Username: "payout", Enabled: true}}}}}}
	reviewer := poolapplications.NewReviewer(f.pools, poolCapabilities{sdk.CapabilityPoolConfig: true})
	repo := poolconfigurations.NewRepository(cipher)
	checker := poolapplications.NewChecker(f.db, reviewer, poolMinerGetter{device}, cipher, f.pools)
	service := poolconfigurations.NewService(f.db, repo, f.pools, reviewer).WithChecker(checker)
	require.NoError(t, checker.CheckControllerPools(t.Context(), controller))
	require.Equal(t, 1, device.observations)
	status, err := service.GetHashboardPoolStatus(ctx, f.account.AccountID, ids)
	require.NoError(t, err)
	require.Len(t, status, 3)
	for _, board := range status {
		require.Equal(t, "device_configuration", board.State)
		require.False(t, board.Stale)
		require.Len(t, board.Reported, 1)
	}
	observed := status[0].ObservedAt.AsTime()
	for range 3 {
		_, err = service.GetHashboardPoolStatus(ctx, f.account.AccountID, ids)
		require.NoError(t, err)
	}
	require.Equal(t, 1, device.observations, "portal polling must not contact hardware")
	device.readError = errors.New("private credentials in driver error")
	require.Error(t, checker.CheckControllerPools(t.Context(), controller))
	status, err = service.GetHashboardPoolStatus(ctx, f.account.AccountID, ids)
	require.NoError(t, err)
	require.Equal(t, "unavailable", status[0].State)
	require.True(t, status[0].Stale)
	require.Equal(t, observed, status[0].ObservedAt.AsTime())
	require.Len(t, status[0].Reported, 1)
	require.Equal(t, "check_unavailable", status[0].ResultCode)

	device.readError = nil
	for _, state := range []string{"uncertain", "failed", "completed"} {
		_, err = f.db.ExecContext(ctx, `UPDATE pool_lifecycle_transition SET state=$2, result_code='clear_test',updated_at=clock_timestamp() WHERE organization_id=$1`, f.org, state)
		require.NoError(t, err)
		require.NoError(t, checker.CheckControllerPools(t.Context(), controller))
		status, err = service.GetHashboardPoolStatus(ctx, f.account.AccountID, ids)
		require.NoError(t, err)
		if state == "completed" {
			require.Equal(t, "device_configuration", status[0].State, "new observations replace completed clear status")
		} else {
			require.Equal(t, state, status[0].State, "readback must retain unfinished lifecycle status")
			require.Equal(t, "clear_test", status[0].ResultCode)
		}
	}
	_, err = f.db.ExecContext(ctx, `UPDATE pool_lifecycle_transition SET state='superseded' WHERE organization_id=$1`, f.org)
	require.NoError(t, err)
	// An available empty group is different from a failed observation.
	device.result.Groups[0].Pools = nil
	require.NoError(t, checker.CheckControllerPools(t.Context(), controller))
	status, err = service.GetHashboardPoolStatus(ctx, f.account.AccountID, ids)
	require.NoError(t, err)
	require.Empty(t, status[0].State)
	require.False(t, status[0].Stale)
	device.result.Groups[0].Pools = []sdk.MiningGroupPool{{URL: "stratum+tcp://pool.example", Username: "payout", Enabled: true}}
	config, err := service.Create(ctx, f.account.AccountID, poolconfigurations.RevisionOptions{Name: "New", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://pool.example", Username: "payout"}}})
	require.NoError(t, err)
	review, err := service.ReviewBoards(ctx, f.account.AccountID, config.ID, config.Version, poolconfigurations.BoardSelection{HashboardIDs: ids})
	require.NoError(t, err)
	saved, err := service.ConfirmReview(ctx, f.account.AccountID, review.ID, poolconfigurations.Confirmation{Password: "actor-password"})
	require.NoError(t, err)
	require.NoError(t, checker.CheckControllerPools(t.Context(), controller))
	status, err = service.GetHashboardPoolStatus(ctx, f.account.AccountID, ids)
	require.NoError(t, err)
	for _, board := range status {
		require.Equal(t, "pending", board.State)
		require.False(t, board.CurrentAssignment)
		require.Len(t, board.Expected, 1)
	}
	// Represent completed application; the readback worker must not issue writes.
	for _, row := range rows {
		target := poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetInstallation, ID: row.InstallationID, DeviceID: controller}
		require.NoError(t, db.WithTransactionNoResult(ctx, f.db, func(q sqlc.Querier) error {
			scope := poolconfigurations.Scope{OrganizationID: f.org, AccountID: f.account.ID}
			attempt, err := repo.ClaimTarget(ctx, q, scope, saved.Operation.ID, target)
			if err != nil {
				return err
			}
			return repo.FinishTarget(ctx, q, scope, saved.Operation.ID, target, attempt, "applied_unverified", "readback_unavailable")
		}))
	}
	require.NoError(t, checker.CheckControllerPools(t.Context(), controller))
	status, err = service.GetHashboardPoolStatus(ctx, f.account.AccountID, ids)
	require.NoError(t, err)
	require.Equal(t, "verified", status[0].State)
	require.True(t, status[0].CurrentAssignment)

	// A naming change must invalidate previous verification even before the next check.
	_, err = f.db.ExecContext(ctx, `UPDATE hashboard SET worker_name='new-worker' WHERE id=$1`, ids[0])
	require.NoError(t, err)
	status, err = service.GetHashboardPoolStatus(ctx, f.account.AccountID, ids)
	require.NoError(t, err)
	require.NotEqual(t, "verified", status[0].State)
	require.False(t, status[0].CurrentAssignment)
	require.Empty(t, status[0].Reported)
	_, err = f.db.ExecContext(ctx, `UPDATE hashboard SET worker_name=NULL WHERE id=$1`, ids[0])
	require.NoError(t, err)
	device.result.Groups[0].Pools[0].Username = "different"
	require.NoError(t, checker.CheckControllerPools(t.Context(), controller))
	status, err = service.GetHashboardPoolStatus(ctx, f.account.AccountID, ids)
	require.NoError(t, err)
	require.Equal(t, "different", status[0].State)
	fleet, err := service.GetBoardAssignments(ctx, f.account.AccountID, poolconfigurations.BoardSelection{HashboardIDs: ids})
	require.NoError(t, err)
	require.Equal(t, status[0].State, fleet.Assignments[0].State)
	_, err = f.db.ExecContext(ctx, `UPDATE pool_hashboard_readback SET checked_at=$2,observed_at=$2 WHERE organization_id=$1`, f.org, time.Now().Add(-10*time.Minute))
	require.NoError(t, err)
	status, err = service.GetHashboardPoolStatus(ctx, f.account.AccountID, ids)
	require.NoError(t, err)
	require.True(t, status[0].Stale)
	require.Zero(t, device.writes)
}

func TestPortalReadbackSchedulerBackoff(t *testing.T) {
	f := newPoolStepUpFixture(t)
	_, controller := f.miningModule(t)
	q := sqlc.New(f.db)
	require.NoError(t, q.RegisterPoolReadbackControllers(t.Context()))
	ids, err := q.ClaimPoolReadbackControllers(t.Context())
	require.NoError(t, err)
	require.Contains(t, ids, controller)
	again, err := q.ClaimPoolReadbackControllers(t.Context())
	require.NoError(t, err)
	require.NotContains(t, again, controller, "a second replica cannot claim the lease")
	for i := 1; i <= 5; i++ {
		require.NoError(t, q.FinishPoolReadbackController(t.Context(), sqlc.FinishPoolReadbackControllerParams{DeviceID: controller, Failed: true}))
		var failures int
		var delay float64
		require.NoError(t, f.db.QueryRowContext(t.Context(), "SELECT failures,extract(epoch FROM next_check_at-clock_timestamp()) FROM pool_readback_schedule WHERE device_id=$1", controller).Scan(&failures, &delay))
		require.Equal(t, min(i, 4), failures)
		require.InDelta(t, float64(60*(int(1)<<min(i, 4))), delay, 2)
	}
	require.NoError(t, q.FinishPoolReadbackController(t.Context(), sqlc.FinishPoolReadbackControllerParams{DeviceID: controller}))
	var failures int
	require.NoError(t, f.db.QueryRowContext(t.Context(), "SELECT failures FROM pool_readback_schedule WHERE device_id=$1", controller).Scan(&failures))
	require.Zero(t, failures)
}
