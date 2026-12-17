import type { AdapterRequestOptions, HashboardStatus, MinerAdapter, TelemetryLevel } from "../types";
import { toFleetHashboardStatus } from "./ct1/asicReadings";
import {
  boardIdentity,
  FLEET_CT1_COMMANDS,
  fleetCt1Ids,
  toFleetCt1Errors,
  toFleetCt1Hardware,
  toFleetCt1OperationalStatus,
  toFleetCt1SystemInfo,
} from "./ct1/normalize";
import type { FleetCt1ModuleView, FleetSource } from "./source";
import type { CoolingMode, MiningTarget, TelemetrySnapshot } from "@/protoOS/store/contract";
import { createEmptyTelemetryState } from "@/protoOS/store/utils/createEmptyTelemetryState";

// Several pollers read one view; they share a request and its result for this long.
const SHARED_READ_MS = 2_000;

const unsupported = (capability: string): never => {
  throw new Error(`${capability} is not supported by the Fleet API`);
};

/**
 * A read-only adapter over a Fleet API. The host supplies a source that applies the viewer's scope
 * (for example one client-held CT1 module), so ProtoOS shows only what the host lets it read. It has
 * no device transport and runs no command.
 */
export class FleetAdapter implements MinerAdapter {
  readonly commands = FLEET_CT1_COMMANDS;
  private pending?: Promise<FleetCt1ModuleView>;
  private latest?: { view: FleetCt1ModuleView; atMs: number };

  private constructor(private readonly source: FleetSource) {}

  static fromSource(source: FleetSource) {
    return new FleetAdapter(source);
  }

  private read(params: AdapterRequestOptions = {}): Promise<FleetCt1ModuleView> {
    if (this.latest && Date.now() - this.latest.atMs < SHARED_READ_MS) return Promise.resolve(this.latest.view);
    // A shared request must not end when one caller aborts, so it runs without the caller's signal.
    this.pending ??= this.source
      .getModuleView()
      .then((view) => {
        this.latest = { view, atMs: Date.now() };
        return view;
      })
      .finally(() => {
        this.pending = undefined;
      });
    const signal = params.signal;
    if (!signal) return this.pending;
    return new Promise((resolve, reject) => {
      if (signal.aborted) return reject(signal.reason);
      const abort = () => reject(signal.reason);
      signal.addEventListener("abort", abort, { once: true });
      this.pending!.then(resolve, reject).finally(() => signal.removeEventListener("abort", abort));
    });
  }

  decorate(params: AdapterRequestOptions = {}) {
    return params;
  }

  async getSystemInfo(params?: AdapterRequestOptions) {
    return toFleetCt1SystemInfo(await this.read(params));
  }

  async getNetworkInfo() {
    return { interfaces: new Map() };
  }

  async getSystemStatus() {
    // The host authenticates the viewer, so the device lifecycle gates do not apply.
    return { onboarded: true, passwordSet: true };
  }

  async getSystemTag(params?: AdapterRequestOptions) {
    return (await this.read(params)).name;
  }

  async setSystemTag() {
    unsupported("System tags");
  }

  async getMiningStatus(params?: AdapterRequestOptions) {
    return toFleetCt1OperationalStatus(await this.read(params));
  }

  async getErrors(params?: AdapterRequestOptions) {
    return toFleetCt1Errors(await this.read(params));
  }

  async getPools() {
    return [];
  }

  async getMiningTarget(params?: AdapterRequestOptions): Promise<MiningTarget> {
    const { moduleId } = fleetCt1Ids(await this.read(params));
    return { moduleId, resource: { status: "unsupported" } };
  }

  async updateMiningTarget(): Promise<MiningTarget> {
    return unsupported("Power targets");
  }

  async getHardware(_context: unknown, params?: AdapterRequestOptions) {
    return toFleetCt1Hardware(await this.read(params));
  }

  async getHashboardStatus(identifiers: string[], params: AdapterRequestOptions = {}): Promise<HashboardStatus[]> {
    if (!this.source.getBoardReadings || identifiers.length === 0) return [];
    const view = await this.read(params);
    params.signal?.throwIfAborted();
    const keys = identifiers.map((identifier) => {
      const board = view.slots
        .map((slot) => slot.board)
        .find((board) => board && boardIdentity(board)?.value === identifier);
      if (!board) throw new Error("The board is unavailable in this module.");
      return board.boardKey;
    });
    const snapshots = await this.source.getBoardReadings(keys, params.signal);
    params.signal?.throwIfAborted();
    return snapshots.map((snapshot, index) =>
      "error" in snapshot
        ? { serial: identifiers[index], error: snapshot.error, asicIds: [], asics: [], asicTelemetry: [] }
        : toFleetHashboardStatus(identifiers[index], snapshot),
    );
  }

  async login() {
    return unsupported("Password login");
  }

  async refreshAccessToken() {
    return unsupported("Bearer-token refresh");
  }

  async getSystemLogs() {
    return unsupported("System logs");
  }

  async getCurrentTelemetry(_levels?: TelemetryLevel[], params?: AdapterRequestOptions): Promise<TelemetrySnapshot> {
    return toFleetCt1Hardware(await this.read(params)).telemetry;
  }

  async getTimeSeries() {
    return createEmptyTelemetryState();
  }

  async getCoolingStatus() {
    return { mode: "unknown" as CoolingMode, fans: [] };
  }

  async setCoolingMode() {
    unsupported("Cooling control");
  }

  async startMining() {
    unsupported("Mining control");
  }

  async stopMining() {
    unsupported("Mining control");
  }

  async rebootSystem() {
    unsupported("System reboot");
  }

  async startFirmwareUpdate() {
    unsupported("Firmware updates");
  }

  async checkForFirmwareUpdate() {
    unsupported("Firmware updates");
  }

  async locateSystem() {
    unsupported("Locate");
  }

  async createPools() {
    unsupported("Pool editing");
  }

  async editPool() {
    unsupported("Pool editing");
  }

  async testPoolConnection() {
    unsupported("Pool connection tests");
  }

  async setPassword() {
    unsupported("Password management");
  }

  async changePassword() {
    unsupported("Password management");
  }
}
