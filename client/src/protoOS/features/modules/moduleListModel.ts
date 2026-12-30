import {
  boardHasHealthIssue,
  issueHashboardId,
  moduleBoardCoverage,
  moduleIssues,
  modulePsuHealth,
  moduleStatus,
  type ModuleStatus,
  moduleStatusWithPsu,
} from "@/protoOS/features/tanks/tankView";
import {
  asEntityKey,
  type ContainerTopology,
  type HashboardTelemetry,
  type MetricTelemetry,
  type MinerError,
  type ModuleNode,
  type TankNode,
  type TelemetryState,
} from "@/protoOS/store/contract";
import type { SortDirection } from "@/shared/components/List/types";

export type ModuleColumn =
  "name" | "position" | "status" | "issues" | "hashrate" | "temperature" | "power" | "efficiency";
export const moduleColumns: ModuleColumn[] = [
  "name",
  "position",
  "status",
  "issues",
  "hashrate",
  "temperature",
  "power",
  "efficiency",
];
export const sortableModuleColumns = new Set<ModuleColumn>(moduleColumns);
export interface ModuleListItem {
  id: string;
  module: ModuleNode;
  tank?: TankNode;
  name: string;
  position: string;
  status: ModuleStatus;
  hasErrors: boolean;
  issues: "present" | "none" | "unknown";
  issueCount: number | null;
  issuesComplete: boolean;
  hashrate: number | null;
  temperature: number | null;
  power: number | null;
  efficiency: number | null;
}

export const moduleName = (module: ModuleNode, tank?: TankNode) =>
  `T${tank?.slot ?? "?"}-P${module.location?.moduleSlot ?? "?"}`;

const latestValue = (metric?: MetricTelemetry): number | null => {
  const value = metric?.latest?.value;
  return value != null && Number.isFinite(value) ? value : null;
};

function knownIssueCount(readings: (HashboardTelemetry | undefined)[], issues: MinerError[]) {
  // A shared power supply fault has one detail but can appear in several board totals.
  let unmatched = 0;
  for (const board of readings) {
    if (!board?.reportedIssueCount) continue;
    const detailed = issues.filter(
      (issue) =>
        issueHashboardId(issue) === board.hashboardId ||
        issue.reportedBy?.some(({ component }) => component.id === board.hashboardId),
    ).length;
    unmatched += Math.max(0, board.reportedIssueCount - detailed);
  }
  // Only a hashboard report can already be part of a board total.
  const unassigned = issues.filter(
    (issue) =>
      !issue.component &&
      !issue.reportedBy?.length &&
      issue.owner.kind === "module" &&
      issue.source?.kind === "hashboard",
  ).length;
  return issues.length + Math.max(0, unmatched - unassigned);
}

export const buildModuleRows = (
  topology: ContainerTopology,
  telemetry: TelemetryState,
  errors: MinerError[] = [],
  now = Date.now(),
): ModuleListItem[] =>
  [...topology.modules.values()].map((module) => {
    const tank = module.tankId ? topology.tanks.get(module.tankId) : undefined;
    const { hasUnknownSlots } = moduleBoardCoverage(module, topology);
    const readings = module.hashboardIds.map((id) => telemetry.hashboards.get(id));
    const psu = modulePsuHealth(module, telemetry.psus, readings, now);
    const issuesComplete = !hasUnknownSlots && readings.every((board) => board?.reportedIssueCount != null);
    const knownCount = knownIssueCount(readings, moduleIssues(module, topology, errors));
    const rollup = telemetry.rollupsByEntity.get(asEntityKey(module.id));
    const hasErrors =
      knownCount > 0 ||
      readings.some(boardHasHealthIssue) ||
      psu.hasFault ||
      module.fanIds.some((id) => {
        const health = telemetry.fans.get(id)?.health;
        return health === "fault" || health === "degraded";
      });

    return {
      id: module.id,
      module,
      tank,
      name: moduleName(module, tank),
      position: `${tank?.slot ?? "?"}-${module.location?.moduleSlot === undefined ? "?" : String(module.location.moduleSlot).padStart(2, "0")}`,
      status: hasErrors ? "attention" : moduleStatusWithPsu(moduleStatus(readings, hasUnknownSlots), psu),
      hasErrors,
      issues: knownCount > 0 ? "present" : issuesComplete ? "none" : "unknown",
      issueCount: knownCount > 0 || issuesComplete ? knownCount : null,
      issuesComplete,
      hashrate: latestValue(rollup?.hashrate),
      temperature: latestValue(rollup?.temperature),
      power: latestValue(rollup?.power),
      efficiency: latestValue(rollup?.efficiency),
    };
  });

export const compareModuleRows = (
  a: ModuleListItem,
  b: ModuleListItem,
  field: ModuleColumn,
  direction: SortDirection,
): number => {
  const sign = direction === "asc" ? 1 : -1;
  const compareNumber = (left: number | null | undefined, right: number | null | undefined) =>
    left == null ? (right == null ? 0 : 1) : right == null ? -1 : (left - right) * sign;
  let comparison = 0;
  if (field === "name" || field === "position") {
    comparison =
      compareNumber(a.tank?.slot, b.tank?.slot) ||
      compareNumber(a.module.location?.moduleSlot, b.module.location?.moduleSlot);
  } else if (field === "hashrate" || field === "temperature" || field === "power" || field === "efficiency")
    comparison = compareNumber(a[field], b[field]);
  else if (field === "issues") comparison = compareNumber(a.issueCount, b.issueCount);
  else if (field === "status") comparison = a.status.localeCompare(b.status) * sign;
  return comparison || a.id.localeCompare(b.id);
};
