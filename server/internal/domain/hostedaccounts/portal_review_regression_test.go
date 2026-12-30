package hostedaccounts_test

import (
	"testing"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestPortalReadbackMissingBoardDoesNotBackOffSiblings(t *testing.T) {
	f := newPortalReadbackRegressionFixture(t, true)
	ctx := f.accountContext(t)
	_, err := f.db.ExecContext(ctx, `UPDATE pool_lifecycle_transition SET state='superseded' WHERE organization_id=$1`, f.org)
	require.NoError(t, err)
	// Omit another owner's board from an otherwise valid controller observation.
	f.device.result.Groups[0].MACs = f.device.result.Groups[0].MACs[:2]
	q := sqlc.New(f.db)
	require.NoError(t, q.RegisterPoolReadbackControllers(ctx))
	for range 5 {
		checkErr := f.checker.CheckControllerPools(ctx, f.controller)
		require.NoError(t, checkErr)
		require.NoError(t, q.FinishPoolReadbackController(ctx, sqlc.FinishPoolReadbackControllerParams{DeviceID: f.controller, Failed: checkErr != nil}))
	}
	var failures int
	var delay float64
	require.NoError(t, f.db.QueryRowContext(ctx, `SELECT failures,extract(epoch FROM next_check_at-clock_timestamp()) FROM pool_readback_schedule WHERE device_id=$1`, f.controller).Scan(&failures, &delay))
	require.Zero(t, failures)
	require.InDelta(t, 60, delay, 2)
	status, err := f.service.GetHashboardPoolStatus(ctx, f.account.AccountID, []int64{f.boards[0].HashboardID})
	require.NoError(t, err)
	require.False(t, status[0].Stale)
	var state, code string
	require.NoError(t, f.db.QueryRowContext(ctx, `SELECT state,result_code FROM pool_hashboard_readback WHERE installation_id=$1`, f.boards[2].InstallationID).Scan(&state, &code))
	require.Equal(t, "unavailable", state)
	require.Equal(t, "check_unavailable", code)
}

func TestPortalStatusMixedActiveAndPendingBoards(t *testing.T) {
	f := newPortalReadbackRegressionFixture(t, false)
	ctx := f.accountContext(t)
	config, err := f.service.Create(ctx, f.account.AccountID, poolconfigurations.RevisionOptions{Name: "Pending", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://pool.example", Username: "payout"}}})
	require.NoError(t, err)
	operation := uuid.NewString()
	_, err = f.db.ExecContext(ctx, `INSERT INTO mining_group_request(organization_id,request_id,device_id,fingerprint) VALUES($1,$2,$3,'pending-test')`, f.org, operation, f.controller)
	require.NoError(t, err)
	_, err = f.db.ExecContext(ctx, `INSERT INTO mining_group_pool_handoff(organization_id,operation_id,device_id,captured,completed_at,placement_pending) VALUES($1,$2,$3,'{"PartialTransfer":true}',now(),true)`, f.org, operation, f.controller)
	require.NoError(t, err)
	_, err = f.db.ExecContext(ctx, `INSERT INTO pool_configuration_group_snapshot(snapshot_id,organization_id,device_id,configuration_id,revision_id,slots) SELECT 'pending-test',$1,$2,configuration_id,revision_id,slots FROM pool_configuration_revision WHERE revision_id=$3`, f.org, f.controller, config.RevisionID)
	require.NoError(t, err)
	_, err = f.db.ExecContext(ctx, `INSERT INTO activation_pool_board_intent(organization_id,device_id,hashboard_id,operation_id,snapshot_id,mac_address,serial,account_id,ownership_revision) VALUES($1,$2,$3,$4,'pending-test',$5,'pending-board',$6,0)`, f.org, f.controller, f.boards[1].HashboardID, operation, f.boards[1].MacAddress, f.account.ID)
	require.NoError(t, err)
	status, err := f.service.GetHashboardPoolStatus(ctx, f.account.AccountID, []int64{f.boards[0].HashboardID, f.boards[1].HashboardID})
	require.NoError(t, err)
	require.Len(t, status, 2)
	require.NotNil(t, status[0].EffectiveWorkerName)
	require.Equal(t, "placement_pending", status[1].State)
	require.Nil(t, status[1].EffectiveWorkerName)
	require.True(t, status[1].Stale)
}

func TestPortalExpiredReadbackPreservesAssignedStateAndUncertainty(t *testing.T) {
	for _, source := range []string{"none", "assignment", "evidence"} {
		t.Run(source, func(t *testing.T) {
			f := newPortalReadbackRegressionFixture(t, false)
			ctx := f.accountContext(t)
			_, err := f.db.ExecContext(ctx, `UPDATE pool_lifecycle_transition SET state='superseded' WHERE organization_id=$1`, f.org)
			require.NoError(t, err)
			config, err := f.service.Create(ctx, f.account.AccountID, poolconfigurations.RevisionOptions{Name: "Assigned", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://pool.example", Username: "previous-owner"}}})
			require.NoError(t, err)
			review, err := f.service.ReviewBoards(ctx, f.account.AccountID, config.ID, config.Version, poolconfigurations.BoardSelection{HashboardIDs: []int64{f.boards[0].HashboardID}})
			require.NoError(t, err)
			saved, err := f.service.ConfirmReview(ctx, f.account.AccountID, review.ID, poolconfigurations.Confirmation{Password: "actor-password"})
			require.NoError(t, err)
			target := poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetInstallation, ID: f.boards[0].InstallationID, DeviceID: f.controller}
			require.NoError(t, db.WithTransactionNoResult(ctx, f.db, func(q sqlc.Querier) error {
				scope := poolconfigurations.Scope{OrganizationID: f.org, AccountID: f.account.ID}
				attempt, err := f.repo.ClaimTarget(ctx, q, scope, saved.Operation.ID, target)
				if err != nil {
					return err
				}
				return f.repo.FinishTarget(ctx, q, scope, saved.Operation.ID, target, attempt, "applied_unverified", "readback_unavailable")
			}))
			require.NoError(t, f.checker.CheckControllerPools(ctx, f.controller))
			_, err = f.db.ExecContext(ctx, `UPDATE pool_configuration_operation_target SET updated_at=now()-interval '10 minutes' WHERE operation_id=$1`, saved.Operation.ID)
			require.NoError(t, err)
			code := ""
			if source == "assignment" {
				code = "write_uncertain"
			}
			_, err = f.db.ExecContext(ctx, `UPDATE pool_configuration_observation SET observed_at=now()-interval '6 minutes',result_code=$2 WHERE organization_id=$1`, f.org, code)
			require.NoError(t, err)
			code = "check_unavailable"
			if source == "evidence" {
				code = "write_uncertain"
			}
			_, err = f.db.ExecContext(ctx, `UPDATE pool_hashboard_readback SET checked_at=now()-interval '5 minutes',observed_at=now()-interval '5 minutes',result_code=$2 WHERE organization_id=$1`, f.org, code)
			require.NoError(t, err)
			statuses, err := f.service.GetHashboardPoolStatus(ctx, f.account.AccountID, []int64{f.boards[0].HashboardID})
			require.NoError(t, err)
			require.Equal(t, "applied_unverified", statuses[0].State)
			require.True(t, statuses[0].Stale)
			want := "check_unavailable"
			if source != "none" {
				want = "write_uncertain"
			}
			require.Equal(t, want, statuses[0].ResultCode)
			fleet, err := f.service.GetBoardAssignments(ctx, f.account.AccountID, poolconfigurations.BoardSelection{HashboardIDs: []int64{f.boards[0].HashboardID}})
			require.NoError(t, err)
			require.Equal(t, statuses[0].State, fleet.Assignments[0].State)
			require.Equal(t, want, fleet.Assignments[0].ResultCode)
		})
	}
}

func TestPortalFailedReadbackRemainsStaleWithWriteWarning(t *testing.T) {
	f := newPortalReadbackRegressionFixture(t, false)
	ctx := f.accountContext(t)
	_, err := f.db.ExecContext(ctx, `UPDATE pool_lifecycle_transition SET state='superseded' WHERE organization_id=$1`, f.org)
	require.NoError(t, err)
	q := sqlc.New(f.db)
	for _, code := range []string{"write_uncertain", "update_in_progress"} {
		t.Run(code, func(t *testing.T) {
			require.NoError(t, f.checker.CheckControllerPools(ctx, f.controller))
			before, err := f.service.GetHashboardPoolStatus(ctx, f.account.AccountID, []int64{f.boards[0].HashboardID})
			require.NoError(t, err)
			require.False(t, before[0].Stale)
			// The shared cache writer receives no observation after a failed read,
			// while the controller's write warning takes precedence in ResultCode.
			require.NoError(t, q.SaveHashboardReadback(ctx, sqlc.SaveHashboardReadbackParams{OrganizationID: f.org, InstallationID: f.boards[0].InstallationID, AccountID: f.account.ID, State: "unavailable", ResultCode: code, Expected: []byte("[]"), Reported: []byte("[]")}))
			after, err := f.service.GetHashboardPoolStatus(ctx, f.account.AccountID, []int64{f.boards[0].HashboardID})
			require.NoError(t, err)
			require.True(t, after[0].Stale)
			require.Equal(t, code, after[0].ResultCode)
			require.Equal(t, before[0].ObservedAt, after[0].ObservedAt)
			require.Equal(t, before[0].Reported, after[0].Reported)
		})
	}
}
