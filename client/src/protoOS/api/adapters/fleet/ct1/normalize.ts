import type { FleetCt1Board, FleetCt1ModuleView, FleetModuleIssue } from "../source";
import {
  asContainerId,
  asDeviceId,
  asEntityKey,
  asModuleId,
  asResourceKey,
  asTankId,
  type BoardIdentity,
  type CommandCapabilities,
  type ComponentId,
  type ComponentRef,
  type ContainerTopology,
  type HardwareState,
  type HashboardHardware,
  type HashboardId,
  type HashboardNode,
  type HashboardTelemetry,
  type HealthState,
  type LevelRollup,
  type MinerError,
  type MiningStatus,
  type ModuleId,
  type ModuleNode,
  type OperationalStatus,
  type PsuHardware,
  type PsuTelemetry,
  ROOT_MODULE_KEY,
  type SystemInfoData,
  type TelemetrySnapshot,
} from "@/protoOS/store/contract";
import { createEmptyTelemetryState } from "@/protoOS/store/utils/createEmptyTelemetryState";
import { getHashboardId, getPsuId } from "@/protoOS/store/utils/entityIds";
import { sensorReading } from "@/protoOS/store/utils/sensorReading";
import { isMacAddress } from "@/protoOS/utils/macAddress";

/** The Fleet API is read-only for this scope: no device command runs. */
export const FLEET_CT1_COMMANDS: CommandCapabilities = {
  startStop: "unsupported",
  powerTarget: "unsupported",
  locate: "unsupported",
  reboot: "unsupported",
  cooling: "unsupported",
  logs: "unsupported",
  firmwareUpdate: "unsupported",
  poolEditing: "unsupported",
  passwordManagement: "unsupported",
};

const ready = (updatedAtMs: number) => ({ status: "ready" as const, updatedAtMs });
const terahash = (hashrateHs: number | undefined) => (hashrateHs === undefined ? undefined : hashrateHs / 1e12);

export const fleetCt1Ids = (view: FleetCt1ModuleView) => {
  const deviceId = asDeviceId(`device:fleet:${view.moduleKey}`);
  const containerId = asContainerId(`container:fleet:${view.moduleKey}`);
  const tankId = asTankId(`${containerId}:tank:${view.tankPosition}`);
  const moduleId = asModuleId(`${containerId}:tank:${view.tankPosition}:module:${view.modulePosition}`);
  return { deviceId, containerId, tankId, moduleId, psuId: getPsuId(1, moduleId) };
};

export const boardIdentity = (board: FleetCt1Board): BoardIdentity | undefined => {
  const mac = board.macAddress?.toLowerCase();
  if (mac && isMacAddress(mac)) return { kind: "mac", value: mac };
  if (board.serial) return { kind: "serial", value: board.serial };
  return undefined;
};

/** Fleet stores the shared SDK miner status. */
export const fleetMiningStatus = (state: string): MiningStatus => {
  switch (state) {
    case "active":
      return "mining";
    case "inactive":
    case "maintenance":
      return "stopped";
    case "error":
      return "error";
    case "needs_mining_pool":
      return "noPools";
    case "updating":
    case "reboot_required":
      return "poweringOn";
    default:
      return "unknown";
  }
};

const fleetHealth = (state: string, issues: FleetModuleIssue[]): HealthState => {
  if (state === "offline") return "offline";
  if (state === "error" || issues.some((issue) => issue.severity === "fault")) return "fault";
  if (issues.some((issue) => issue.severity === "warning")) return "degraded";
  return state === "unknown" ? "unknown" : "ok";
};

const issueSeverity = (severity: string): MinerError["severity"] =>
  severity === "fault" ? "critical" : severity === "warning" ? "warning" : "info";

const causeLabel = (issue: FleetModuleIssue) => {
  const cause = issue.cause
    .replace(/^HASHBOARD_ERROR_CAUSE_/, "")
    .replace(/^(BOARD|PSU)_/, "")
    .toLowerCase()
    .replaceAll("_", " ");
  return cause ? cause.charAt(0).toUpperCase() + cause.slice(1) : "Issue reported";
};

interface BoardEntry {
  id: HashboardId;
  identity: BoardIdentity;
  slot: number;
  board: FleetCt1Board;
}

const boardEntries = (view: FleetCt1ModuleView): BoardEntry[] =>
  view.slots.flatMap(({ position, board }) => {
    const identity = board && boardIdentity(board);
    return board && identity ? [{ id: getHashboardId(identity.value), identity, slot: position, board }] : [];
  });

export const toFleetCt1SystemInfo = (view: FleetCt1ModuleView): SystemInfoData => ({
  identity: {
    deviceId: fleetCt1Ids(view).deviceId,
    deviceType: "container",
    adapterId: "fleet",
    productName: "CT1",
    macAddresses: [],
  },
  moduleModel: "ct1",
  // Fleet reports no controller services; they are not this viewer's concern.
  webServer: { health: "running" },
  miningDriver: { health: "running" },
});

export const toFleetCt1OperationalStatus = (view: FleetCt1ModuleView): OperationalStatus => {
  const { moduleId } = fleetCt1Ids(view);
  return {
    owner: { kind: "module", id: moduleId },
    resource: ready(view.observedAtMs ?? Date.now()),
    miningStatus: fleetMiningStatus(view.state),
  };
};

export const toFleetCt1Hardware = (
  view: FleetCt1ModuleView,
  now = Date.now(),
): { hardware: HardwareState; telemetry: TelemetrySnapshot } => {
  const { deviceId, containerId, tankId, moduleId, psuId } = fleetCt1Ids(view);
  const owner = { kind: "module" as const, id: moduleId };
  const entries = boardEntries(view);
  const hashboards = new Map<HashboardId, HashboardHardware>();
  const hashboardNodes = new Map<HashboardId, HashboardNode>();
  const telemetry = createEmptyTelemetryState() as TelemetrySnapshot;
  for (const { id, identity, slot, board } of entries) {
    hashboards.set(id, {
      ref: { id, kind: "hashboard", owner },
      identity,
      serialNumber: board.serial,
      miningAsic: "unknown",
      firmware: board.firmwareVersion ? { version: board.firmwareVersion } : undefined,
    });
    hashboardNodes.set(id, { id, identity, moduleId, asicIds: [], location: { slot } });
    const hashrate = terahash(board.hashrateHs);
    const boardTelemetry: HashboardTelemetry = {
      hashboardId: id,
      healthObservedAt: board.observedAtMs,
      health: fleetHealth(board.state, board.issues),
      miningStatus: fleetMiningStatus(board.state),
      disconnected: board.state === "offline",
      faultSeverity: board.issues.some((issue) => issue.severity === "fault")
        ? "critical"
        : board.issues.some((issue) => issue.severity === "warning")
          ? "warning"
          : null,
      reportedIssueCount: board.issues.length,
      hashrate: sensorReading(hashrate, "TH/s"),
      power: sensorReading(board.powerW, "W"),
      averageAsicTemperature: sensorReading(board.temperatureC, "°C"),
    };
    telemetry.hashboards.set(id, boardTelemetry);
  }

  const psus = new Map<ComponentId, PsuHardware>();
  const psuIds: ComponentId[] = [];
  if (view.psu) {
    const psu = view.psu;
    psus.set(psuId, {
      ref: { id: psuId, kind: "psu", owner },
      slot: 1,
      serialNumber: psu.serial,
      manufacturer: psu.vendor,
      model: psu.model,
      firmware: psu.firmwareVersion ? { application: { version: psu.firmwareVersion } } : undefined,
    });
    const temperatures = [psu.inletTemperatureC, psu.srHeatsinkTemperatureC, psu.pfcHeatsinkTemperatureC].filter(
      (value): value is number => value !== undefined && Number.isFinite(value),
    );
    const psuTelemetry: PsuTelemetry = {
      componentId: psuId,
      observedAt: { electrical: psu.electricalObservedAtMs, temperatures: psu.thermalObservedAtMs },
      inputVoltage: sensorReading(psu.inputVoltageV, "V"),
      inputPower: sensorReading(psu.inputPowerW, "W"),
      outputVoltage: sensorReading(psu.outputVoltageV, "V"),
      outputPower: sensorReading(psu.outputPowerW, "W"),
      inletTemperature: sensorReading(psu.inletTemperatureC, "°C"),
      srHeatsinkTemperature: sensorReading(psu.srHeatsinkTemperatureC, "°C"),
      pfcHeatsinkTemperature: sensorReading(psu.pfcHeatsinkTemperatureC, "°C"),
      averageTemperature: sensorReading(
        temperatures.length ? temperatures.reduce((sum, value) => sum + value, 0) / temperatures.length : undefined,
        "°C",
      ),
      hotspotTemperature: sensorReading(temperatures.length ? Math.max(...temperatures) : undefined, "°C"),
    };
    telemetry.psus.set(psuId, psuTelemetry);
    psuIds.push(psuId);
  }

  const topology: ContainerTopology = {
    kind: "container",
    deviceId,
    containerId,
    container: {
      id: containerId,
      capabilities: FLEET_CT1_COMMANDS,
      tankIds: [tankId],
      controlBoardIds: [],
      fanIds: [],
      plantComponentIds: [],
    },
    tanks: new Map([
      [
        tankId,
        {
          id: tankId,
          containerId,
          capabilities: FLEET_CT1_COMMANDS,
          moduleIds: [moduleId],
          label: `Tank ${view.tankPosition}`,
          slot: view.tankPosition,
        },
      ],
    ]),
    modules: new Map<ModuleId, ModuleNode>([
      [
        moduleId,
        {
          id: moduleId,
          profile: "ct1",
          capabilities: { commands: FLEET_CT1_COMMANDS },
          tankId,
          hashboardIds: entries.map((entry) => entry.id),
          unmappedHashboardSlots: view.slots.filter((slot) => slot.occupancy === "empty").map((slot) => slot.position),
          unavailableHashboardSlots: view.slots
            .filter((slot) => slot.occupancy !== "empty" && !entries.some((entry) => entry.slot === slot.position))
            .map((slot) => slot.position),
          controlBoardIds: [],
          psuIds,
          fanIds: [],
          location: { tankLabel: `Tank ${view.tankPosition}`, moduleSlot: view.modulePosition },
        },
      ],
    ]),
    hashboards: hashboardNodes,
  };
  const hardware: HardwareState = {
    resource: ready(now),
    topology,
    controlBoards: new Map(),
    hashboards,
    asics: new Map(),
    psus,
    fans: new Map(),
    plant: new Map(),
  };

  const issues = [...view.issues, ...entries.flatMap((entry) => entry.board.issues)];
  const rollup: LevelRollup = {
    hashrate: sensorReading(terahash(view.hashrateHs), "TH/s"),
    power: sensorReading(view.powerW, "W"),
    efficiency: sensorReading(view.efficiencyJTh, "J/TH"),
    averageAsicTemperature: sensorReading(view.temperatureC, "°C"),
    miningStatus: fleetMiningStatus(view.state),
    health: fleetHealth(view.state, issues),
    boardCount: entries.length,
    onlineBoardCount: entries.filter((entry) => entry.board.state !== "offline").length,
    psuInputIds: psuIds.length ? psuIds : null,
  };
  for (const key of [asEntityKey(moduleId), asEntityKey(tankId), asEntityKey(containerId), ROOT_MODULE_KEY]) {
    telemetry.rollupsByEntity.set(key, rollup);
  }
  telemetry.resourceByScope.set(asResourceKey(`telemetry:current:${containerId}`), ready(view.observedAtMs ?? now));
  telemetry.containerInventory = { topology, hashboards };
  telemetry.containerModules = { containerId, moduleIds: [moduleId], psus };
  return { hardware, telemetry };
};

export const toFleetCt1Errors = (view: FleetCt1ModuleView): MinerError[] => {
  const { moduleId, psuId } = fleetCt1Ids(view);
  const owner = { kind: "module" as const, id: moduleId };
  const psuRef: ComponentRef = { id: psuId, kind: "psu", owner };
  const errors: MinerError[] = view.issues.map((issue, index) => ({
    id: `${moduleId}:${issue.component}:${issue.cause}:${index}`,
    code: issue.cause,
    message: `${issue.component === "psu" ? "PSU" : "Module"} · ${causeLabel(issue)}`,
    owner,
    component: issue.component === "psu" ? psuRef : undefined,
    source: issue.component === "psu" ? { kind: "psu", slot: 1 } : undefined,
    severity: issueSeverity(issue.severity),
    timestampMs: issue.observedAtMs,
  }));
  for (const { id, slot, board } of boardEntries(view)) {
    for (const [index, issue] of board.issues.entries()) {
      errors.push({
        id: `${id}:${issue.cause}:${index}`,
        code: issue.cause,
        message: causeLabel(issue),
        owner,
        component: { id, kind: "hashboard", owner },
        source: { kind: "hashboard", slot },
        severity: issueSeverity(issue.severity),
        timestampMs: issue.observedAtMs,
      });
    }
  }
  return errors;
};
