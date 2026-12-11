package hostedaccounts

import (
	"context"

	pb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// discrepancyConditions maps the view's classification strings to the proto
// enum. The view and the per-client counts classify identically, so the detail
// rows and the badge counts can never disagree.
var discrepancyConditions = map[string]pb.AssetDiscrepancyCondition{
	"replacement_suggested": pb.AssetDiscrepancyCondition_ASSET_DISCREPANCY_CONDITION_REPLACEMENT_SUGGESTED,
	"missing":               pb.AssetDiscrepancyCondition_ASSET_DISCREPANCY_CONDITION_MISSING,
	"location_unknown":      pb.AssetDiscrepancyCondition_ASSET_DISCREPANCY_CONDITION_LOCATION_UNKNOWN,
	"inventory_unavailable": pb.AssetDiscrepancyCondition_ASSET_DISCREPANCY_CONDITION_INVENTORY_UNAVAILABLE,
	"needs_review":          pb.AssetDiscrepancyCondition_ASSET_DISCREPANCY_CONDITION_NEEDS_REVIEW,
}

// discrepancyReasons explains a row when there is no replacement to confirm.
// REPLACEMENT_SUGGESTED carries a candidate instead of a reason.
var discrepancyReasons = map[string]string{
	"missing":               "No board is present in the last known slot.",
	"location_unknown":      "The board's current location is unknown.",
	"inventory_unavailable": "Current inventory is unavailable, so this board cannot be verified.",
	// The view gives needs_review for more than one cause: the candidate has no
	// current observation, it is already allocated, an account policy excludes
	// it, or more than one absent board claims the slot. The text must be
	// correct for each cause.
	"needs_review": "Another board is in the last known slot, but it cannot be suggested as the replacement; review manually.",
}

// ListAssetDiscrepancies returns the host operator's read-only allocation
// discrepancy rows, classified identically to the per-client counts. Review and
// candidate information are operator-only: the actor must hold Delegate on the
// host root account. An optional direct client narrows the rows to that client's
// affected boards, including boards it has delegated to subclients.
func (s *Service) ListAssetDiscrepancies(ctx context.Context, actorID, orgID int64, request *pb.ListAccountAssetDiscrepanciesRequest) (*pb.ListAccountAssetDiscrepanciesResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, miningTransactionTimeout)
	defer cancel()

	return db.WithTransactionTimeout(ctx, s.conn, miningTransactionTimeout, func(q sqlc.Querier) (*pb.ListAccountAssetDiscrepanciesResponse, error) {
		e, err := loadMiningEstate(ctx, q, actorID, orgID, request.AccountId, false, miningRead)
		if err != nil {
			return nil, err
		}
		// Review is host-only: the request account must be the host root, where
		// loadMiningEstate already required Delegate rather than View.
		if e.account.Depth != 0 {
			return nil, denied()
		}

		// Clamp to the host operator's physical-read authority, as the sibling
		// ListAssets does, so a site-restricted host does not see board identities,
		// positions, or candidates from sites it cannot read.
		authority, err := e.physicalReadAuthority()
		if err != nil {
			return nil, err
		}
		params := sqlc.ListHostedAccountAllocationDiscrepanciesParams{OrganizationID: orgID, HostAuthority: authority}
		if request.ClientAccountId != nil {
			child, ok := e.child(*request.ClientAccountId)
			if !ok {
				return nil, fleeterror.NewInvalidArgumentError("client is not a direct client of this host account")
			}
			params.FilterClient = true
			params.ClientInternalID = child.ID
		}

		rows, err := q.ListHostedAccountAllocationDiscrepancies(ctx, params)
		if err != nil {
			return nil, err
		}

		response := &pb.ListAccountAssetDiscrepanciesResponse{
			InventoryAvailable: true,
			CanManage:          e.capabilities&Delegate != 0,
		}
		for _, row := range rows {
			if row.Condition == "inventory_unavailable" {
				response.InventoryAvailable = false
			}
			response.Discrepancies = append(response.Discrepancies, discrepancyDTO(row))
		}
		return response, nil
	})
}

func (e miningEstate) child(accountID string) (sqlc.ListHostedAccountAssetChildrenRow, bool) {
	for _, child := range e.children {
		if child.AccountID == accountID {
			return child, true
		}
	}
	return sqlc.ListHostedAccountAssetChildrenRow{}, false
}

func discrepancyDTO(row sqlc.ListHostedAccountAllocationDiscrepanciesRow) *pb.AssetDiscrepancy {
	d := &pb.AssetDiscrepancy{
		Condition:         discrepancyConditions[row.Condition],
		OldBoard:          &pb.HashboardAllocationSelection{Id: row.BoardID, ExpectedRevision: row.AllocationRevision},
		OldBoardLabel:     row.OldBoardLabel,
		OwnerAccountId:    row.OwnerAccountID,
		OwnerAccountName:  row.OwnerAccountName,
		LastContainerId:   row.LastDeviceID,
		LastContainerName: row.LastContainerName,
		LastModuleId:      row.LastModuleID,
		LastPosition:      row.LastPosition,
		Reason:            discrepancyReasons[row.Condition],
	}
	if row.ControllerObservedAt.Valid {
		d.EvidenceTime = timestamppb.New(row.ControllerObservedAt.Time)
	}
	if row.Condition == "replacement_suggested" && row.CandidateBoardID != 0 {
		d.SuggestedBoard = &pb.HashboardAllocationSelection{Id: row.CandidateBoardID, ExpectedRevision: row.CandidateRevision}
		d.SuggestedBoardLabel = row.CandidateBoardLabel
		d.SuggestedContainerId = row.CandidateContainerID
		d.SuggestedContainerName = row.CandidateContainerName
	}
	return d
}
