package hostedaccounts_test

import (
	"testing"

	pb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/stretchr/testify/require"
)

func hbSel(id, revision int64) *pb.HashboardAllocationSelection {
	return &pb.HashboardAllocationSelection{Id: id, ExpectedRevision: revision}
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
