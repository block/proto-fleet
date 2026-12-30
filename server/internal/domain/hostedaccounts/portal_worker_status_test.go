package hostedaccounts_test

import (
	"testing"

	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/stretchr/testify/require"
)

func TestPortalEffectiveWorkerNameUsesAssignmentTarget(t *testing.T) {
	for _, kind := range []string{"unassigned", poolconfigurations.TargetInstallation, poolconfigurations.TargetDevice} {
		t.Run(kind, func(t *testing.T) {
			f := newPortalReadbackRegressionFixture(t, false)
			ctx := f.accountContext(t)
			board := f.boards[0]
			_, err := f.db.ExecContext(ctx, "UPDATE pool_lifecycle_transition SET state='superseded' WHERE organization_id=$1", f.org)
			require.NoError(t, err)
			_, err = f.db.ExecContext(ctx, "UPDATE device SET worker_name='rack' WHERE id=$1", f.controller)
			require.NoError(t, err)
			_, err = f.db.ExecContext(ctx, "UPDATE hashboard SET worker_name='board-worker',worker_name_mode='custom' WHERE id=$1", board.HashboardID)
			require.NoError(t, err)
			want := "board-worker"
			if kind != "unassigned" {
				config, err := f.service.Create(ctx, f.account.AccountID, poolconfigurations.RevisionOptions{Name: "Worker status", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://pool.example", Username: "payout", WorkerTemplate: "{miner_name}"}}})
				require.NoError(t, err)
				var review poolconfigurations.Review
				if kind == poolconfigurations.TargetDevice {
					_, err = f.db.ExecContext(ctx, "UPDATE container_mining_group_state SET observed=jsonb_set(observed,'{enabled}','false'),observed_at=clock_timestamp() WHERE device_id=$1", f.controller)
					require.NoError(t, err)
					review, err = f.service.ReviewAssignment(ctx, f.account.AccountID, config.ID, config.Version, []poolconfigurations.AssignmentTarget{{Kind: kind, ID: f.controller, DeviceID: f.controller}})
					want = "rack"
				} else {
					review, err = f.service.ReviewBoards(ctx, f.account.AccountID, config.ID, config.Version, poolconfigurations.BoardSelection{HashboardIDs: []int64{board.HashboardID}})
				}
				require.NoError(t, err)
				_, err = f.service.ConfirmReview(ctx, f.account.AccountID, review.ID, poolconfigurations.Confirmation{Password: "actor-password"})
				require.NoError(t, err)
			}
			statuses, err := f.service.GetHashboardPoolStatus(ctx, f.account.AccountID, []int64{board.HashboardID})
			require.NoError(t, err)
			require.Len(t, statuses, 1)
			status := statuses[0]
			require.Equal(t, want, status.GetEffectiveWorkerName())
			require.Equal(t, "board-worker", status.GetWorkerName().GetName(), "the saved board choice remains separate from the effective assignment name")
			if kind != "unassigned" {
				require.Len(t, status.Expected, 1)
				require.Equal(t, "payout."+want, status.Expected[0].Username)
			}
		})
	}
}
