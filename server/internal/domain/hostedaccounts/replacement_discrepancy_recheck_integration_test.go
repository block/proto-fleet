package hostedaccounts_test

import (
	"testing"

	pb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/stretchr/testify/require"
)

// Confirming a reviewed discrepancy whose evidence still holds transfers the
// allocation: the under-lock recheck finds the outgoing board still an open
// discrepancy and lets the replacement proceed.
func TestReplaceHashboardFromDiscrepancyConfirmsActiveSuggestion(t *testing.T) {
	f := setup(t)
	client := f.client(t, "Client", f.user, hostedaccounts.AllCapabilities)
	module, controller := f.miningModule(t)
	var oldBoard int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT hashboard_id FROM hashboard_installation WHERE module_id=$1 AND position=1`, module).Scan(&oldBoard))
	require.NoError(t, f.allocate(t, f.host, f.root, client.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(7, oldBoard, 0)))
	newBoard := f.replaceBoard(t, module, controller, oldBoard, 1)

	require.NoError(t, f.svc.ReplaceHashboard(t.Context(), f.host, f.org, &pb.ReplaceAccountHashboardRequest{
		AccountId: f.root, OldBoard: hbSel(oldBoard, 1), ReplacementBoard: hbSel(newBoard, 0), FromDiscrepancy: true,
	}))

	var clientID int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT COALESCE(client_id,0) FROM hosted_account_asset WHERE organization_id=$1 AND kind=7 AND asset_id=$2`, f.org, newBoard).Scan(&clientID))
	require.Equal(t, client.ID, clientID, "the replacement board takes over the allocation")
}

// Newer inventory can resolve a discrepancy before the operator confirms it: the
// outgoing board reappears in its slot, so it is located again and leaves the
// discrepancy view while its allocation revision is unchanged. Confirming the now
// stale suggestion is rejected, but an unprompted manual swap of the present board
// still proceeds -- proving the rejection comes from the discrepancy recheck, not
// the shared leaf validation.
func TestReplaceHashboardFromDiscrepancyRejectsResolvedDiscrepancy(t *testing.T) {
	f := setup(t)
	client := f.client(t, "Client", f.user, hostedaccounts.AllCapabilities)
	module, controller := f.miningModule(t)
	var oldBoard, spare int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT hashboard_id FROM hashboard_installation WHERE module_id=$1 AND position=1`, module).Scan(&oldBoard))
	// A same-container original board stays available throughout as the replacement.
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT hashboard_id FROM hashboard_installation WHERE module_id=$1 AND position=2`, module).Scan(&spare))
	require.NoError(t, f.allocate(t, f.host, f.root, client.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(7, oldBoard, 0)))
	newBoard := f.replaceBoard(t, module, controller, oldBoard, 1)

	var condition string
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT condition FROM hosted_hashboard_allocation_discrepancy WHERE organization_id=$1 AND board_id=$2`, f.org, oldBoard).Scan(&condition))
	require.Equal(t, "replacement_suggested", condition, "fixture must produce the intended scenario")

	// The outgoing board reappears in its slot: drop the suggested board and reopen
	// the original installation, so the old board is located again and no longer a
	// discrepancy. The allocation is untouched.
	_, err := f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET removed_at=now() WHERE hashboard_id=$1`, newBoard)
	require.NoError(t, err)
	_, err = f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET removed_at=NULL WHERE hashboard_id=$1 AND module_id=$2 AND position=1`, oldBoard, module)
	require.NoError(t, err)
	var remaining int
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM hosted_hashboard_allocation_discrepancy WHERE organization_id=$1 AND board_id=$2`, f.org, oldBoard).Scan(&remaining))
	require.Zero(t, remaining, "the reappeared board is no longer a discrepancy")

	// Confirming the stale suggestion is rejected by the under-lock recheck.
	require.Error(t, f.svc.ReplaceHashboard(t.Context(), f.host, f.org, &pb.ReplaceAccountHashboardRequest{
		AccountId: f.root, OldBoard: hbSel(oldBoard, 1), ReplacementBoard: hbSel(spare, 0), FromDiscrepancy: true,
	}))

	// The same swap as an unprompted manual replacement still proceeds: it
	// intentionally replaces a present board and skips the discrepancy recheck.
	require.NoError(t, f.svc.ReplaceHashboard(t.Context(), f.host, f.org, &pb.ReplaceAccountHashboardRequest{
		AccountId: f.root, OldBoard: hbSel(oldBoard, 1), ReplacementBoard: hbSel(spare, 0),
	}))
}

func recallFromDiscrepancy(t *testing.T, f fixture, clientAccountID string, board int64, fromDiscrepancy bool) error {
	t.Helper()
	_, assignErr := f.svc.AssignAssets(t.Context(), f.host, f.org, &pb.AssignAccountAssetsRequest{
		AccountId:       f.root,
		ChildAccountId:  clientAccountID,
		Intent:          pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_RECALL,
		FromDiscrepancy: fromDiscrepancy,
		Assets:          []*pb.MiningAssetSelection{selected(7, board, 1)},
	})
	return assignErr
}

// The review dialog's revoke confirms a reviewed discrepancy. While the evidence
// still holds (the board is absent), the under-lock recheck finds it an open
// discrepancy and the recall returns the allocation to host inventory.
func TestRecallFromDiscrepancyConfirmsActiveDiscrepancy(t *testing.T) {
	f := setup(t)
	client := f.client(t, "Client", f.user, hostedaccounts.AllCapabilities)
	module, controller := f.miningModule(t)
	var oldBoard int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT hashboard_id FROM hashboard_installation WHERE module_id=$1 AND position=1`, module).Scan(&oldBoard))
	require.NoError(t, f.allocate(t, f.host, f.root, client.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(7, oldBoard, 0)))
	f.replaceBoard(t, module, controller, oldBoard, 1)

	require.NoError(t, recallFromDiscrepancy(t, f, client.AccountID, oldBoard, true))
	var allocated int
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM hosted_account_asset WHERE organization_id=$1 AND kind=7 AND asset_id=$2 AND client_id IS NOT NULL`, f.org, oldBoard).Scan(&allocated))
	require.Zero(t, allocated, "confirming an open discrepancy revokes the allocation")
}

// Newer inventory can resolve a discrepancy before the operator confirms the
// revoke: the board reappears in its slot, leaving the discrepancy view while its
// allocation revision is unchanged. The discrepancy-confirmed recall is rejected by
// the under-lock recheck, but an unprompted manual recall of the now-present board
// still proceeds -- proving the rejection comes from the discrepancy recheck, not
// the shared leaf validation.
func TestRecallFromDiscrepancyRejectsResolvedDiscrepancy(t *testing.T) {
	f := setup(t)
	client := f.client(t, "Client", f.user, hostedaccounts.AllCapabilities)
	module, controller := f.miningModule(t)
	var oldBoard int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT hashboard_id FROM hashboard_installation WHERE module_id=$1 AND position=1`, module).Scan(&oldBoard))
	require.NoError(t, f.allocate(t, f.host, f.root, client.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(7, oldBoard, 0)))
	newBoard := f.replaceBoard(t, module, controller, oldBoard, 1)

	var condition string
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT condition FROM hosted_hashboard_allocation_discrepancy WHERE organization_id=$1 AND board_id=$2`, f.org, oldBoard).Scan(&condition))
	require.Equal(t, "replacement_suggested", condition, "fixture must produce the intended scenario")

	// The outgoing board reappears in its slot: drop the replacement and reopen the
	// original installation, so the old board is located again and no longer a
	// discrepancy. The allocation is untouched.
	_, err := f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET removed_at=now() WHERE hashboard_id=$1`, newBoard)
	require.NoError(t, err)
	_, err = f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET removed_at=NULL WHERE hashboard_id=$1 AND module_id=$2 AND position=1`, oldBoard, module)
	require.NoError(t, err)
	var remaining int
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM hosted_hashboard_allocation_discrepancy WHERE organization_id=$1 AND board_id=$2`, f.org, oldBoard).Scan(&remaining))
	require.Zero(t, remaining, "the reappeared board is no longer a discrepancy")

	// The discrepancy-confirmed revoke is rejected by the under-lock recheck.
	require.Error(t, recallFromDiscrepancy(t, f, client.AccountID, oldBoard, true))

	// The same recall as an unprompted manual action still proceeds: it skips the
	// discrepancy recheck and returns the present board to host inventory.
	require.NoError(t, recallFromDiscrepancy(t, f, client.AccountID, oldBoard, false))
	var allocated int
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM hosted_account_asset WHERE organization_id=$1 AND kind=7 AND asset_id=$2 AND client_id IS NOT NULL`, f.org, oldBoard).Scan(&allocated))
	require.Zero(t, allocated, "a manual recall releases the allocation")
}
