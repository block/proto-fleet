package hostedaccounts

import (
	"context"
	"encoding/json"
	"fmt"

	pb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/authz"
)

type poolNameKey struct {
	kind pb.MiningAssetKind
	id   int64
}

type poolNameTarget struct {
	Kind     pb.MiningAssetKind `json:"kind"`
	AssetID  int64              `json:"asset_id"`
	DeviceID int64              `json:"device_id"`
	SiteID   int64              `json:"site_id"`
	Revision int64              `json:"revision"`
}

// ListAssets has already checked host administration and physical site access.
// Keep this exception local to the host inventory. It grants no library access.
func (e miningEstate) withAllocatedPoolNames(ctx context.Context, q sqlc.Querier, page *pb.ListAccountAssetsResponse) (*pb.ListAccountAssetsResponse, error) {
	if e.account.Depth != 0 || !e.hostPermissions.Has(authz.PermPoolRead, authz.ResourceContext{}) {
		return page, nil
	}
	var targets []poolNameTarget
	var eligible []*pb.AccountAsset
	for _, asset := range page.Assets {
		if !asset.Available || asset.OutsidePolicy || asset.OwnerAccountId == e.account.AccountID {
			continue
		}
		switch asset.Kind {
		case pb.MiningAssetKind_MINING_ASSET_KIND_MINER:
			targets = append(targets, poolNameTarget{asset.Kind, asset.Id, asset.Id, asset.SiteId, asset.Revision})
		case pb.MiningAssetKind_MINING_ASSET_KIND_HASHBOARD:
			targets = append(targets, poolNameTarget{asset.Kind, asset.Id, asset.ContainerId, asset.SiteId, asset.Revision})
		case pb.MiningAssetKind_MINING_ASSET_KIND_MODULE:
			// A mixed module has no single owner. Resolve its boards independently.
			for _, board := range asset.Boards {
				targets = append(targets, poolNameTarget{pb.MiningAssetKind_MINING_ASSET_KIND_HASHBOARD, board.Id, asset.ContainerId, asset.SiteId, board.ExpectedRevision})
			}
		case pb.MiningAssetKind_MINING_ASSET_KIND_UNSPECIFIED:
			continue
		}
		eligible = append(eligible, asset)
	}
	if len(targets) == 0 {
		return page, nil
	}
	selection, err := json.Marshal(targets)
	if err != nil {
		return nil, fmt.Errorf("encode pool name targets: %w", err)
	}
	rows, err := q.ListAllocatedPoolNames(ctx, sqlc.ListAllocatedPoolNamesParams{OrganizationID: e.account.OrganizationID, SelectedAssets: selection})
	if err != nil {
		return nil, err
	}
	names := make(map[poolNameKey]sqlc.ListAllocatedPoolNamesRow, len(rows))
	for _, row := range rows {
		names[poolNameKey{pb.MiningAssetKind(row.Kind), row.AssetID}] = row
	}
	for _, asset := range eligible {
		if asset.Kind == pb.MiningAssetKind_MINING_ASSET_KIND_MODULE {
			asset.AssignedPoolName, asset.MixedPoolConfigurations = modulePoolName(asset.Boards, names)
		} else if pool, ok := names[poolNameKey{asset.Kind, asset.Id}]; ok {
			asset.AssignedPoolName = &pool.Name
		}
	}
	return page, nil
}

// Check every board, even after finding a difference. A missing row makes
// the summary unavailable. An empty configuration ID counts as unassigned.
func modulePoolName(boards []*pb.HashboardAllocationSelection, names map[poolNameKey]sqlc.ListAllocatedPoolNamesRow) (*string, bool) {
	var name *string
	var firstID string
	mixed := false
	for i, board := range boards {
		pool, ok := names[poolNameKey{pb.MiningAssetKind_MINING_ASSET_KIND_HASHBOARD, board.Id}]
		if !ok {
			return nil, false
		}
		if i == 0 {
			firstID, name = pool.ConfigurationID, &pool.Name
		} else if pool.ConfigurationID != firstID {
			mixed = true
		}
	}
	if mixed {
		return new(string), true
	}
	return name, false
}
