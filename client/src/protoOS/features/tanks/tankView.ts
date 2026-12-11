import type { MiningScope } from "@/protoOS/api/adapters/types";
import type { ContainerTopology, HashboardTelemetry, ModuleNode, TankNode, Topology } from "@/protoOS/store/contract";

export const moduleStatuses = ["attention", "offline", "isolated", "sleeping", "healthy", "unknown"] as const;
export type ModuleStatus = (typeof moduleStatuses)[number];
export const statusLabels: Record<ModuleStatus, string> = {
  attention: "Needs attention",
  offline: "Offline",
  isolated: "Isolated",
  sleeping: "Sleeping",
  healthy: "Healthy",
  unknown: "Unknown",
};

export const boardDisconnected = (board: HashboardTelemetry | undefined) =>
  board?.disconnected ?? (board?.health === "offline" && !board.isolated);

export const boardNeedsPower = (board: HashboardTelemetry | undefined) =>
  !boardDisconnected(board) &&
  !board?.isolated &&
  (board?.miningStatus === "mining" || board?.miningStatus === "degradedMining");

export function boardHasHealthIssue(board: HashboardTelemetry | undefined) {
  if (!board) return false;
  if (board.faultSeverity || board.health === "fault" || board.miningStatus === "error") return true;
  if (board.health !== "degraded") return false;
  // MDK can report degraded health while a board starts, even without an issue.
  return board.miningStatus !== "poweringOn" || board.faultSeverity !== null || (board.reportedIssueCount ?? 0) > 0;
}

export const boardStatus = (board: HashboardTelemetry | undefined): ModuleStatus => {
  if (!board) return "unknown";
  if (boardDisconnected(board)) return board.faultSeverity ? "attention" : "offline";
  const sleeping = board.miningStatus === "stopped" || board.miningStatus === "curtailed";
  if (board.isolated && !sleeping) return "isolated";
  if (boardHasHealthIssue(board)) return "attention";
  if (sleeping) return "sleeping";
  if (board.health === "ok" && board.miningStatus === "mining") return "healthy";
  return "unknown";
};

export function hasMixedBoardActivity(statuses: ModuleStatus[]) {
  if (statuses.includes("offline") || statuses.includes("isolated")) {
    return statuses.includes("healthy") || statuses.includes("sleeping");
  }
  return statuses.includes("healthy") && statuses.includes("sleeping");
}

export const moduleStatus = (boards: (HashboardTelemetry | undefined)[], hasUnknownSlots = false): ModuleStatus => {
  if (!boards.length) return "unknown";
  const statuses = boards.map(boardStatus);
  if (statuses.includes("attention") || hasMixedBoardActivity(statuses)) return "attention";
  if (statuses.includes("offline")) {
    if (!hasUnknownSlots && statuses.every((status) => status === "offline")) return "offline";
    return "unknown";
  }
  if (hasUnknownSlots || statuses.includes("unknown")) return "unknown";
  if (statuses.every((status) => status === "isolated")) return "isolated";
  if (statuses.every((status) => status === "sleeping")) return "sleeping";
  return statuses.every((status) => status === "healthy") ? "healthy" : "attention";
};

export const tankModules = (tank: TankNode, topology: ContainerTopology) =>
  tank.moduleIds
    .flatMap((id) => {
      const module = topology.modules.get(id);
      return module ? [module] : [];
    })
    .sort((a, b) => (a.location?.moduleSlot ?? Infinity) - (b.location?.moduleSlot ?? Infinity));

export const moduleHashboards = (module: ModuleNode, topology: Topology) =>
  module.hashboardIds.map((id) => topology.hashboards.get(id)).filter((board) => board !== undefined);

export function moduleBoardCoverage(module: ModuleNode, topology: Topology) {
  const boards = moduleHashboards(module, topology);
  const mappedSlots = new Set(boards.map((board) => board.location?.slot));
  const missingSlots = [1, 2, 3].filter((slot) => !mappedSlots.has(slot));
  return {
    boards,
    hasUnknownSlots: missingSlots.some((slot) => !module.unmappedHashboardSlots?.includes(slot)),
  };
}

export const tankMiningScope = (tank: TankNode, modules: ModuleNode[]): MiningScope | undefined => {
  if (!Number.isSafeInteger(tank.slot) || !modules.length || modules.length !== tank.moduleIds.length) return undefined;
  if (modules.some((module) => !Number.isSafeInteger(module.location?.moduleSlot))) return undefined;
  // An empty scope means the entire container to CT1. Never send it for a tank action.
  return { modules: modules.map((module) => ({ tank: tank.slot!, module: module.location!.moduleSlot! })) };
};
