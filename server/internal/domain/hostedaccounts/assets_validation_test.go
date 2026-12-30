package hostedaccounts_test

import (
	"testing"

	"buf.build/go/protovalidate"
	pb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// from_discrepancy drives the server's hashboard discrepancy recheck, so request
// validation must reject it in any context the server would silently ignore: a
// non-recall intent, or a recall with no hashboard to recheck.
func TestAssignRequestFromDiscrepancyScope(t *testing.T) {
	base := func() *pb.AssignAccountAssetsRequest {
		return &pb.AssignAccountAssetsRequest{
			AccountId:      uuid.NewString(),
			ChildAccountId: uuid.NewString(),
			Intent:         pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_RECALL,
			Assets:         []*pb.MiningAssetSelection{{Kind: pb.MiningAssetKind_MINING_ASSET_KIND_HASHBOARD, Id: 1}},
		}
	}

	// A hashboard recall is the context that consumes the flag.
	req := base()
	req.FromDiscrepancy = true
	require.NoError(t, protovalidate.Validate(req), "a hashboard recall may confirm a discrepancy")

	// A module with reviewed boards also carries hashboards for the recheck.
	req = base()
	req.Assets = []*pb.MiningAssetSelection{{
		Kind: pb.MiningAssetKind_MINING_ASSET_KIND_MODULE, Id: 1,
		Boards: []*pb.HashboardAllocationSelection{{Id: 2}},
	}}
	req.FromDiscrepancy = true
	require.NoError(t, protovalidate.Validate(req), "a module recall carries its boards")

	// The flag is meaningless on ASSIGN: the server skips the recheck there.
	req = base()
	req.Intent = pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN
	req.FromDiscrepancy = true
	require.Error(t, protovalidate.Validate(req), "from_discrepancy is not valid on an assign")

	// A miner-only recall has no hashboard to recheck.
	req = base()
	req.Assets = []*pb.MiningAssetSelection{{Kind: pb.MiningAssetKind_MINING_ASSET_KIND_MINER, Id: 1}}
	req.FromDiscrepancy = true
	require.Error(t, protovalidate.Validate(req), "from_discrepancy is not valid on a miner-only recall")

	// With the flag unset, a miner-only recall is valid.
	req = base()
	req.Assets = []*pb.MiningAssetSelection{{Kind: pb.MiningAssetKind_MINING_ASSET_KIND_MINER, Id: 1}}
	require.NoError(t, protovalidate.Validate(req), "an ordinary miner recall is unaffected")
}

func TestAssignRequestKeepDevicePoolsScope(t *testing.T) {
	req := &pb.AssignAccountAssetsRequest{
		AccountId: uuid.NewString(), ChildAccountId: uuid.NewString(),
		Intent: pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN_KEEP_POOLS_IF_NO_DEFAULT,
		Assets: []*pb.MiningAssetSelection{{Kind: pb.MiningAssetKind_MINING_ASSET_KIND_HASHBOARD, Id: 1}},
	}
	require.NoError(t, protovalidate.Validate(req))
	req.FromDiscrepancy = true
	require.Error(t, protovalidate.Validate(req), "a preservation request cannot confirm a recall")
	req.FromDiscrepancy = false
	for _, intent := range []pb.AssetAssignmentIntent{
		pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN_KEEP_AND_COPY_POOLS_IF_NO_DEFAULT,
		pb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_SYNC_ALLOCATED_POOLS,
	} {
		req.Intent = intent
		require.NoError(t, protovalidate.Validate(req))
		req.FromDiscrepancy = true
		require.Error(t, protovalidate.Validate(req))
		req.FromDiscrepancy = false
	}
	req.Intent = pb.AssetAssignmentIntent(999)
	require.Error(t, protovalidate.Validate(req), "unsupported allocation intents must fail closed")
}
