package hostedaccounts

import (
	"context"

	pb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/authz"
)

// ListAssets has already checked host administration and physical site access.
// Keep this exception local to the host inventory. It grants no library access.
func (e miningEstate) withAllocatedPoolNames(ctx context.Context, q sqlc.Querier, page *pb.ListAccountAssetsResponse) (*pb.ListAccountAssetsResponse, error) {
	if e.account.Depth != 0 || !e.hostPermissions.Has(authz.PermPoolRead, authz.ResourceContext{}) {
		return page, nil
	}
	params := sqlc.ListAllocatedPoolNamesParams{OrganizationID: e.account.OrganizationID}
	for _, asset := range page.Assets {
		if !asset.Available || asset.OutsidePolicy || asset.OwnerAccountId == "" || asset.OwnerAccountId == e.account.AccountID {
			continue
		}
		switch asset.Kind {
		case pb.MiningAssetKind_MINING_ASSET_KIND_UNSPECIFIED:
			continue
		case pb.MiningAssetKind_MINING_ASSET_KIND_MINER:
			params.MinerIds = append(params.MinerIds, asset.Id)
		case pb.MiningAssetKind_MINING_ASSET_KIND_HASHBOARD:
			params.HashboardIds = append(params.HashboardIds, asset.Id)
		case pb.MiningAssetKind_MINING_ASSET_KIND_MODULE:
			for _, board := range asset.Boards {
				params.HashboardIds = append(params.HashboardIds, board.Id)
			}
		}
		asset.AssignedPoolName = new(string)
	}
	if len(params.MinerIds)+len(params.HashboardIds) == 0 {
		return page, nil
	}
	rows, err := q.ListAllocatedPoolNames(ctx, params)
	if err != nil {
		return nil, err
	}
	type assetKey struct {
		kind pb.MiningAssetKind
		id   int64
	}
	names := make(map[assetKey]sqlc.ListAllocatedPoolNamesRow, len(rows))
	for _, row := range rows {
		names[assetKey{pb.MiningAssetKind(row.Kind), row.AssetID}] = row
	}
	for _, asset := range page.Assets {
		if asset.AssignedPoolName == nil {
			continue
		}
		if asset.Kind != pb.MiningAssetKind_MINING_ASSET_KIND_MODULE {
			*asset.AssignedPoolName = names[assetKey{asset.Kind, asset.Id}].Name
			continue
		}
		// Include unassigned boards. Different owners can use the same name.
		var firstID string
		for i, board := range asset.Boards {
			pool := names[assetKey{pb.MiningAssetKind_MINING_ASSET_KIND_HASHBOARD, board.Id}]
			if i == 0 {
				firstID = pool.ConfigurationID
				*asset.AssignedPoolName = pool.Name
			} else if pool.ConfigurationID != firstID {
				asset.MixedPoolConfigurations = true
				*asset.AssignedPoolName = ""
				break
			}
		}
	}
	return page, nil
}
