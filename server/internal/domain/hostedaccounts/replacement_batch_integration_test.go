package hostedaccounts_test

import (
	"database/sql"
	"errors"
	"testing"

	pb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/stretchr/testify/require"
)

func hbSel(id, revision int64) *pb.HashboardAllocationSelection {
	return &pb.HashboardAllocationSelection{Id: id, ExpectedRevision: revision}
}

func (f fixture) boardOwner(t *testing.T, board int64) (clientID, subclientID int64, allocated bool) {
	t.Helper()
	err := f.db.QueryRowContext(t.Context(), `SELECT COALESCE(client_id,0), COALESCE(subclient_id,0) FROM hosted_account_asset WHERE kind=7 AND asset_id=$1`, board).Scan(&clientID, &subclientID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, false
	}
	require.NoError(t, err)
	return clientID, subclientID, clientID > 0
}

func TestReplaceHashboardBatchTransfersAtomicallyWithinContainer(t *testing.T) {
	f := setup(t)
	client := f.client(t, "Client", f.user, hostedaccounts.AllCapabilities)
	module, controller := f.miningModule(t)
	boards := f.moduleSelection(t, module).Boards
	// A second module in the same container supplies spare candidates; the server
	// restricts replacements to the allocated board's container (controller), not
	// to one module.
	var sameContainerModule int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `INSERT INTO container_module(tank_id,position,first_seen_at,last_seen_at,state,state_observed_at) SELECT tank_id,2,now(),now(),'active',now() FROM container_module WHERE id=$1 RETURNING id`, module).Scan(&sameContainerModule))
	f.observeModuleAtCurrentSite(t, sameContainerModule, controller)
	spareA := f.miningBoard(t, sameContainerModule, controller, 1)
	spareB := f.miningBoard(t, sameContainerModule, controller, 2)
	assign := pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN
	require.NoError(t, f.allocate(t, f.host, f.root, client.AccountID, assign, selected(7, boards[0].Id, 0), selected(7, boards[1].Id, 0)))

	// A batch with a duplicated source is rejected before any transfer.
	require.Error(t, f.svc.ReplaceHashboard(t.Context(), f.host, f.org, &pb.ReplaceAccountHashboardRequest{AccountId: f.root, Pairs: []*pb.HashboardReplacementPair{
		{OldBoard: hbSel(boards[0].Id, 1), ReplacementBoard: hbSel(spareA, 0)},
		{OldBoard: hbSel(boards[0].Id, 1), ReplacementBoard: hbSel(spareB, 0)},
	}}))

	// Mixing the single form with a batch is rejected.
	require.Error(t, f.svc.ReplaceHashboard(t.Context(), f.host, f.org, &pb.ReplaceAccountHashboardRequest{AccountId: f.root,
		OldBoard: hbSel(boards[0].Id, 1), ReplacementBoard: hbSel(spareA, 0),
		Pairs: []*pb.HashboardReplacementPair{{OldBoard: hbSel(boards[1].Id, 1), ReplacementBoard: hbSel(spareB, 0)}},
	}))

	// A batch where one pair fails (stale revision) transfers nothing.
	require.Error(t, f.svc.ReplaceHashboard(t.Context(), f.host, f.org, &pb.ReplaceAccountHashboardRequest{AccountId: f.root, Pairs: []*pb.HashboardReplacementPair{
		{OldBoard: hbSel(boards[0].Id, 1), ReplacementBoard: hbSel(spareA, 0)},
		{OldBoard: hbSel(boards[1].Id, 99), ReplacementBoard: hbSel(spareB, 0)},
	}}))
	_, _, allocatedA := f.boardOwner(t, spareA)
	require.False(t, allocatedA, "a failed batch must not partially transfer")

	// The valid batch transfers both pairs atomically.
	require.NoError(t, f.svc.ReplaceHashboard(t.Context(), f.host, f.org, &pb.ReplaceAccountHashboardRequest{AccountId: f.root, Pairs: []*pb.HashboardReplacementPair{
		{OldBoard: hbSel(boards[0].Id, 1), ReplacementBoard: hbSel(spareA, 0)},
		{OldBoard: hbSel(boards[1].Id, 1), ReplacementBoard: hbSel(spareB, 0)},
	}}))
	for _, spare := range []int64{spareA, spareB} {
		owner, _, allocated := f.boardOwner(t, spare)
		require.True(t, allocated)
		require.Equal(t, client.ID, owner)
	}
	for _, old := range []int64{boards[0].Id, boards[1].Id} {
		_, _, allocated := f.boardOwner(t, old)
		require.False(t, allocated, "the replaced board is released")
	}
}

func TestReplaceHashboardRejectsCrossContainerReplacement(t *testing.T) {
	f := setup(t)
	client := f.client(t, "Client", f.user, hostedaccounts.AllCapabilities)
	module, _ := f.miningModule(t)
	otherModule, _ := f.miningModule(t)
	old := f.moduleSelection(t, module).Boards[0].Id
	foreign := f.moduleSelection(t, otherModule).Boards[0].Id
	require.NoError(t, f.allocate(t, f.host, f.root, client.AccountID, pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(7, old, 0)))
	err := f.svc.ReplaceHashboard(t.Context(), f.host, f.org, &pb.ReplaceAccountHashboardRequest{AccountId: f.root,
		OldBoard: hbSel(old, 1), ReplacementBoard: hbSel(foreign, 0)})
	require.ErrorContains(t, err, "same container")
}
