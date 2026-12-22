import type { ContainerHistoryRequest, ContainerHistoryResult } from "./containerHistory";
import type { ControllerDiagnosticsResult } from "./controllerDiagnostics";
import type { ControllerUpdate } from "./controllerUpdate";
import type { FeedMapping } from "./feedMapping";
import type { HashboardFirmware } from "./hashboardFirmware";
import type { ChangePasswordRequest } from "./mdkV1";
import type { ModuleVoltageSetting, ModuleVoltageWriteResult } from "./moduleVoltage";
import type { PerformanceTests } from "./performanceTests";
import type { PlantHistoryPage, PlantHistoryRequest } from "./plantHistory";
import type { PoolAssignmentService } from "./poolAssignment";
import type { ContainerPoolConfiguration, MiningGroupPoolSettings } from "./poolConfiguration";
import type { PoolHistoryRequest, PoolHistoryResult, PoolRecordedShares } from "./poolHistory";
import type { PoolConfigurationStatisticsService } from "./poolStatistics";
import type {
  CommandCapabilities,
  CoolingMode,
  FanTelemetry,
  HardwareState,
  Measurement,
  MinerAdapterId,
  MinerError,
  MinerErrorObservations,
  MiningTarget,
  MiningTargetUpdate,
  NetworkInfoState,
  OperationalStatus,
  PoolInfo,
  SystemInfoData,
  TelemetrySnapshot,
  TelemetryState,
} from "@/protoOS/store/contract";
import type { AsicHardwareData } from "@/protoOS/store/types";
import type { PowerFeedView, PowerRecoveryCycleView } from "@/shared/components/PowerFeedCard";
import type {
  BoardEventPage,
  BoardEventQuery,
  RecoveryEvidenceRecord,
  RecoveryEvidenceSummary,
} from "@/shared/features/boardHistory/types";
import type {
  AuditEventPage,
  AuditEventQuery,
  ControllerLogQuery,
  ControllerLogSnapshot,
} from "@/shared/features/controllerLogs/types";
import type { PoolInfo as PoolFormInput } from "@/shared/types/pool";

export interface AdapterRequestOptions {
  headers?: Record<string, string>;
  signal?: AbortSignal | null;
}

export interface AdapterProbeMatch {
  deviceId?: string;
  product?: string;
  reportedVersion?: string;
}

export interface MiningScope {
  identifiers?: string[];
  modules?: Array<{ tank: number; module: number }>;
}

/** Hashboard commands that do not require prior isolation. */
export type HashboardAction = "start" | "stop" | "identify" | "stopIdentify" | "isolate" | "clearIsolation";
export interface HashboardActionResult {
  accepted: number;
  failures: Array<{ identifier: string; message: string }>;
}

export interface ModuleRunInRequest {
  taskId?: string;
  duration?: string;
  sampleInterval?: string;
  cooldownDuration?: string;
  boardPowerTargetWatts?: number;
  stopMiningOnFinish?: boolean;
}

export interface ModuleRunInResult {
  taskId?: string;
  moduleId?: string;
  status?: string;
  voltageLeaderMac?: string;
}

export interface ContainerSettings {
  supported: boolean;
  controls: Array<{ name: string; description?: string; enabled?: boolean }>;
  setpoints: Array<{ name: string; description?: string; value?: number; unit?: string; min?: number; max?: number }>;
  /**
   * Present only when the controller advertises the dedicated breaker command, which it can
   * do without ordinary plant controls. `closed` is PLC readback, unset when unknown.
   */
  mainCircuitBreaker?: { closed?: boolean };
  /**
   * What the controller advertises for plant alarms; true only when it says so. Mute can still be
   * narrowed by live health (`PlantTelemetry.alarmMuteSupported`).
   */
  alarmMute?: boolean;
  alarmReset?: boolean;
  /**
   * Present only when the controller advertises the dry-cooler fan reversal procedure. `status` is
   * PLC readback, unset when the controller sent none.
   */
  dryCoolerFanReversal?: { status?: DryCoolerFanReversalStatus };
}

/** The PLC-owned fan reversal procedure. `stopped` is reported before the first run and after an interrupted one. */
export type DryCoolerFanReversalState = "stopped" | "starting" | "inProgress" | "finished" | "unknown";
export interface DryCoolerFanReversalStatus {
  state: DryCoolerFanReversalState;
  /** The duration the controller retains for the next or current run. */
  durationMinutes?: number;
}

export interface DryCoolerFanReversalResult extends DryCoolerFanReversalStatus {
  /** Fleet cannot confirm delivery. A new controller reading cannot resolve the request. */
  recoveryRequired?: boolean;
}

/** A module's controller position and its canonical ID, which records the module ID the operator saw there. */
export interface ModulePowerFeedTarget {
  tank: number;
  module: number;
  moduleId: string;
}

/** One live read of the feed that supplies a module, with the mapping derived from the controller map. */
export interface ModulePowerFeedInspection extends PowerFeedView {
  observedAt: Date;
}

export interface SavedPoolSettings extends PoolFormInput {
  id: string;
  enabled: boolean;
}

interface MinerAdapterDefinitionBase<Match extends AdapterProbeMatch = AdapterProbeMatch> {
  id: MinerAdapterId;
  displayName: string;
  probe: {
    path: string;
    parseResponse(body: unknown): Match | undefined;
  };
}

export type MinerAdapterDefinition<Match extends AdapterProbeMatch = AdapterProbeMatch> =
  | (MinerAdapterDefinitionBase<Match> & {
      support: "supported";
      create(match: Match): MinerAdapter;
    })
  | (MinerAdapterDefinitionBase<Match> & {
      support: "probe-only";
    });

export type AdapterResolution =
  | { status: "probing"; adapterId: undefined; adapter: undefined }
  | { status: "ready"; adapterId: MinerAdapterId; adapter: MinerAdapter }
  | {
      status: "unsupported";
      adapterId: MinerAdapterId | undefined;
      adapter: undefined;
      match?: AdapterProbeMatch;
    }
  // A probe errored or the miner was unreachable, so identification is
  // inconclusive rather than a confirmed "unsupported miner". Recoverable: the
  // caller can re-probe. Distinct from "unsupported", which is terminal.
  | { status: "unreachable"; adapterId: undefined; adapter: undefined; reason?: "identity-refused" };

/** Access/refresh token pair returned by the miner auth endpoints. */
export interface AuthTokens {
  accessToken: string;
  refreshToken: string;
}

/** Which log stream to fetch from the miner. Mirrors the v1 logs source union. */
export type SystemLogSource = "os" | "pool_sw" | "miner_sw" | "miner_web_server";

/** Canonical system-logs payload, mirroring the v1 logs envelope. */
export interface SystemLogs {
  content?: string[];
  lines?: number;
  source?: string;
}

/** One ASIC's latest telemetry sample, in canonical units. */
export interface AsicTelemetrySample {
  asicId: string;
  hashrate?: Measurement;
  temperature?: Measurement;
  voltage?: Measurement;
  frequency?: Measurement;
  passRate?: Measurement;
}

/**
 * Normalized per-hashboard status: the ASIC identities/positions and their
 * latest telemetry, with all v1 field-name and unit knowledge already applied.
 */
export interface HashboardStatus {
  /** This board failed to refresh; other boards may still have fresh readings. */
  error?: string;
  serial: string;
  asicIds: string[];
  asics: AsicHardwareData[];
  asicTelemetry: AsicTelemetrySample[];
  /** The controller explicitly removed all chip positions. */
  layoutCleared?: boolean;
  /** When the controller took this sample, where it reports one. */
  observedAt?: string;
}

export type TelemetryLevel = "miner" | "hashboard" | "psu" | "asic";

export type TimeSeriesLevel =
  | { type: "miner"; fields: ("hashrate" | "temperature" | "power" | "efficiency")[] }
  | {
      type: "hashboard";
      fields: ("hashrate" | "temperature" | "inletTemp" | "outletTemp" | "power" | "efficiency")[];
      indexes?: number[];
    }
  | { type: "asic"; fields: ("hashrate" | "temperature")[]; indexes?: number[] }
  | {
      type: "psu";
      fields: (
        | "outputVoltage"
        | "outputCurrent"
        | "outputPower"
        | "inputVoltage"
        | "inputCurrent"
        | "inputPower"
        | "hotspotTemp"
        | "ambientTemp"
        | "averageTemp"
      )[];
      indexes?: number[];
    };

export interface TimeSeriesQuery {
  startTime: string;
  duration?: string;
  endTime?: string;
  interval?: string;
  levels: TimeSeriesLevel[];
  aggregation?: "mean" | "avg" | "min" | "max" | "last" | "sum" | "count";
}

export interface MinerAdapter {
  /** Device-level commands the API runs. Callers do not offer a command that this marks "unsupported". */
  readonly commands: CommandCapabilities;
  /** CT1 commissioning through a direct controller connection. */
  feedMapping?: FeedMapping;
  performanceTests?: PerformanceTests;
  hashboardFirmware?: HashboardFirmware;
  /** Controller software update. Only on a direct CT1 connection. */
  controllerUpdate?: ControllerUpdate;
  /**
   * Merge this adapter's own request decoration (auth headers, actor
   * attribution, …) into `params`. Each generation owns what its firmware
   * needs: MDK v1 adds `Authorization: Bearer <token>`; the CT1 MDK v2 API is
   * unauthenticated on-LAN and adds only an `X-Frigate-Actor` attribution
   * header. Adapters apply this to their own requests, so callers pass plain
   * options and never build auth headers themselves. Caller-supplied headers
   * take precedence over the adapter's defaults.
   */
  decorate(params?: AdapterRequestOptions): AdapterRequestOptions;
  getSystemInfo(params?: AdapterRequestOptions): Promise<SystemInfoData>;
  getNetworkInfo(params?: AdapterRequestOptions): Promise<Pick<NetworkInfoState, "interfaces">>;
  getSystemStatus(params?: AdapterRequestOptions): Promise<{
    onboarded?: boolean;
    passwordSet?: boolean;
  }>;
  /** Controller identities, roles, reachability and HA observations. Single-controller adapters omit this capability. */
  getControllerDiagnostics?(params?: AdapterRequestOptions): Promise<ControllerDiagnosticsResult>;
  getSystemTag(params?: AdapterRequestOptions): Promise<string>;
  setSystemTag(value: string, params?: AdapterRequestOptions): Promise<void>;
  /** Current controller epoch in milliseconds, or NaN until calibrated. */
  telemetryNow?(): number;
  checkTelemetryClock?(params?: AdapterRequestOptions): Promise<void>;
  resumeTelemetryClock?(params?: AdapterRequestOptions): Promise<void>;
  getMiningStatus(params?: AdapterRequestOptions): Promise<OperationalStatus>;
  getErrorObservations?(params?: AdapterRequestOptions): Promise<MinerErrorObservations>;
  getErrors(params?: AdapterRequestOptions): Promise<MinerError[]>;
  getPools(params?: AdapterRequestOptions): Promise<PoolInfo[]>;
  getPoolHistory?(request: PoolHistoryRequest, params?: AdapterRequestOptions): Promise<PoolHistoryResult>;
  getPoolRecordedShares?(params?: AdapterRequestOptions): Promise<PoolRecordedShares>;
  getPoolSettings?(params?: AdapterRequestOptions): Promise<SavedPoolSettings[]>;
  poolAssignment?: PoolAssignmentService;
  poolStatistics?: PoolConfigurationStatisticsService;
  getContainerPoolConfiguration?(params?: AdapterRequestOptions): Promise<ContainerPoolConfiguration>;
  getMiningGroupPoolSettings?(
    groupId: string,
    revision: string,
    params?: AdapterRequestOptions,
  ): Promise<MiningGroupPoolSettings[]>;
  savePoolSettings?(pool: PoolFormInput, id?: string, params?: AdapterRequestOptions): Promise<void>;
  deletePoolSettings?(id: string, params?: AdapterRequestOptions): Promise<void>;
  reorderPoolSettings?(ids: string[], params?: AdapterRequestOptions): Promise<void>;
  getContainerSettings?(params?: AdapterRequestOptions): Promise<ContainerSettings>;
  getMiningTarget(params?: AdapterRequestOptions): Promise<MiningTarget>;
  updateMiningTarget(update: MiningTargetUpdate, params?: AdapterRequestOptions): Promise<MiningTarget>;
  setScopedPowerTarget?(
    scope: MiningScope,
    watts: number,
    pllAlgorithm?: string,
    params?: AdapterRequestOptions,
  ): Promise<void>;
  clearScopedPowerTarget?(scope: MiningScope, params?: AdapterRequestOptions): Promise<void>;
  /** Explicit board identities only; an empty target is never a container-wide command. */
  runHashboardAction?(
    action: HashboardAction,
    identifiers: string[],
    params?: AdapterRequestOptions,
  ): Promise<HashboardActionResult>;
  startScopedMining?(scope: MiningScope, params?: AdapterRequestOptions): Promise<void>;
  stopScopedMining?(scope: MiningScope, params?: AdapterRequestOptions): Promise<void>;
  /** Durable fixed/automatic voltage settings for every module the controller knows. */
  listModuleVoltageSettings?(params?: AdapterRequestOptions): Promise<ModuleVoltageSetting[]>;
  /**
   * One call, never retried. `moduleId` must carry the controller-reported module identity. Failures carry
   * `writeOutcome`: "refused" when the controller rejected the request before saving, otherwise "unknown".
   */
  setModuleFixedVoltage?(
    moduleId: string,
    millivolts: number,
    params?: AdapterRequestOptions,
  ): Promise<ModuleVoltageWriteResult>;
  /** Restores automatic voltage tuning. Same failure contract as setModuleFixedVoltage. */
  clearModuleFixedVoltage?(moduleId: string, params?: AdapterRequestOptions): Promise<ModuleVoltageWriteResult>;
  setContainerControl?(name: string, enabled: boolean, params?: AdapterRequestOptions): Promise<void>;
  /** Switches one container power feed (a PDU outlet). Idempotent: it sets a target state. */
  setPowerFeedState?(powerFeedId: string, enabled: boolean, params?: AdapterRequestOptions): Promise<void>;
  /** The outlet recovery cycle the controller is running, or null when there is none. */
  getActivePowerRecoveryCycle?(params?: AdapterRequestOptions): Promise<PowerRecoveryCycleView | null>;
  setContainerSetpoint?(name: string, value: number, params?: AdapterRequestOptions): Promise<void>;
  /** Resolves only when controller readback matches the requested state. */
  setMainCircuitBreakerState?(closed: boolean, params?: AdapterRequestOptions): Promise<void>;
  /** Reads records in controller order. */
  getPlantHistory?(request: PlantHistoryRequest, params?: AdapterRequestOptions): Promise<PlantHistoryPage>;
  /**
   * One call, never retried. Resolves when the controller accepted the command, which carries no
   * readback: confirm from a later plant observation.
   */
  muteContainerAlarm?(params?: AdapterRequestOptions): Promise<void>;
  resetContainerAlarm?(params?: AdapterRequestOptions): Promise<void>;
  /**
   * One call, never retried. The controller retains the whole-minute duration (3-10), starts the
   * PLC-owned procedure and resolves with its terminal state, so this can take up to about 12
   * minutes. A refusal rejects with `writeOutcome: "refused"`; any other failure is `"unknown"`.
   */
  runDryCoolerFanReversal?(
    durationMinutes: number,
    params?: AdapterRequestOptions,
  ): Promise<DryCoolerFanReversalResult>;
  /** Reads the module's feed on request; it never polls. Rejects only when the controller map cannot be read. */
  getModulePowerFeed?(
    target: ModulePowerFeedTarget,
    params?: AdapterRequestOptions,
  ): Promise<ModulePowerFeedInspection>;
  startModuleRunIn?(
    moduleId: string,
    request: ModuleRunInRequest,
    params?: AdapterRequestOptions,
  ): Promise<ModuleRunInResult>;
  getHardware(
    context: { deviceId: string; profile: "r2" | "ct1" | "unknown" },
    params?: AdapterRequestOptions,
  ): Promise<{ hardware: HardwareState; telemetry: TelemetryState }>;
  getHashboardStatus(serials: string[], params?: AdapterRequestOptions): Promise<HashboardStatus[]>;
  /** Latest retained health observation time in milliseconds for one CT1 board by MAC. */
  getBoardLastOnline?(mac: string, params?: AdapterRequestOptions): Promise<number | undefined>;
  /**
   * Live ASIC readings for one hashboard, one status per controller frame, until `params.signal` aborts.
   * Adapters without a per-board stream omit this capability; callers poll getHashboardStatus instead.
   */
  streamHashboardStatus?(serial: string, params?: AdapterRequestOptions): AsyncIterable<HashboardStatus>;
  /**
   * Past events for one CT1 hashboard (by MAC) in a [start, end) window, oldest first. Current isolation is not history
   * and is left out. Adapters without board event history omit this and the two evidence reads.
   */
  getBoardEvents?(identifier: string, query: BoardEventQuery, params?: AdapterRequestOptions): Promise<BoardEventPage>;
  /** Retained recovery evidence snapshots for one CT1 hashboard (by MAC), newest first. */
  listRecoveryEvidence?(identifier: string, params?: AdapterRequestOptions): Promise<RecoveryEvidenceSummary[]>;
  getRecoveryEvidence?(evidenceId: string, params?: AdapterRequestOptions): Promise<RecoveryEvidenceRecord>;
  login(password: string, params?: AdapterRequestOptions): Promise<AuthTokens>;
  refreshAccessToken(refreshToken: string, params?: AdapterRequestOptions): Promise<{ accessToken: string }>;
  getSystemLogs(
    query: { lines: number; source?: SystemLogSource },
    params?: AdapterRequestOptions,
  ): Promise<SystemLogs | undefined>;
  /** Bounded controller log tail. Adapters without structured controller logs omit this capability. */
  getControllerLogs?(query: ControllerLogQuery, params?: AdapterRequestOptions): Promise<ControllerLogSnapshot>;
  /** Controller audit trail, newest first. Adapters without one omit this capability. */
  listAuditEvents?(query: AuditEventQuery, params?: AdapterRequestOptions): Promise<AuditEventPage>;
  getCurrentTelemetry(levels?: TelemetryLevel[], params?: AdapterRequestOptions): Promise<TelemetrySnapshot>;
  getTimeSeries(request: TimeSeriesQuery, params?: AdapterRequestOptions): Promise<TelemetryState>;
  /** Container and plant histories without per-hashboard requests. Unsupported adapters omit this capability. */
  getContainerHistory?(
    request: ContainerHistoryRequest,
    params?: AdapterRequestOptions,
  ): Promise<ContainerHistoryResult>;
  getCoolingStatus(params?: AdapterRequestOptions): Promise<{ mode: CoolingMode; fans: FanTelemetry[] }>;
  setCoolingMode(mode: CoolingMode, params?: AdapterRequestOptions): Promise<void>;

  // Commands. Payloads are generation-agnostic except where noted: pools take the
  // shared PoolInfo form shape (the adapter maps it to its wire format), locate and
  // setPassword take plain options, and start/stop/reboot are parameterless.
  // changePassword still forwards the v1 request body — a trivial two-field
  // payload not worth its own canonical type today.
  startMining(params?: AdapterRequestOptions): Promise<void>;
  stopMining(params?: AdapterRequestOptions): Promise<void>;
  rebootSystem(params?: AdapterRequestOptions): Promise<void>;
  startFirmwareUpdate(params?: AdapterRequestOptions): Promise<void>;
  checkForFirmwareUpdate(params?: AdapterRequestOptions): Promise<void>;
  /** Upload a local image and start installation. Unsupported adapters omit this capability. */
  uploadFirmware?(file: File, params?: AdapterRequestOptions): Promise<void>;
  locateSystem(options: { enable?: boolean; ledOnTime?: number }, params?: AdapterRequestOptions): Promise<void>;
  createPools(pools: PoolFormInput[], params?: AdapterRequestOptions): Promise<void>;
  editPool(poolId: number, pool: PoolFormInput, params?: AdapterRequestOptions): Promise<void>;
  testPoolConnection(pool: PoolFormInput, params?: AdapterRequestOptions): Promise<void>;
  setPassword(password: string, params?: AdapterRequestOptions): Promise<void>;
  changePassword(request: ChangePasswordRequest, params?: AdapterRequestOptions): Promise<void>;
}
