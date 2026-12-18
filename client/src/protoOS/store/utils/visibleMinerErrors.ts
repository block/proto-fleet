import type {
  ErrorSourceLocator,
  HardwareState,
  MinerError,
  MinerErrorObservations,
  ModuleId,
  PsuRef,
  PsuThermalObservation,
} from "../contract";
import { getModuleIdAt, getPsuId } from "./entityIds";
import { selectPsuObservation } from "./psuFreshness";
import { readingStatus } from "./readingFreshness";

export function psuPosition(ref: PsuRef, hardware: HardwareState): ErrorSourceLocator["modulePosition"] {
  const module = ref.owner.kind === "module" ? hardware.topology?.modules.get(ref.owner.id) : undefined;
  const slot = module?.location?.moduleSlot;
  if (!module?.tankId || slot === undefined) return undefined;
  return {
    originalRef: ref,
    tankId: module.tankId,
    slot,
    boardIds: module.hashboardIds,
    serial: hardware.psus.get(ref.id)?.serialNumber,
  };
}

/** Match a shared supply only when the same boards still identify its original position. */
function matchPsuRef(position: NonNullable<ErrorSourceLocator["modulePosition"]>, hardware: HardwareState): PsuRef {
  const { originalRef: ref } = position;
  const { topology } = hardware;
  if (topology?.kind !== "container" || ref.owner.kind !== "module" || topology.modules.has(ref.owner.id)) return ref;
  let id: ModuleId | undefined;
  for (const boardId of position.boardIds) {
    const current = topology.hashboards.get(boardId)?.moduleId;
    if (!current) continue;
    if (id && current !== id) return ref;
    id = current;
  }
  if (!id) return ref;
  const module = topology.modules.get(id);
  if (module?.tankId !== position.tankId || module.location?.moduleSlot !== position.slot) return ref;
  return { kind: "psu", id: getPsuId(1, id), owner: { kind: "module", id } };
}

/** A replacement supply can have the same module and slot as the previous supply. */
export function resolvePsuRef(
  position: NonNullable<ErrorSourceLocator["modulePosition"]>,
  hardware: HardwareState,
  newerReport = false,
) {
  const ref = matchPsuRef(position, hardware);
  const serial = hardware.psus.get(ref.id)?.serialNumber;
  // A new supply can report a fault before its inventory request completes.
  if (!newerReport && serial && position.serial && serial !== position.serial) return undefined;
  const original = position.originalRef;
  if (ref.id === original.id) return ref;
  // Compare serials across replacements, but only follow ID changes caused by a missing module ID.
  const fallbackId = getModuleIdAt(position.tankId, position.slot);
  return original.owner.id === fallbackId || ref.owner.id === fallbackId ? ref : original;
}

export function resolveReportedPsu(
  error: MinerError,
  hardware: HardwareState,
  newerReport = false,
): MinerError | undefined {
  if (!error.source?.modulePosition || error.component?.kind !== "psu") return error;
  const component = resolvePsuRef(error.source.modulePosition, hardware, newerReport);
  if (!component) return undefined;
  return component.id === error.component.id ? error : { ...error, owner: component.owner, component };
}

export function thermalFaultSeverity(samples: PsuThermalObservation[], now: number) {
  const sample = selectPsuObservation(samples, now);
  if (!sample || readingStatus(sample.observedAt, now) !== "current") return undefined;
  if (sample.health === "fault") return "critical";
  if (sample.health === "degraded") return "warning";
  return undefined;
}

/** Board reports remain visible. Thermal evidence can add a fault or raise its severity. */
export function visibleMinerErrors({ reports, thermal }: MinerErrorObservations, now: number): MinerError[] {
  if (!thermal.length) return reports;
  const errors = new Map(reports.map((report) => [report.id, report]));
  for (const { id, component, source, samples } of thermal) {
    const severity = thermalFaultSeverity(samples, now);
    if (!severity) continue;
    const board = errors.get(id);
    if (board && (board.severity === "critical" || board.severity === severity)) continue;
    const critical = severity === "critical";
    errors.set(id, {
      ...board,
      id,
      component,
      owner: component.owner,
      source: board?.source ?? source ?? { kind: "psu", slot: 1 },
      severity,
      code: critical ? "PSU_OVER_TEMPERATURE_FAULT" : "PSU_OVER_TEMPERATURE_WARNING",
      message: critical ? "PSU over temperature fault" : "PSU over temperature warning",
    });
  }
  return [...errors.values()];
}
