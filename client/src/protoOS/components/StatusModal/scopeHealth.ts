import {
  boardActivity,
  boardHasHealthIssue,
  boardHealthUnavailable,
  boardStatus,
  hasMixedBoardActivity,
  moduleBoardCoverage,
  moduleIssues,
  modulePsuHealth,
  moduleStatus,
  type ModuleStatus,
  moduleStatusWithPsu,
} from "@/protoOS/features/tanks/tankView";
import {
  asEntityKey,
  type ComponentRef,
  type HardwareState,
  type HashboardId,
  type HashboardTelemetry,
  type MinerError,
  type MiningStatus,
  type ModuleId,
  type TankId,
  type TelemetryState,
} from "@/protoOS/store/contract";
import { readingStatus } from "@/protoOS/store/utils/readingFreshness";

export type HealthScope = { kind: "container" } | { kind: "tank"; id: TankId } | { kind: "module"; id: ModuleId };

function shouldExplainStoppedBoards(boards: (HashboardTelemetry | undefined)[]) {
  const statuses = boards.map(boardActivity);
  if (statuses.includes("attention")) return true;
  if (statuses.includes("offline") || statuses.includes("unknown")) return false;
  return hasMixedBoardActivity(statuses);
}

function observedBoardStatus(reading: HashboardTelemetry | undefined): ModuleStatus {
  const status = boardStatus(reading);
  // Isolation must not hide reported faults.
  return status === "isolated" && boardHasHealthIssue(reading) ? "attention" : status;
}

/** Topology determines membership; slots and display labels are never identities. */
export function getScopeHealth(
  scope: HealthScope,
  hardware: HardwareState,
  telemetry: TelemetryState,
  errors: MinerError[],
  now = Date.now(),
) {
  const topology = hardware.topology;
  if (topology?.kind !== "container") return undefined;
  const tank = scope.kind === "tank" ? topology.tanks.get(scope.id) : undefined;
  const selectedModule = scope.kind === "module" ? topology.modules.get(scope.id) : undefined;
  if ((scope.kind === "tank" && !tank) || (scope.kind === "module" && !selectedModule)) return undefined;
  const modules = [...topology.modules.values()]
    .filter(
      (module) => scope.kind === "container" || tank?.moduleIds.includes(module.id) || module.id === selectedModule?.id,
    )
    .map((module) => ({
      module,
      boards: module.hashboardIds.map((id) => telemetry.hashboards.get(id)),
      issues: moduleIssues(module, topology, errors),
    }));
  const scopedErrors =
    scope.kind === "container"
      ? errors.filter((error) => error.severity !== "info")
      : modules.flatMap(({ issues }) => issues);
  const affected = new Set(scopedErrors.flatMap((error) => (error.component ? [error.component.id] : [])));
  const reportedComponents = new Set([
    ...affected,
    ...scopedErrors.flatMap((error) => error.reportedBy?.map((reporter) => reporter.component.id) ?? []),
  ]);
  const observations: { component: ComponentRef; message: string; status: ModuleStatus }[] = [];
  const moduleStatuses = new Map<ModuleId, ModuleStatus>();
  const unlocated =
    scope.kind === "container" ? [...topology.hashboards.values()].filter((board) => !board.moduleId) : [];
  const unlocatedReading = (id: HashboardId) => {
    const reading = telemetry.hashboards.get(id);
    return readingStatus(reading?.healthObservedAt, now) === "current" ? reading : undefined;
  };
  // Mixed mining states include container-owned boards without physical locations.
  const scopePartiallyStopped = shouldExplainStoppedBoards([
    ...modules.flatMap(({ boards }) => boards),
    ...unlocated.map((board) => unlocatedReading(board.id)),
  ]);
  const observe = (component: ComponentRef, status: ModuleStatus, message: string) => {
    if (status === "attention" || status === "offline") affected.add(component.id);
    if (!reportedComponents.has(component.id) && ["attention", "offline", "unknown"].includes(status)) {
      observations.push({ component, message, status });
    }
  };
  let missingPositions = false;
  let missingBoardReadings = false;
  for (const { module, boards, issues } of modules) {
    const { hasUnknownSlots } = moduleBoardCoverage(module, topology);
    missingPositions ||= hasUnknownSlots;
    const psus = modulePsuHealth(module, telemetry.psus, boards, now);
    let status = moduleStatus(boards, hasUnknownSlots);
    const partiallyStopped = scopePartiallyStopped || shouldExplainStoppedBoards(boards);
    module.hashboardIds.forEach((id, index) => {
      const state = observedBoardStatus(boards[index]);
      missingBoardReadings ||= state === "unknown" || boardHealthUnavailable(boards[index]);
      const explainStopped = partiallyStopped && (state === "sleeping" || state === "isolated");
      if (state === "attention" || explainStopped) status = "attention";
      observe(
        { kind: "hashboard", id, owner: { kind: "module", id: module.id } },
        explainStopped ? "attention" : state,
        explainStopped
          ? state === "sleeping"
            ? "Sleeping"
            : "Isolated"
          : state === "attention"
            ? "Fault reported; details unavailable"
            : state === "offline"
              ? "Offline"
              : "Readings unavailable",
      );
    });
    for (const { id, health } of psus.readings) {
      if (health === undefined) continue;
      const psuStatus =
        health === "fault" || health === "degraded"
          ? "attention"
          : health === "offline"
            ? "offline"
            : health === "ok"
              ? "healthy"
              : "unknown";
      observe(
        { kind: "psu", id, owner: { kind: "module", id: module.id } },
        psuStatus,
        psuStatus === "attention"
          ? "Fault reported; details unavailable"
          : psuStatus === "offline"
            ? "Offline"
            : "Readings unavailable",
      );
    }
    if (issues.length) status = "attention";
    moduleStatuses.set(module.id, moduleStatusWithPsu(status, psus));
  }
  // Unlocated boards have container ownership; their faults must not disappear
  // when they are removed from physical module summaries.
  const unlocatedStatuses: ModuleStatus[] = [];
  for (const board of unlocated) {
    const reading = unlocatedReading(board.id);
    const status = observedBoardStatus(reading);
    missingBoardReadings ||= status === "unknown" || boardHealthUnavailable(reading);
    const explainStopped = scopePartiallyStopped && (status === "sleeping" || status === "isolated");
    unlocatedStatuses.push(explainStopped ? "attention" : status);
    observe(
      { kind: "hashboard", id: board.id, owner: { kind: "container", id: topology.containerId } },
      explainStopped ? "attention" : status,
      !reading
        ? "Readings unavailable"
        : explainStopped
          ? status === "sleeping"
            ? "Sleeping"
            : "Isolated"
          : "Location unknown",
    );
  }
  const parentTank = selectedModule?.tankId ? topology.tanks.get(selectedModule.tankId) : tank;
  const label = selectedModule
    ? `${parentTank?.label ?? "Tank"} · Module ${selectedModule.location?.moduleSlot ?? selectedModule.id}`
    : (tank?.label ?? (tank ? `Tank ${tank.slot ?? tank.id}` : "Container"));
  const states = [...moduleStatuses.values(), ...unlocatedStatuses];
  const needsAttention = affected.size > 0 || scopedErrors.length > 0 || states.includes("attention");
  const unknown = !states.length || states.includes("unknown") || (tank && modules.length !== tank.moduleIds.length);
  const affectedModules = [...moduleStatuses.values()].filter(
    (state) => state === "attention" || state === "offline",
  ).length;
  let title = "All components operational";
  let subtitle = "No active component errors reported";
  if (needsAttention) {
    title = "Needs attention";
    const count = (value: number, word: string) => `${value} ${word}${value === 1 ? "" : "s"}`;
    const across = scope.kind !== "module" && affectedModules > 0 ? ` across ${count(affectedModules, "module")}` : "";
    const details = [];
    if (affected.size) details.push(`${count(affected.size, "component")} affected${across}`);
    if (scopedErrors.length) details.push(count(scopedErrors.length, "reported issue"));
    if (!details.length && affectedModules) details.push(`${count(affectedModules, "module")} affected`);
    subtitle = details.join(" · ");
    if (missingBoardReadings) subtitle += ". Some hashboard readings are unavailable.";
    else if (missingPositions) subtitle += ". Some hashboard positions are unknown.";
  } else if (unknown) {
    title = "Status unknown";
    subtitle =
      missingPositions && !missingBoardReadings
        ? "Some hashboard positions are unknown."
        : "Some component readings are unavailable";
  } else if (states.every((state) => state === "sleeping")) {
    title = "Sleeping";
  } else if (states.every((state) => state === "isolated")) {
    title = "Isolated";
  }
  const entityId = tank?.id ?? selectedModule?.id ?? topology.containerId;
  return {
    label,
    title,
    subtitle,
    errors: scopedErrors,
    observations,
    moduleStatuses,
    affectedComponents: affected.size,
    affectedModules,
    needsAttention,
    rollup: telemetry.rollupsByEntity.get(asEntityKey(entityId)),
  };
}

export const miningStatusLabels: Record<MiningStatus, string> = {
  uninitialized: "Not initialized",
  poweringOn: "Powering on",
  mining: "Mining",
  degradedMining: "Mining (needs attention)",
  poweringOff: "Powering off",
  stopped: "Stopped",
  curtailed: "Curtailed",
  noPools: "No pools",
  error: "Error",
  unknown: "Unknown",
};
