export const tileLabels = {
  healthy: "Hashing",
  offline: "Offline",
  unknown: "Unknown",
  sleeping: "Sleeping",
  attention: "Needs attention",
};

export type ModuleTileState = keyof typeof tileLabels;
export type BoardTileState = ModuleTileState | "empty" | "warning";
export type FaultSeverity = "critical" | "warning";

export function moduleBoardActivity(boards: readonly BoardTileState[], canConfirmHashing = true): ModuleTileState {
  const populated = boards.filter((board) => board !== "empty");
  if (!populated.length) return "unknown";
  if (populated.every((board) => board === "sleeping")) return "sleeping";
  if (canConfirmHashing && populated.every((board) => board === "healthy")) return "healthy";
  return "unknown";
}

export function moduleTileReading(
  reported: ModuleTileState,
  boards: readonly BoardTileState[],
  severity?: FaultSeverity,
): { state: ModuleTileState; severity?: FaultSeverity } {
  if (severity === "critical" || boards.includes("attention")) return { state: "attention", severity: "critical" };
  if (severity === "warning" || boards.includes("warning")) return { state: "attention", severity: "warning" };
  if (reported === "attention") return { state: reported, severity: "warning" };
  if (boards.includes("offline")) {
    if (boards.every((board) => board === "offline" || board === "empty")) return { state: "offline" };
    if (boards.includes("healthy") || boards.includes("sleeping")) return { state: "attention", severity: "warning" };
    return { state: "unknown" };
  }
  if (boards.includes("sleeping") && boards.includes("healthy")) return { state: "attention", severity: "warning" };
  return { state: reported };
}

export function tankAttentionLabel(modules: readonly { state: ModuleTileState | "isolated" }[]) {
  const count = modules.filter((module) => module.state === "attention" || module.state === "isolated").length;
  if (!count) return undefined;
  return count === 1 ? "1 module needs attention" : `${count} modules need attention`;
}

export function moduleHasNoMappedBoards(boards?: readonly BoardTileState[]) {
  return boards?.length === 3 && boards.every((board) => board === "empty");
}
