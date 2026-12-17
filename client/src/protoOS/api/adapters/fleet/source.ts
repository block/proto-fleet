// Port types between the Fleet adapter and its host. Plain data only: ProtoOS
// cannot import Fleet's generated types, so the host maps its API to these.

export type FleetIssueComponent = "hashboard" | "psu" | "module";

/** A current issue. `severity` is fault, warning, or observation. */
export interface FleetModuleIssue {
  component: FleetIssueComponent;
  cause: string;
  severity: string;
  observedAtMs?: number;
}

export interface FleetCt1Board {
  /** Opaque host identity used to read a snapshot; independent of MAC and serial. */
  boardKey: string;
  macAddress?: string;
  serial?: string;
  /** Fleet board state: active, inactive, offline, error, updating, or unknown. */
  state: string;
  firmwareVersion?: string;
  hashrateHs?: number;
  temperatureC?: number;
  powerW?: number;
  observedAtMs?: number;
  issues: FleetModuleIssue[];
}

export interface FleetCt1Slot {
  position: number;
  occupancy: "occupied" | "empty" | "unknown";
  /** Absent when the position has no board that the viewer can see. */
  board?: FleetCt1Board;
}

/** The module-owned PSU. Each reading group has the time of its source sample. */
export interface FleetCt1Psu {
  serial?: string;
  vendor?: string;
  model?: string;
  firmwareVersion?: string;
  inputVoltageV?: number;
  inputPowerW?: number;
  outputVoltageV?: number;
  outputPowerW?: number;
  inletTemperatureC?: number;
  srHeatsinkTemperatureC?: number;
  pfcHeatsinkTemperatureC?: number;
  electricalObservedAtMs?: number;
  thermalObservedAtMs?: number;
}

export interface FleetCt1ModuleView {
  /** Stable host identity of the module. ProtoOS entity ids derive from it. */
  moduleKey: string;
  name: string;
  containerName?: string;
  /** Controller tank and module slots. */
  tankPosition: number;
  modulePosition: number;
  /** Fleet module state, with the same values as a board state. */
  state: string;
  hashrateHs?: number;
  powerW?: number;
  temperatureC?: number;
  efficiencyJTh?: number;
  observedAtMs?: number;
  slots: FleetCt1Slot[];
  psu?: FleetCt1Psu;
  /** Current PSU and module issues. Board issues are on each board. */
  issues: FleetModuleIssue[];
}

/** One CT1 module, read through a Fleet API that applies the viewer's scope. */
export interface FleetCt1ModuleSource {
  product: "ct1";
  scope: "module";
  getModuleView(signal?: AbortSignal | null): Promise<FleetCt1ModuleView>;
  /** Returns snapshots or board errors in boardKeys order, sharing one installation lookup per call. */
  getBoardReadings?(
    boardKeys: string[],
    signal?: AbortSignal | null,
  ): Promise<(FleetBoardASICFrame | { error: string })[]>;
}

// Add other products and scopes (for example an R2 rig) to this union.
export type FleetSource = FleetCt1ModuleSource;

/** Live readings from one authorized board; values use the named units. */
export interface FleetBoardASICFrame {
  /** Explicit withdrawal, distinct from an empty response with no layout. */
  layoutCleared?: boolean;
  observedAt?: string;
  asicsPerStack: number;
  asics: {
    index: number;
    temperatureC: number;
    hashrateGhs: number;
    voltageV: number;
    frequencyMhz: number;
    passRatePercent: number;
    position?: { stackId: number; stackIndex: number; x: number; y: number };
  }[];
}
