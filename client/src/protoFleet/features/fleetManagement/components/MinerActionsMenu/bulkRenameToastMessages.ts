import { countLabel, pluralize } from "@/shared/utils/countLabel";

const formatMinerCount = (count: number): string => countLabel(count, "miner");

export const getBulkRenameLoadingMessage = (selectionCount: number): string =>
  pluralize(selectionCount, "Renaming miner");

export const getBulkRenameSuccessMessage = (renamedCount: number, unchangedCount: number): string => {
  if (unchangedCount === 0) {
    return `Renamed ${formatMinerCount(renamedCount)}`;
  }

  if (renamedCount === 0) {
    return `${formatMinerCount(unchangedCount)} unchanged`;
  }

  return `Renamed ${formatMinerCount(renamedCount)}; ${formatMinerCount(unchangedCount)} unchanged`;
};

export const getBulkRenameFailureMessage = (failedCount: number): string =>
  `Failed to rename ${formatMinerCount(failedCount)}`;

export const getBulkRenameRequestFailureMessage = (selectionCount: number): string =>
  pluralize(selectionCount, "Failed to rename miner");
