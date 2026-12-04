import type { Account } from "@/protoFleet/api/generated/hosted/v1/hosted_pb";

// A client needs operator review when current inventory cannot be read (the
// discrepancy list is then incomplete) or when it reports affected boards.
export const needsAssetReview = (child: Account) => {
  const summary = child.managementSummary;
  return !!summary && (summary.assetDiscrepancyCount > 0n || !summary.inventoryAvailable);
};
