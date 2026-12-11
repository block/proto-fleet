import { type IssueSummary, type ModuleGrid, overviewModuleStatuses } from "../types";
import { boardDisconnected, moduleBoardCoverage, moduleStatus, tankModules } from "@/protoOS/features/tanks/tankView";
import type { HardwareState, HashboardTelemetry, MinerError, TelemetryState } from "@/protoOS/store/contract";
import { psuHealth } from "@/protoOS/store/utils/psuFreshness";
import { moduleRouteValue, tankRouteValue } from "@/protoOS/topologyRouteParams";
import { ct1ModulePosition, ct1TankLayout } from "@/shared/utils/ct1ModulePosition";
import {
  type BoardTileState,
  type FaultSeverity,
  moduleBoardActivity,
  moduleHasNoMappedBoards,
  moduleTileReading,
} from "@/shared/utils/ct1ModuleState";

function faultSeverity(board: HashboardTelemetry | undefined) {
  if (board?.faultSeverity !== undefined) return board.faultSeverity;
  if (board?.health === "fault" || board?.miningStatus === "error") return "critical";
  return board?.health === "degraded" ? "warning" : null;
}

const boardDisplayState = (board: HashboardTelemetry | undefined, issues: MinerError[]): BoardTileState => {
  if (boardDisconnected(board)) return "offline";
  const severity = faultSeverity(board);
  if (severity === "critical" || issues.some((issue) => issue.severity === "critical")) return "attention";
  if (severity === "warning" || issues.some((issue) => issue.severity === "warning")) return "warning";
  switch (board?.miningStatus) {
    case "mining":
      return board.isolated ? "unknown" : "healthy";
    case "stopped":
    case "poweringOff":
    case "curtailed":
      return "sleeping";
    default:
      return "unknown";
  }
};

export function buildModuleGrid(
  hardware: HardwareState,
  telemetry: TelemetryState,
  errors: MinerError[],
  minerRoot: string,
  now = Date.now(),
): ModuleGrid | undefined {
  const topology = hardware.topology;
  if (topology?.kind !== "container") return undefined;
  const counts = Object.fromEntries(overviewModuleStatuses.map((status) => [status, 0])) as ModuleGrid["counts"];
  const tanks = [...topology.tanks.values()]
    .sort((a, b) => (a.slot ?? Infinity) - (b.slot ?? Infinity))
    .map((tank, tankIndex) => {
      const label = tank.label?.trim() || `Tank ${tank.slot ?? tankIndex + 1}`;
      const members = tankModules(tank, topology);
      const modules = members.map((module) => {
        const slot = module.location?.moduleSlot;
        const { boards: moduleBoards, hasUnknownSlots } = moduleBoardCoverage(module, topology);
        const boardsBySlot = new Map(moduleBoards.map((board) => [board.location?.slot, board]));
        const moduleErrors = errors.filter((error) => error.owner.kind === "module" && error.owner.id === module.id);
        const boards = [1, 2, 3].map((slot) => {
          const board = boardsBySlot.get(slot);
          if (!board) return module.unmappedHashboardSlots?.includes(slot) ? "empty" : "unknown";
          return boardDisplayState(
            telemetry.hashboards.get(board.id),
            moduleErrors.filter((error) => error.component?.id === board.id),
          );
        });
        const boardReadings = module.hashboardIds.map((id) => telemetry.hashboards.get(id));
        const boardSeverities = boardReadings.map((reading) => {
          // An explicit board fault remains on the module when its slot shows Offline.
          return boardDisconnected(reading) ? reading?.faultSeverity : faultSeverity(reading);
        });
        const psuStates = module.psuIds.map((id) => psuHealth(telemetry.psus.get(id), now));
        const reportedSeverities = moduleErrors.map((error) => error.severity);
        const critical =
          boardSeverities.includes("critical") ||
          reportedSeverities.includes("critical") ||
          psuStates.includes("fault");
        const warning =
          boardSeverities.includes("warning") ||
          reportedSeverities.includes("warning") ||
          psuStates.includes("degraded");
        const empty = moduleHasNoMappedBoards(boards);
        // Module membership gives connection and isolation evidence even when a slot is unknown.
        const hasUnavailableBoard = boardReadings.some((board) => boardDisconnected(board) || board?.isolated);
        const reportsAttention = hasUnavailableBoard && moduleStatus(boardReadings, hasUnknownSlots) === "attention";
        const reported = reportsAttention
          ? "attention"
          : moduleBoardActivity(boards, psuStates.length > 0 && psuStates.every((state) => state === "ok"));
        let severity: FaultSeverity | undefined;
        if (critical) severity = "critical";
        else if (warning) severity = "warning";
        const { state, severity: attentionSeverity } = moduleTileReading(reported, boards, severity);
        if (state === "attention" || !empty) counts[state] += 1;
        return {
          id: String(module.id),
          label: slot === undefined ? String(module.id) : String(slot).padStart(2, "0"),
          position: ct1ModulePosition(slot),
          name: `${label} module ${slot ?? module.id}`,
          to: `${minerRoot}/modules/${tankRouteValue(tank)}/${moduleRouteValue(module, tank.moduleIds.indexOf(module.id) + 1)}`,
          state,
          boards,
          attentionSeverity,
        };
      });
      return { id: String(tank.id), label, slot: tank.slot, ...ct1TankLayout, modules };
    });
  return { tanks, counts };
}

const issueLabel = (error: MinerError) => {
  if (error.title) return error.title;
  const words = error.code
    .replace(/^[A-Z]+_ERROR_CAUSE_/, "")
    .replace(/([a-z])([A-Z])/g, "$1 $2")
    .replaceAll("_", " ")
    .toLowerCase();
  return (words.charAt(0).toUpperCase() + words.slice(1)).replace(/\bpsu\b/i, "PSU");
};

const componentNouns: Partial<Record<string, [string, string]>> = {
  hashboard: ["board", "boards"],
  psu: ["PSU", "PSUs"],
  fan: ["fan", "fans"],
  module: ["module", "modules"],
  container: ["container", "containers"],
};

/** Collapse repeated reports into one row per issue; informational entries are not issues. */
export function buildIssueSummary(errors: MinerError[]): IssueSummary {
  const groups = new Map<string, { label: string; severity: "critical" | "warning"; kind: string; ids: Set<string> }>();
  for (const error of errors) {
    if (error.severity === "info") continue;
    const label = issueLabel(error);
    const kind = error.component?.kind ?? error.source?.kind ?? error.owner.kind;
    const key = `${error.severity}:${kind}:${label}`;
    const group = groups.get(key) ?? { label, severity: error.severity, kind, ids: new Set<string>() };
    group.ids.add(String(error.component?.id ?? error.owner.id));
    groups.set(key, group);
  }
  const rows = [...groups.entries()].map(([id, group]) => {
    const [singular, plural] = componentNouns[group.kind] ?? ["location", "locations"];
    return {
      id,
      label: group.label,
      severity: group.severity,
      count: group.ids.size,
      affected: `${group.ids.size} ${group.ids.size === 1 ? singular : plural}`,
    };
  });
  rows.sort(
    (a, b) =>
      Number(b.severity === "critical") - Number(a.severity === "critical") ||
      b.count - a.count ||
      a.label.localeCompare(b.label),
  );
  return {
    critical: rows.filter((row) => row.severity === "critical").length,
    warning: rows.filter((row) => row.severity === "warning").length,
    groups: rows.map(({ id, label, severity, affected }) => ({ id, label, severity, affected })),
  };
}
