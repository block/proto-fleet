package hostedaccounts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	pb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
)

type replacementPair struct {
	old         *pb.HashboardAllocationSelection
	replacement *pb.HashboardAllocationSelection
}

// replacementPairs normalizes the single-pair and batch forms into one list and
// rejects a board that appears more than once as a source or destination. Callers
// supply either the single old_board/replacement_board or pairs, never both.
func replacementPairs(request *pb.ReplaceAccountHashboardRequest) ([]replacementPair, error) {
	if request == nil {
		return nil, fleeterror.NewInvalidArgumentError("select an allocated board and a different replacement board")
	}
	single := request.OldBoard != nil || request.ReplacementBoard != nil
	if single && len(request.Pairs) > 0 {
		return nil, fleeterror.NewInvalidArgumentError("provide a single replacement or a batch, not both")
	}
	var pairs []replacementPair
	if single {
		pairs = append(pairs, replacementPair{request.OldBoard, request.ReplacementBoard})
	}
	for _, p := range request.Pairs {
		pairs = append(pairs, replacementPair{p.OldBoard, p.ReplacementBoard})
	}
	if len(pairs) == 0 {
		return nil, fleeterror.NewInvalidArgumentError("select an allocated board and a different replacement board")
	}
	seen := map[int64]bool{}
	for _, p := range pairs {
		if p.old == nil || p.replacement == nil || p.old.Id <= 0 || p.replacement.Id <= 0 ||
			p.old.Id == p.replacement.Id || p.old.ExpectedRevision < 0 || p.replacement.ExpectedRevision < 0 {
			return nil, fleeterror.NewInvalidArgumentError("select an allocated board and a different replacement board")
		}
		if seen[p.old.Id] || seen[p.replacement.Id] {
			return nil, fleeterror.NewInvalidArgumentError("a board may take part in at most one replacement per request")
		}
		seen[p.old.Id] = true
		seen[p.replacement.Id] = true
	}
	return pairs, nil
}

// ReplaceHashboard is the operator-confirmed replacement for inventory discrepancy
// detection and the manual fallback. Individual and batch requests share one atomic
// transfer: every leaf revision and destination policy is checked in one
// transaction, and a batch commits all pairs or none.
func (s *Service) ReplaceHashboard(ctx context.Context, actorID, orgID int64, request *pb.ReplaceAccountHashboardRequest) error {
	pairs, err := replacementPairs(request)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, miningTransactionTimeout)
	defer cancel()
	return db.WithTransactionTimeoutNoResult(ctx, s.conn, miningTransactionTimeout, func(q sqlc.Querier) error {
		e, err := loadMiningEstate(ctx, q, actorID, orgID, request.AccountId, false, miningWrite)
		if err != nil {
			return err
		}
		if e.account.Depth != 0 || e.capabilities&Delegate == 0 {
			return denied()
		}
		actor, err := q.LockActiveHostedAccountUser(ctx, sqlc.LockActiveHostedAccountUserParams{ID: actorID, OrganizationID: orgID})
		if err != nil {
			return err
		}
		// Identify and lock every affected container up front, in a stable order,
		// so a batch cannot deadlock against another concurrent allocation change.
		type pending struct {
			pair                         replacementPair
			oldDevice, replacementDevice int64
		}
		queued := make([]pending, 0, len(pairs))
		var devices []int64
		for _, p := range pairs {
			old, replacement, err := loadReplacementBoards(ctx, q, e, orgID, p)
			if err != nil {
				return err
			}
			queued = append(queued, pending{p, old.DeviceID, replacement.DeviceID})
			devices = append(devices, old.DeviceID, replacement.DeviceID)
		}
		slices.Sort(devices)
		if err := lockMiningDevices(ctx, q, slices.Compact(devices)); err != nil {
			return err
		}
		// Confirming reviewed discrepancies must act on evidence that still holds.
		// With the containers locked, re-check that every outgoing board is still an
		// open discrepancy; newer inventory may have resolved it (the board reappeared
		// in its slot) without changing the allocation revision the leaf checks cover.
		// Unprompted manual swaps skip this: they intentionally replace a present board.
		if request.FromDiscrepancy {
			oldBoards := make([]int64, 0, len(queued))
			for _, item := range queued {
				oldBoards = append(oldBoards, item.pair.old.Id)
			}
			active, err := q.ListActiveHashboardDiscrepancyBoards(ctx, sqlc.ListActiveHashboardDiscrepancyBoardsParams{OrganizationID: orgID, BoardIds: oldBoards})
			if err != nil {
				return err
			}
			if len(active) != len(oldBoards) {
				return assetConflict()
			}
		}
		for _, item := range queued {
			old, replacement, err := loadReplacementBoards(ctx, q, e, orgID, item.pair)
			if err != nil {
				return err
			}
			if old.DeviceID != item.oldDevice || replacement.DeviceID != item.replacementDevice {
				return assetConflict()
			}
			if err := applyReplacement(ctx, q, e, orgID, actor, old, replacement); err != nil {
				return err
			}
		}
		return nil
	})
}

// loadReplacementBoards resolves and validates one pair's current leaves: the old
// board must be allocated and the replacement unallocated, available, visible, and
// at the expected revisions.
func loadReplacementBoards(ctx context.Context, q sqlc.Querier, e miningEstate, orgID int64, p replacementPair) (sqlc.ListHostedAccountMiningAssetsRow, sqlc.ListHostedAccountMiningAssetsRow, error) {
	var old, replacement sqlc.ListHostedAccountMiningAssetsRow
	encoded, err := json.Marshal([]*pb.MiningAssetReference{
		{Kind: pb.MiningAssetKind_MINING_ASSET_KIND_HASHBOARD, Id: p.old.Id},
		{Kind: pb.MiningAssetKind_MINING_ASSET_KIND_HASHBOARD, Id: p.replacement.Id},
	})
	if err != nil {
		return old, replacement, fleeterror.NewInternalErrorf("encode replacement board selection: %w", err)
	}
	rows, err := q.ListHostedAccountMiningAssets(ctx, sqlc.ListHostedAccountMiningAssetsParams{OrganizationID: orgID, AccountInternalID: e.account.ID, IsRoot: true, SelectedAssets: encoded})
	if err != nil {
		return old, replacement, err
	}
	for _, row := range rows {
		if row.ID == p.old.Id {
			old = row
		}
		if row.ID == p.replacement.Id {
			replacement = row
		}
	}
	if old.ID == 0 || replacement.ID == 0 || old.ClientID <= 0 || replacement.ClientID != 0 ||
		old.Revision != p.old.ExpectedRevision || replacement.Revision != p.replacement.ExpectedRevision ||
		!e.physicalRead(old) || !e.physicalRead(replacement) || !replacement.Available {
		return old, replacement, assetConflict()
	}
	return old, replacement, nil
}

// applyReplacement transfers one allocation after the devices are locked. It
// enforces the destination's site policy and the same-container restriction, then
// records the transfer. The container check protects against a placement change
// even when the allocation revision is unchanged.
func applyReplacement(ctx context.Context, q sqlc.Querier, e miningEstate, orgID int64, actor sqlc.User, old, replacement sqlc.ListHostedAccountMiningAssetsRow) error {
	if err := requireAllocationMiningGroups(ctx, q, orgID, []int64{replacement.DeviceID}); err != nil {
		return err
	}
	owner := old.OwnerAccountID
	path, policy, err := replacementOwnerPolicy(ctx, q, orgID, owner)
	if err != nil {
		return err
	}
	if !siteAllowed(policy, replacement.SiteID) {
		return fleeterror.NewInvalidArgumentError("replacement board is outside the allocated account's site policy")
	}
	// The replacement must occupy the allocated board's container, matching the
	// review picker's scope. Enforced on the server so the restriction holds for
	// any caller, not only the picker.
	if old.DeviceID <= 0 || replacement.DeviceID != old.DeviceID {
		return fleeterror.NewInvalidArgumentError("replacement board must be in the same container as the allocated board")
	}
	encoded, err := json.Marshal([]*pb.MiningAssetReference{
		{Kind: pb.MiningAssetKind_MINING_ASSET_KIND_HASHBOARD, Id: old.ID},
		{Kind: pb.MiningAssetKind_MINING_ASSET_KIND_HASHBOARD, Id: replacement.ID},
	})
	if err != nil {
		return fleeterror.NewInternalErrorf("encode replacement board selection: %w", err)
	}
	// Capture the outgoing board's configuration before the allocation change
	// clears it (which retires the assignment), so it can be carried to the
	// incoming board below. Absent means the board carried no configuration.
	// Scope to the allocation's current owner account (subclient over client, the
	// same identity pool_lifecycle uses for owner_account_id) so a configuration
	// left over from an ownership change -- e.g. a parent recall after the board
	// vanished -- is not inherited; the incoming board then falls back to the
	// owner default the allocation trigger enqueues.
	ownerAccountID := old.SubclientID
	if ownerAccountID <= 0 {
		ownerAccountID = old.ClientID
	}
	outgoingPool, err := q.GetReplacedHashboardPoolConfiguration(ctx, sqlc.GetReplacedHashboardPoolConfigurationParams{OrganizationID: orgID, OldAssetID: old.ID, DeviceID: old.DeviceID, OwnerAccountID: sql.NullInt64{Int64: ownerAccountID, Valid: ownerAccountID != 0}})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	outgoingPoolFound := err == nil
	if err := q.BeginHostedAccountAllocationChange(ctx, sqlc.BeginHostedAccountAllocationChangeParams{OrganizationID: orgID, SelectedAssets: encoded}); err != nil {
		return err
	}
	if _, err := q.SetHostedAccountAsset(ctx, sqlc.SetHostedAccountAssetParams{
		OrganizationID: orgID, Kind: int32(pb.MiningAssetKind_MINING_ASSET_KIND_HASHBOARD), AssetID: old.ID, DeviceID: old.DeviceID, HashboardID: sql.NullInt64{Int64: old.ID, Valid: true},
	}); err != nil {
		return err
	}
	if _, err := q.SetHostedAccountAsset(ctx, sqlc.SetHostedAccountAssetParams{
		OrganizationID: orgID, Kind: int32(pb.MiningAssetKind_MINING_ASSET_KIND_HASHBOARD), AssetID: replacement.ID, DeviceID: replacement.DeviceID, HashboardID: sql.NullInt64{Int64: replacement.ID, Valid: true},
		ClientID: sql.NullInt64{Int64: old.ClientID, Valid: true}, SubclientID: sql.NullInt64{Int64: old.SubclientID, Valid: old.SubclientID > 0},
	}); err != nil {
		return err
	}
	// The allocation write above enqueued the new owner's default pool
	// configuration for the incoming board. Replacement instead keeps the
	// outgoing board's own configuration running, so override that default with
	// the configuration captured before the change. Skipped when it had none.
	if outgoingPoolFound {
		if err := q.OverrideReplacementHashboardPoolConfiguration(ctx, sqlc.OverrideReplacementHashboardPoolConfigurationParams{
			OrganizationID: orgID, NewAssetID: replacement.ID, ConfigurationID: outgoingPool.ConfigurationID, RevisionID: outgoingPool.RevisionID,
		}); err != nil {
			return err
		}
	}
	return audit(ctx, q, actor, e.account, "account_hashboard_replaced", map[string]any{
		"child_account_id": path[1].AccountID, "allocated_account_id": owner, "asset_count": 1,
		"old_hashboard_id": old.ID, "replacement_hashboard_id": replacement.ID,
	})
}

// Both candidate reads and the final transfer use the deepest owner's full path.
func replacementOwnerPolicy(ctx context.Context, q sqlc.Querier, orgID int64, owner string) ([]Account, Sites, error) {
	path, err := loadPath(ctx, q, orgID, owner)
	if err != nil {
		return nil, Sites{}, err
	}
	for _, account := range path {
		if account.Suspended {
			return nil, Sites{}, denied()
		}
	}
	policy, err := sitePolicy(ctx, q, orgID, path, false)
	return path, policy, err
}

// replacementCandidatePolicy validates the replacement source and returns the
// owner site policy plus the source board's container. Candidates are restricted
// to that container, matching the same-container guard applyReplacement enforces.
func (e miningEstate) replacementCandidatePolicy(ctx context.Context, q sqlc.Querier, orgID int64, selection *pb.HashboardAllocationSelection) (Sites, int64, error) {
	if e.account.Depth != 0 || e.capabilities&Delegate == 0 {
		return Sites{}, 0, denied()
	}
	encoded, err := json.Marshal([]*pb.MiningAssetReference{{Kind: pb.MiningAssetKind_MINING_ASSET_KIND_HASHBOARD, Id: selection.Id}})
	if err != nil {
		return Sites{}, 0, fleeterror.NewInternalErrorf("encode replacement source: %w", err)
	}
	rows, err := q.ListHostedAccountMiningAssets(ctx, sqlc.ListHostedAccountMiningAssetsParams{
		OrganizationID: orgID, AccountInternalID: e.account.ID, IsRoot: true, SelectedAssets: encoded,
	})
	if err != nil {
		return Sites{}, 0, err
	}
	if len(rows) != 1 {
		return Sites{}, 0, assetConflict()
	}
	board := rows[0]
	if board.ClientID <= 0 || board.Revision != selection.ExpectedRevision || !e.physicalRead(board) || board.DeviceID <= 0 {
		return Sites{}, 0, assetConflict()
	}
	_, policy, err := replacementOwnerPolicy(ctx, q, orgID, board.OwnerAccountID)
	return policy, board.DeviceID, err
}
