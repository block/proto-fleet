import {
  EntityKind,
  type EntityRef,
  type HashboardSlot,
  type InventoryItem,
  type ModuleHashboards,
  type ModuleIssue,
} from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";
import {
  type BoardTileState,
  type FaultSeverity,
  moduleBoardActivity,
  moduleTileReading,
  type ModuleTileState,
} from "@/shared/utils/ct1ModuleState";

export const inventoryModuleStates: Record<string, ModuleTileState | undefined> = {
  active: "healthy",
  error: "attention",
  offline: "offline",
  inactive: "sleeping",
  maintenance: "sleeping",
  updating: "attention",
  needs_mining_pool: "attention",
  reboot_required: "attention",
};

export function isCurrentTankModule(item: InventoryItem): item is InventoryItem & { ref: EntityRef } {
  return item.ref?.kind === EntityKind.MODULE && item.state !== "retired";
}

function issueSeverity(issues: ModuleIssue[] = []) {
  if (issues.some((issue) => issue.severity === "fault")) return "critical";
  if (issues.some((issue) => issue.severity === "warning")) return "warning";
}

function boardState(slot: HashboardSlot | undefined, psuFault: boolean): BoardTileState {
  if (slot?.occupancy === "empty") return "empty";
  const board = slot?.occupancy === "occupied" ? slot.board : undefined;
  if (!board) return "unknown";
  const projectedState = inventoryModuleStates[board.state];
  // The server leaves raw mining state in the response after it expires or
  // loses attribution. Use it only with a usable projected state.
  const miningState = projectedState ? board.miningState : undefined;
  if (projectedState === "offline" || miningState === "MINING_STATE_DISCONNECTED") return "offline";
  // A shared PSU fault can set the collected state to error. Board bars use
  // board issues and mining state so they do not inherit the shared fault.
  const severity = issueSeverity(board.issues);
  const isMining = miningState === "MINING_STATE_MINING";
  const aggregateError = board.state === "error";
  const reportedFault = !miningState && !board.isolated && aggregateError && !psuFault;
  const operatingFault =
    miningState === "MINING_STATE_ERROR" || (isMining && (board.hashrailOk === false || board.refclksOk === false));
  if (severity === "critical" || operatingFault || reportedFault) return "attention";
  if (severity === "warning") return "warning";
  if (miningState === "MINING_STATE_IDLE" || miningState === "MINING_STATE_READY") return "sleeping";
  if (!projectedState || board.isolated) return "unknown";
  if (!miningState) {
    if (aggregateError) return "unknown";
    // Updates and other operational states call for attention without a hardware fault.
    return projectedState === "attention" ? "warning" : projectedState;
  }
  if (isMining) return "healthy";
  return "unknown";
}

export function tankModuleReading(
  item: InventoryItem,
  detail: ModuleHashboards | undefined,
  { stale, boardDetailExpected }: { stale: boolean; boardDetailExpected: boolean },
): {
  boards: BoardTileState[];
  state: ModuleTileState;
  severity?: FaultSeverity;
} {
  if (stale) return { state: "unknown", boards: ["unknown", "unknown", "unknown"] };
  const slots = [1, 2, 3].map((position) => detail?.slots.find((slot) => slot.position === position));
  const moduleIssues = item.moduleIssues?.items ?? [];
  const psuFault = moduleIssues.some((issue) => issue.component === "psu" && issue.severity === "fault");
  const boards = slots.map((slot) => boardState(slot, psuFault));
  // A disconnected board can still carry a current issue. Keep its bar
  // offline and let the issue contribute to the module's status.
  const issues = [
    ...moduleIssues,
    ...slots.flatMap((slot) => (slot?.occupancy === "occupied" ? (slot.board?.issues ?? []) : [])),
  ];
  const severity = item.state === "error" ? "critical" : issueSeverity(issues);
  let reported = inventoryModuleStates[item.state] ?? "unknown";
  if (detail && reported !== "attention") reported = moduleBoardActivity(boards);
  else if (boardDetailExpected && reported === "healthy") reported = "unknown";
  return { boards, ...moduleTileReading(reported, boards, severity) };
}
