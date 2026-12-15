package hostedaccounts

import (
	"context"
	"encoding/json"

	pb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
)

// AuthorizeBoardASICRead checks current account authority in the caller's short
// admission transaction. An admitted stream may run for five minutes; each new
// connection repeats this check. It must never fall back to host authority.
func AuthorizeBoardASICRead(ctx context.Context, q sqlc.Querier, actorID, orgID, hashboardID int64, siteID *int64) error {
	accountID, selected := RequestAccountID(ctx)
	if !selected {
		return fleeterror.NewForbiddenError("account selection required")
	}
	estate, err := loadMiningEstate(ctx, q, actorID, orgID, accountID, false, miningRead)
	if err != nil {
		return err
	}
	selection, err := json.Marshal([]*pb.MiningAssetReference{{Kind: pb.MiningAssetKind_MINING_ASSET_KIND_HASHBOARD, Id: hashboardID}})
	if err != nil {
		return fleeterror.NewInternalErrorf("encode board lookup: %w", err)
	}
	rows, err := q.ListHostedAccountMiningAssets(ctx, sqlc.ListHostedAccountMiningAssetsParams{
		OrganizationID: orgID, AccountInternalID: estate.account.ID, IsRoot: estate.account.Depth == 0, SelectedAssets: selection,
	})
	if err != nil {
		return err
	}
	if len(rows) != 1 || !estate.physicalRead(rows[0]) {
		return fleeterror.NewNotFoundError("board unavailable in selected account")
	}
	resolvedSite := int64(0)
	if siteID != nil {
		resolvedSite = *siteID
	}
	asset := estate.asset(rows[0])
	if !asset.Available || asset.OutsidePolicy || rows[0].SiteID != resolvedSite {
		return fleeterror.NewNotFoundError("board unavailable in selected account")
	}
	return nil
}
