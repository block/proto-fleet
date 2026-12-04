import { type AssetDiscrepancy, AssetDiscrepancyCondition } from "@/protoFleet/api/generated/hosted/v1/hosted_pb";

export const CONDITION_LABEL: Record<AssetDiscrepancyCondition, string> = {
  [AssetDiscrepancyCondition.UNSPECIFIED]: "Unknown condition",
  [AssetDiscrepancyCondition.REPLACEMENT_SUGGESTED]: "Replacement suggested",
  [AssetDiscrepancyCondition.MISSING]: "Board missing",
  [AssetDiscrepancyCondition.LOCATION_UNKNOWN]: "Location unknown",
  [AssetDiscrepancyCondition.INVENTORY_UNAVAILABLE]: "Inventory unavailable",
  [AssetDiscrepancyCondition.NEEDS_REVIEW]: "Needs review",
};

export const conditionLabel = (row: AssetDiscrepancy) => CONDITION_LABEL[row.condition] ?? "Needs review";

// A board is a confident, one-click replacement only when its old board is gone
// and a single unallocated board has surfaced in its last known slot.
export const isSuggested = (row: AssetDiscrepancy) =>
  row.condition === AssetDiscrepancyCondition.REPLACEMENT_SUGGESTED && !!row.oldBoard && !!row.suggestedBoard;

export const oldLabel = (row: AssetDiscrepancy) => row.oldBoardLabel || `Board ${row.oldBoard?.id}`;
export const suggestedLabel = (row: AssetDiscrepancy) => row.suggestedBoardLabel || `Board ${row.suggestedBoard?.id}`;

// Plain-language explanation for why a replacement is proposed, shown in place of
// raw slot coordinates.
export const suggestionReason = (row: AssetDiscrepancy) =>
  `${oldLabel(row)} is no longer in current inventory, and the unallocated board ${suggestedLabel(row)} has appeared in its last known position.`;

export const discrepancyReason = (row: AssetDiscrepancy) => (isSuggested(row) ? suggestionReason(row) : row.reason);
