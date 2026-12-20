package hostedaccounts_test

import (
	"database/sql"
	"encoding/json"
	"testing"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// replaceBoard physically swaps the allocated board out of its slot and installs
// a fresh, unallocated board in its last confirmed position, so the view can
// suggest the new board as a replacement. It returns the replacement board.
func (f fixture) replaceBoard(t *testing.T, module, controller, oldBoard int64, position int) int64 {
	t.Helper()
	// Bind the board evidence to the controller and make its current inventory
	// fresh and complete, the only state that can confirm a board is gone.
	_, err := f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET device_id=$2 WHERE module_id=$1`, module, controller)
	require.NoError(t, err)
	_, err = f.db.ExecContext(t.Context(), `UPDATE container_module SET identity_confirmed=true, retired_at=NULL WHERE id=$1`, module)
	require.NoError(t, err)
	_, err = f.db.ExecContext(t.Context(), `UPDATE container_tank SET present=true WHERE device_id=$1`, controller)
	require.NoError(t, err)
	_, err = f.db.ExecContext(t.Context(), `UPDATE container_inventory SET hashboard_inventory_complete=true, observed_at=now() WHERE device_id=$1`, controller)
	require.NoError(t, err)

	// The allocated board is no longer observed or installed anywhere.
	_, err = f.db.ExecContext(t.Context(), `UPDATE hashboard_observation SET released_at=now() WHERE hashboard_id=$1`, oldBoard)
	require.NoError(t, err)
	_, err = f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET removed_at=now() WHERE hashboard_id=$1`, oldBoard)
	require.NoError(t, err)

	var newBoard int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `INSERT INTO hashboard(org_id,first_seen_at,last_seen_at) VALUES($1,now(),now()) RETURNING id`, f.org).Scan(&newBoard))
	_, err = f.db.ExecContext(t.Context(), `INSERT INTO hashboard_observation(hashboard_id,device_id,last_seen_at) VALUES($1,$2,now())`, newBoard, controller)
	require.NoError(t, err)
	_, err = f.db.ExecContext(t.Context(), `INSERT INTO hashboard_installation(hashboard_id,module_id,position,device_id,installed_at,last_seen_at) VALUES($1,$2,$3,$4,now(),now())`, newBoard, module, position, controller)
	require.NoError(t, err)
	_, err = f.db.ExecContext(t.Context(), `UPDATE hashboard_slot SET hashboard_id=$2, occupancy='occupied', unavailable_reason='', observed_at=now() WHERE module_id=$1 AND position=$3`, module, newBoard, position)
	require.NoError(t, err)
	return newBoard
}

func TestListAssetDiscrepanciesHostReviewAndCountParity(t *testing.T) {
	f := setup(t)
	client := f.client(t, "Client", f.user, hostedaccounts.AllCapabilities)
	module, controller := f.miningModule(t)
	var oldBoard int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT hashboard_id FROM hashboard_installation WHERE module_id=$1 AND position=1`, module).Scan(&oldBoard))
	require.NoError(t, f.allocate(t, f.host, f.root, client.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(7, oldBoard, 0)))
	newBoard := f.replaceBoard(t, module, controller, oldBoard, 1)

	// The view and the two consumers must agree on the classification.
	var condition string
	var candidate int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT condition, candidate_board_id FROM hosted_hashboard_allocation_discrepancy WHERE organization_id=$1 AND board_id=$2`, f.org, oldBoard).Scan(&condition, &candidate))
	require.Equal(t, "replacement_suggested", condition, "fixture must produce the intended scenario")
	require.Equal(t, newBoard, candidate)

	resp, err := f.svc.ListAssetDiscrepancies(t.Context(), f.host, f.org, &pb.ListAccountAssetDiscrepanciesRequest{AccountId: f.root})
	require.NoError(t, err)
	require.True(t, resp.InventoryAvailable)
	require.True(t, resp.CanManage)
	require.Len(t, resp.Discrepancies, 1)
	d := resp.Discrepancies[0]
	require.Equal(t, pb.AssetDiscrepancyCondition_ASSET_DISCREPANCY_CONDITION_REPLACEMENT_SUGGESTED, d.Condition)
	require.NotNil(t, d.OldBoard)
	require.Equal(t, oldBoard, d.OldBoard.Id)
	require.NotNil(t, d.SuggestedBoard)
	require.Equal(t, newBoard, d.SuggestedBoard.Id)
	require.Equal(t, client.AccountID, d.OwnerAccountId)
	require.Equal(t, "Client", d.OwnerAccountName)
	require.NotNil(t, d.EvidenceTime)

	// The per-client badge count is classified identically to the detail row.
	children, err := f.svc.ListChildren(t.Context(), f.host, f.org, f.root)
	require.NoError(t, err)
	var summary *hostedaccounts.ClientManagementSummary
	for _, row := range children {
		if row.AccountID == client.AccountID {
			summary = row.ManagementSummary
		}
	}
	require.NotNil(t, summary)
	require.EqualValues(t, 1, summary.AssetDiscrepancyCount)
	require.True(t, summary.InventoryAvailable)

	// Narrowing to the client returns the same affected board.
	scoped, err := f.svc.ListAssetDiscrepancies(t.Context(), f.host, f.org, &pb.ListAccountAssetDiscrepanciesRequest{AccountId: f.root, ClientAccountId: &client.AccountID})
	require.NoError(t, err)
	require.Len(t, scoped.Discrepancies, 1)
	require.Equal(t, oldBoard, scoped.Discrepancies[0].OldBoard.Id)
}

// The view gives "needs review" for each candidate that it cannot suggest, not
// only for a candidate that is already allocated. The reason must not state a
// cause that the row does not have.
func TestNeedsReviewReasonDoesNotNameOneCause(t *testing.T) {
	f := setup(t)
	client := f.client(t, "Client", f.user, hostedaccounts.AllCapabilities)
	module, controller := f.miningModule(t)
	var oldBoard int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT hashboard_id FROM hashboard_installation WHERE module_id=$1 AND position=1`, module).Scan(&oldBoard))
	require.NoError(t, f.allocate(t, f.host, f.root, client.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(7, oldBoard, 0)))
	newBoard := f.replaceBoard(t, module, controller, oldBoard, 1)

	// The candidate stays in the slot, but it has no current observation. It is
	// not allocated to an account.
	_, err := f.db.ExecContext(t.Context(), `UPDATE hashboard_observation SET released_at=now() WHERE hashboard_id=$1`, newBoard)
	require.NoError(t, err)
	var condition string
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT condition FROM hosted_hashboard_allocation_discrepancy WHERE organization_id=$1 AND board_id=$2`, f.org, oldBoard).Scan(&condition))
	require.Equal(t, "needs_review", condition, "fixture must produce the intended scenario")
	var allocations int
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM hosted_account_asset WHERE organization_id=$1 AND kind=7 AND asset_id=$2 AND client_id IS NOT NULL`, f.org, newBoard).Scan(&allocations))
	require.Zero(t, allocations, "fixture must not allocate the candidate")

	resp, err := f.svc.ListAssetDiscrepancies(t.Context(), f.host, f.org, &pb.ListAccountAssetDiscrepanciesRequest{AccountId: f.root})
	require.NoError(t, err)
	require.Len(t, resp.Discrepancies, 1)
	d := resp.Discrepancies[0]
	require.Equal(t, pb.AssetDiscrepancyCondition_ASSET_DISCREPANCY_CONDITION_NEEDS_REVIEW, d.Condition)
	require.Nil(t, d.SuggestedBoard)
	require.NotEmpty(t, d.Reason)
	require.NotContains(t, d.Reason, "allocated", "the candidate of this row is not allocated")
}

// An inventory-unavailable board is a caution, not an actionable discrepancy: it
// clears the inventory_available flag but is excluded from the per-client count,
// which drives the Complete setup card and the red/amber severity split.
func TestClientSummaryCountExcludesInventoryUnavailable(t *testing.T) {
	f := setup(t)
	client := f.client(t, "Client", f.user, hostedaccounts.AllCapabilities)
	module, controller := f.miningModule(t)
	var board int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT hashboard_id FROM hashboard_installation WHERE module_id=$1 AND position=1`, module).Scan(&board))
	require.NoError(t, f.allocate(t, f.host, f.root, client.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(7, board, 0)))

	// The board is neither observed nor located, and its controller inventory is
	// not fresh and complete, so its absence cannot be confirmed.
	_, err := f.db.ExecContext(t.Context(), `UPDATE hashboard_observation SET released_at=now() WHERE hashboard_id=$1`, board)
	require.NoError(t, err)
	_, err = f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET removed_at=now() WHERE hashboard_id=$1`, board)
	require.NoError(t, err)
	_, err = f.db.ExecContext(t.Context(), `UPDATE container_inventory SET hashboard_inventory_complete=false WHERE device_id=$1`, controller)
	require.NoError(t, err)

	var condition string
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT condition FROM hosted_hashboard_allocation_discrepancy WHERE organization_id=$1 AND board_id=$2`, f.org, board).Scan(&condition))
	require.Equal(t, "inventory_unavailable", condition, "fixture must produce the intended scenario")

	children, err := f.svc.ListChildren(t.Context(), f.host, f.org, f.root)
	require.NoError(t, err)
	var summary *hostedaccounts.ClientManagementSummary
	for _, row := range children {
		if row.AccountID == client.AccountID {
			summary = row.ManagementSummary
		}
	}
	require.NotNil(t, summary)
	require.EqualValues(t, 0, summary.AssetDiscrepancyCount, "inventory-unavailable is not counted as actionable")
	require.False(t, summary.InventoryAvailable, "inventory-unavailable still clears the availability flag")
}

// A module that moved to a different controller after the board vanished has no
// same-container replacement to suggest. The view must not offer a candidate from
// the module's new container (which applyReplacement would reject anyway, and
// which falls outside the last-container authority clamp).
func TestDiscrepancyExcludesCandidateWhenModuleMovedControllers(t *testing.T) {
	f := setup(t)
	client := f.client(t, "Client", f.user, hostedaccounts.AllCapabilities)
	module, controller := f.miningModule(t)
	var oldBoard int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT hashboard_id FROM hashboard_installation WHERE module_id=$1 AND position=1`, module).Scan(&oldBoard))
	require.NoError(t, f.allocate(t, f.host, f.root, client.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(7, oldBoard, 0)))
	f.replaceBoard(t, module, controller, oldBoard, 1)

	// Sanity: as set up, the board is a replacement_suggested discrepancy.
	var condition string
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT condition FROM hosted_hashboard_allocation_discrepancy WHERE organization_id=$1 AND board_id=$2`, f.org, oldBoard).Scan(&condition))
	require.Equal(t, "replacement_suggested", condition, "fixture must produce the intended scenario")

	// The module's container moves to a different controller. Absence is still
	// confirmed on the board's last controller, but no same-container candidate
	// exists any longer.
	newController := f.miningDevice(t, commonpb.DeviceClass_DEVICE_CLASS_CONTAINER)
	_, err := f.db.ExecContext(t.Context(), `INSERT INTO container_inventory(device_id,org_id,observed_at) VALUES($1,$2,now())`, newController, f.org)
	require.NoError(t, err)
	_, err = f.db.ExecContext(t.Context(), `UPDATE container_tank SET device_id=$2 WHERE device_id=$1`, controller, newController)
	require.NoError(t, err)

	var candidate int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT condition, candidate_board_id FROM hosted_hashboard_allocation_discrepancy WHERE organization_id=$1 AND board_id=$2`, f.org, oldBoard).Scan(&condition, &candidate))
	require.Equal(t, "missing", condition, "a module that moved controllers yields no same-container suggestion")
	require.Zero(t, candidate)
}

// The per-client discrepancy count and inventory_available that drive the client
// list must honor the host operator's physical-read site authority, exactly as the
// detail list does. Without the clamp a site-restricted operator sees "N need
// review" for a board whose container it cannot read, then opens an empty list.
func TestClientSummaryCountClampsToPhysicalReadSites(t *testing.T) {
	f := setup(t)
	client := f.client(t, "Client", f.user, hostedaccounts.AllCapabilities)
	module, controller := f.miningModule(t)
	var oldBoard int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT hashboard_id FROM hashboard_installation WHERE module_id=$1 AND position=1`, module).Scan(&oldBoard))
	require.NoError(t, f.allocate(t, f.host, f.root, client.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(7, oldBoard, 0)))
	f.replaceBoard(t, module, controller, oldBoard, 1)

	var readable, other int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `INSERT INTO site(org_id,name,slug) VALUES($1,'Readable','readable') RETURNING id`, f.org).Scan(&readable))
	require.NoError(t, f.db.QueryRowContext(t.Context(), `INSERT INTO site(org_id,name,slug) VALUES($1,'Other','other') RETURNING id`, f.org).Scan(&other))
	_, err := f.db.ExecContext(t.Context(), `UPDATE device SET site_id=$1 WHERE id=$2`, readable, controller)
	require.NoError(t, err)

	var rootID int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT id FROM hosted_account WHERE organization_id=$1 AND depth=0`, f.org).Scan(&rootID))

	scopedAuthority := func(site int64) json.RawMessage {
		raw, err := json.Marshal([]map[string]any{{"org_wide": false, "sites": []int64{site}}})
		require.NoError(t, err)
		return raw
	}
	summaryFor := func(authority json.RawMessage) sqlc.ListHostedAccountSummariesRow {
		rows, err := sqlc.New(f.db).ListHostedAccountSummaries(t.Context(), sqlc.ListHostedAccountSummariesParams{
			UserID: f.host, OrganizationID: f.org, ParentID: sql.NullInt64{Int64: rootID, Valid: true}, HostAuthority: authority,
		})
		require.NoError(t, err)
		for _, row := range rows {
			if row.AccountID == client.AccountID {
				return row
			}
		}
		t.Fatal("client summary not found")
		return sqlc.ListHostedAccountSummariesRow{}
	}

	readableRow := summaryFor(scopedAuthority(readable))
	require.EqualValues(t, 1, readableRow.AssetDiscrepancyCount, "authority for the container's site counts the discrepancy")
	require.True(t, readableRow.InventoryAvailable)

	clampedRow := summaryFor(scopedAuthority(other))
	require.EqualValues(t, 0, clampedRow.AssetDiscrepancyCount, "a board whose container the operator cannot read is excluded from the count")
	require.True(t, clampedRow.InventoryAvailable, "the excluded row must not leave inventory marked unavailable")
}

// The last container can move sites after the board vanishes. Authorization must
// follow the container's current site, not the historical installation site, so a
// host restricted to the old site cannot read the container's current metadata.
func TestDiscrepancyClampUsesCurrentContainerSite(t *testing.T) {
	f := setup(t)
	client := f.client(t, "Client", f.user, hostedaccounts.AllCapabilities)
	module, controller := f.miningModule(t)
	var oldBoard int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT hashboard_id FROM hashboard_installation WHERE module_id=$1 AND position=1`, module).Scan(&oldBoard))
	require.NoError(t, f.allocate(t, f.host, f.root, client.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(7, oldBoard, 0)))
	f.replaceBoard(t, module, controller, oldBoard, 1)

	var historical, current int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `INSERT INTO site(org_id,name,slug) VALUES($1,'Historical','historical') RETURNING id`, f.org).Scan(&historical))
	require.NoError(t, f.db.QueryRowContext(t.Context(), `INSERT INTO site(org_id,name,slug) VALUES($1,'Current','current') RETURNING id`, f.org).Scan(&current))
	// The board's last installation recorded the historical site; the container now
	// reports the current site after moving.
	_, err := f.db.ExecContext(t.Context(), `UPDATE hashboard_installation SET site_id=$1 WHERE hashboard_id=$2`, historical, oldBoard)
	require.NoError(t, err)
	_, err = f.db.ExecContext(t.Context(), `UPDATE device SET site_id=$1 WHERE id=$2`, current, controller)
	require.NoError(t, err)

	scopedAuthority := func(site int64) json.RawMessage {
		raw, err := json.Marshal([]map[string]any{{"org_wide": false, "sites": []int64{site}}})
		require.NoError(t, err)
		return raw
	}
	has := func(authority json.RawMessage) bool {
		rows, err := sqlc.New(f.db).ListHostedAccountAllocationDiscrepancies(t.Context(), sqlc.ListHostedAccountAllocationDiscrepanciesParams{OrganizationID: f.org, HostAuthority: authority})
		require.NoError(t, err)
		for _, row := range rows {
			if row.BoardID == oldBoard {
				return true
			}
		}
		return false
	}

	require.True(t, has(scopedAuthority(current)), "authority for the container's current site sees the discrepancy")
	require.False(t, has(scopedAuthority(historical)), "authority for only the historical site cannot read the container's current metadata")
}

func TestListAssetDiscrepanciesAuthorizationBoundaries(t *testing.T) {
	f := setup(t)
	client := f.client(t, "Client", f.user, hostedaccounts.AllCapabilities)

	// Review is host-only: a client administrator without host delegation cannot
	// read the host's allocation discrepancies.
	_, err := f.svc.ListAssetDiscrepancies(t.Context(), f.user, f.org, &pb.ListAccountAssetDiscrepanciesRequest{AccountId: f.root})
	require.Error(t, err, "a non-host actor cannot review host discrepancies")

	// The request account must be the host root, never a client workspace.
	_, err = f.svc.ListAssetDiscrepancies(t.Context(), f.host, f.org, &pb.ListAccountAssetDiscrepanciesRequest{AccountId: client.AccountID})
	require.Error(t, err, "discrepancy review is scoped to the host root account")

	// An unknown client filter is rejected rather than silently returning all.
	unknown := uuid.NewString()
	_, err = f.svc.ListAssetDiscrepancies(t.Context(), f.host, f.org, &pb.ListAccountAssetDiscrepanciesRequest{AccountId: f.root, ClientAccountId: &unknown})
	require.Error(t, err, "an unrecognized client filter is an invalid argument")

	// A clean host root returns an empty, verified-complete result.
	resp, err := f.svc.ListAssetDiscrepancies(t.Context(), f.host, f.org, &pb.ListAccountAssetDiscrepanciesRequest{AccountId: f.root})
	require.NoError(t, err)
	require.Empty(t, resp.Discrepancies)
	require.True(t, resp.InventoryAvailable)
	require.True(t, resp.CanManage)
}
