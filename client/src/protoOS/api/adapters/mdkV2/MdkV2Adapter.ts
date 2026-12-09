import { Code, createClient } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { ALARM_MUTE_OUTCOME_UNKNOWN, ALARM_RESET_OUTCOME_UNKNOWN } from "../alarmMessages";
import { BREAKER_OUTCOME_UNKNOWN } from "../breakerMessages";
import type { ContainerHistoryRequest } from "../containerHistory";
import {
  FAN_REVERSAL_MAX_MINUTES,
  FAN_REVERSAL_MIN_MINUTES,
  FAN_REVERSAL_OUTCOME_UNKNOWN,
} from "../fanReversalMessages";
import { type PerformanceTestTarget, uniquePerformanceSerial } from "../performanceTests";
import type { PlantHistoryPage, PlantHistoryRequest } from "../plantHistory";
import type { PoolAssignmentService } from "../poolAssignment";
import type { PoolHistoryRequest } from "../poolHistory";
import type { PoolConfigurationStatisticsService } from "../poolStatistics";
import type {
  AdapterProbeMatch,
  AdapterRequestOptions,
  ContainerSettings,
  HashboardAction,
  HashboardActionResult,
  HashboardStatus,
  MinerAdapter,
  MiningScope,
  ModulePowerFeedTarget,
  ModuleRunInRequest,
  SystemLogs,
  SystemLogSource,
  TelemetryLevel,
  TimeSeriesQuery,
} from "../types";
import { mapWithConcurrency } from "../utils/async";
import { parseIsoDurationMs } from "../utils/time";
import { getRecoveryEvidence, listRecoveryEvidence, readBoardEvents } from "./boardHistory";
import { createMdkV2Client, type MdkV2Client } from "./connectClient";
import { queryContainerHistory } from "./containerHistory";
import { toCanonicalControllerDiagnostics } from "./controllerDiagnostics";
import { listControllerAuditEvents, readControllerLogs, withDeadline } from "./controllerRecords";
import { toFanReversalStatus } from "./fanReversal";
import { createFeedMapping } from "./feedMapping";
import { createHashboardFirmware } from "./firmware";
import { createFrigateServerUpdate, type ServerUpdateClient } from "./frigateServerUpdate";
import {
  Api,
  type TelemetryServiceQueryTimeSeriesParams,
  V2HashboardIdentifyLEDMode,
  V2PerformanceMode,
  V2PlantWriteConfirmationState,
  V2PLLAlgorithm,
} from "./generated/generatedApi";
import { RunInService } from "./generated/proto/mdk/v2/runin_pb";
import { ServerUpdateService } from "./generated/proto/mdk/v2/server_update_pb";
import { followHashboardStatus } from "./hashboardStream";
import { modulePowerFeedInspection, recoveryCycle } from "./modulePowerFeed";
import { listModuleVoltageSettings, writeModuleVoltage } from "./moduleVoltage";
import {
  type ContainerSeriesField,
  CT1_COMMANDS,
  ct1ContainerId,
  ct1ReportedModuleId,
  ct1RunInModuleId,
  toCanonicalContainer,
  toCanonicalContainerFans,
  toCanonicalContainerTelemetry,
  toCanonicalContainerTimeSeries,
  toCanonicalHashboards,
  toCanonicalHashboardStatus,
  toCanonicalLifecycle,
  toCanonicalMiningTarget,
  toCanonicalNetworkInfo,
  toCanonicalOperationalStatus,
  toCanonicalPoolRecordedShares,
  toCanonicalPools,
  toCanonicalSystemInfo,
  toErrorObservations,
} from "./normalize";
import { createPerformanceTests } from "./performanceTests";
import { readPlantHistory } from "./plantHistory";
import { plantHistoryFetch } from "./plantHistoryErrors";
import { createPoolAssignment } from "./poolAssignment";
import {
  POOL_READ_TIMEOUT_MS,
  poolWriteError,
  readContainerPoolConfiguration,
  readMiningGroupPools,
  requireContainerPoolMode,
} from "./poolConfiguration";
import { queryPoolHistory } from "./poolHistory";
import { createPoolStatistics } from "./poolStatistics";
import { containerWriteError } from "./writeErrors";
import type { CoolingMode, MiningTarget, MiningTargetUpdate } from "@/protoOS/store/contract";
import { getHashboardId } from "@/protoOS/store/utils/entityIds";
import {
  ControllerClock,
  MAX_CLOCK_ROUND_TRIP_MS,
  sourceObservationTime,
} from "@/protoOS/store/utils/readingFreshness";
import { visibleMinerErrors } from "@/protoOS/store/utils/visibleMinerErrors";
import { isMacAddress, macKey } from "@/protoOS/utils/macAddress";
import type { PoolInfo } from "@/shared/types/pool";

type QueryTimeSeriesResponse = Awaited<ReturnType<MdkV2Client["telemetryServiceQueryTimeSeries"]>>["data"];
export type { MdkV2Client } from "./connectClient";

/** `connect` reaches Frigate's MDK v2 Connect gateway; `rest` reaches the `/api/v2` gateway. */
export type MdkV2Protocol = "connect" | "rest";

const ACTOR = "proto-os";
const DEFAULT_DEVICE_ID = "ct1";
const HASHBOARD_CONCURRENCY = 8;
const HASHBOARD_TIMESERIES_CACHE_MS = 5 * 60_000;
// Release a stalled resource read before the next system info poll.
const SYSTEM_INFO_TIMEOUT_MS = 30_000;
// A diagnostics poll that stalls past this is reported as unavailable, well
// before the 15-second role observations it would refresh go stale.
export const CONTROLLER_DIAGNOSTICS_TIMEOUT_MS = 8_000;
// Fleet's plugin gives the same reads ten seconds in all.
export const POWER_FEED_READ_TIMEOUT_MS = 10_000;
const BOARD_LAST_ONLINE_TIMEOUT_MS = 10_000;
const TEST_TARGET_READ_TIMEOUT_MS = 10_000;
const PLANT_HISTORY_READ_TIMEOUT_MS = 10_000;
const SERIES_METRICS: Record<ContainerSeriesField, TelemetryServiceQueryTimeSeriesParams["metric"]> = {
  hashrate: "TIME_SERIES_METRIC_HASHRATE",
  temperature: "TIME_SERIES_METRIC_TEMPERATURE",
  power: "TIME_SERIES_METRIC_POWER",
};

const bucketConfig = (
  interval: string | undefined,
): { size: TelemetryServiceQueryTimeSeriesParams["bucketSize"]; intervalMs: number } => {
  switch (parseIsoDurationMs(interval)) {
    case 60_000:
      return { size: "BUCKET_SIZE_1M", intervalMs: 60_000 };
    case 5 * 60_000:
      return { size: "BUCKET_SIZE_5M", intervalMs: 5 * 60_000 };
    case 15 * 60_000:
    case 30 * 60_000:
      return { size: "BUCKET_SIZE_15M", intervalMs: 15 * 60_000 };
    case 60 * 60_000:
      return { size: "BUCKET_SIZE_1H", intervalMs: 60 * 60_000 };
    case 24 * 60 * 60_000:
      return { size: "BUCKET_SIZE_1D", intervalMs: 24 * 60 * 60_000 };
    default:
      throw new Error(`Unsupported CT1 time-series interval: ${interval ?? "missing"}`);
  }
};

const unsupported = (capability: string): never => {
  throw new Error(`${capability} is not supported by the CT1 MDK v2 API`);
};

const seriesFields = (fields: readonly string[], level: string) => {
  const requested = new Set<ContainerSeriesField>();
  for (const field of fields) {
    if (field === "hashrate" || field === "temperature" || field === "power") {
      requested.add(field);
    } else if (field === "efficiency") {
      requested.add("hashrate");
      requested.add("power");
    } else {
      throw new Error(`Unsupported CT1 ${level} time-series field: ${field}`);
    }
  }
  return requested;
};

const breakerWriteError = (error: unknown) =>
  containerWriteError(error, "The breaker was not changed.", BREAKER_OUTCOME_UNKNOWN);

const ALARM_WRITES = {
  mute: { unchanged: "The alarm state was not changed.", outcomeUnknown: ALARM_MUTE_OUTCOME_UNKNOWN },
  reset: { unchanged: "The alarm state was not changed.", outcomeUnknown: ALARM_RESET_OUTCOME_UNKNOWN },
} as const;

const fanReversalWriteError = (error: unknown) =>
  containerWriteError(error, "The fan reversal did not start.", FAN_REVERSAL_OUTCOME_UNKNOWN);

const toWireDeviceId = (value: string) => (value.startsWith("device:") ? value.slice("device:".length) : value);

const toWirePerformanceMode = (value: MiningTargetUpdate["performanceMode"]) =>
  value === "maximumHashrate"
    ? V2PerformanceMode.PERFORMANCE_MODE_MAXIMUM_HASHRATE
    : value === "efficiency"
      ? V2PerformanceMode.PERFORMANCE_MODE_EFFICIENCY
      : undefined;

const toWirePllAlgorithm = (value: string | undefined): V2PLLAlgorithm | undefined => {
  if (value === undefined) return undefined;
  const algorithm = value as V2PLLAlgorithm;
  if (Object.values(V2PLLAlgorithm).includes(algorithm)) return algorithm;
  throw new Error(`Unknown CT1 PLL algorithm: ${value}`);
};

export class MdkV2Adapter implements MinerAdapter {
  readonly commands = CT1_COMMANDS;
  private readonly clock = new ControllerClock();
  private clockRefresh?: {
    controller: AbortController;
    promise: Promise<void>;
    waiters: number;
  };

  telemetryNow = () => this.clock.now();

  async checkTelemetryClock(params: AdapterRequestOptions = {}) {
    params.signal?.throwIfAborted();
    if (this.clock.checkForDiscontinuity("timer")) await this.revalidateTelemetryClock(params, true);
  }

  async resumeTelemetryClock(params: AdapterRequestOptions = {}) {
    params.signal?.throwIfAborted();
    const gap = this.clock.checkForDiscontinuity("resume");
    if (!Number.isFinite(this.telemetryNow())) await this.revalidateTelemetryClock(params, gap);
  }

  readonly hashboardFirmware;
  readonly performanceTests?: MinerAdapter["performanceTests"];
  readonly feedMapping?: MinerAdapter["feedMapping"];
  readonly frigateServerUpdate?: MinerAdapter["frigateServerUpdate"];
  readonly getControllerLogs?: MinerAdapter["getControllerLogs"];
  readonly listAuditEvents?: MinerAdapter["listAuditEvents"];
  readonly streamHashboardStatus?: MinerAdapter["streamHashboardStatus"];
  readonly getBoardEvents?: MinerAdapter["getBoardEvents"];
  readonly listRecoveryEvidence?: MinerAdapter["listRecoveryEvidence"];
  readonly getRecoveryEvidence?: MinerAdapter["getRecoveryEvidence"];
  readonly setPowerFeedState?: MinerAdapter["setPowerFeedState"];
  readonly getActivePowerRecoveryCycle?: MinerAdapter["getActivePowerRecoveryCycle"];
  private deviceId: string | undefined;
  readonly poolAssignment?: PoolAssignmentService;
  readonly poolStatistics?: PoolConfigurationStatisticsService;
  private readonly hashboardTimeSeriesCache = new Map<string, { expiresAtMs: number; data: QueryTimeSeriesResponse }>();

  /**
   * `serverUpdate` is Frigate's ServerUpdateService, which has no REST routes. Only a Connect transport provides it, so
   * Fleet-hosted views, which use the REST client through Fleet's miner proxy, never offer local software updates.
   */
  constructor(
    private readonly client: MdkV2Client,
    match: AdapterProbeMatch = {},
    serverUpdate?: ServerUpdateClient,
    directConnection = false,
    runIn?: Parameters<typeof createPerformanceTests>[0],
  ) {
    this.deviceId = match.deviceId;
    const mapping = client.feedMappingClient?.();
    if (mapping)
      this.feedMapping = createFeedMapping(
        mapping,
        (params) => client.hashboardServiceGetContainerMap(params),
        (params) => this.decorate(params),
      );
    if (directConnection) {
      if (runIn)
        this.performanceTests = createPerformanceTests(
          runIn,
          (p) => this.decorate(p),
          (target) => this.verifyPerformanceTarget(target),
        );
      this.poolAssignment = createPoolAssignment(client, (params) => this.decorate(params));
      this.poolStatistics = createPoolStatistics(client, (params) => this.decorate(params));
    }
    this.hashboardFirmware = createHashboardFirmware(client, (params) => this.decorate(params));
    if (serverUpdate)
      this.frigateServerUpdate = createFrigateServerUpdate(serverUpdate, (params) => this.decorate(params));
    // Only the Connect client can bound the following log stream. The REST
    // client is generated with ListAuditEvents too, but its one caller, Fleet's
    // miner proxy, forwards neither route, so both reads follow the log reader.
    const { systemServiceReadLogTail: readLogTail, systemServiceListAuditEvents: listAuditEvents } = client;
    if (readLogTail && listAuditEvents) {
      this.getControllerLogs = (query, params) =>
        readControllerLogs(readLogTail, client.systemServiceGetSystemStatus, query, this.decorate(params));
      this.listAuditEvents = (query, params) =>
        listControllerAuditEvents(listAuditEvents, query, this.decorate(params));
    }
    const { telemetryServiceFollowAsicHealth: followAsicHealth } = client;
    if (followAsicHealth) {
      this.streamHashboardStatus = (identifier, params) =>
        followHashboardStatus(followAsicHealth, identifier, this.decorate(params));
    }
    // Outlet switches are Connect-only too. The REST client is generated with
    // the feed write and the recovery read, but Fleet's miner proxy forwards
    // neither route, so a Fleet-hosted view must not offer the switches.
    if (followAsicHealth) {
      this.setPowerFeedState = async (powerFeedId, enabled, params = {}) => {
        await client.powerServiceSetPowerFeedState({ powerFeedId }, { disabled: !enabled }, this.decorate(params));
      };
      // Firmware without the recovery read has no recovery cycles to wait for.
      // Any other failure is thrown, so the caller cannot take it for "no cycle".
      this.getActivePowerRecoveryCycle = async (params = {}) => {
        try {
          const { data } = await client.powerServiceGetActivePowerRecoveryCycle(this.decorate(params));
          return recoveryCycle(data);
        } catch (error) {
          if ((error as { error?: { code?: number } })?.error?.code === Code.Unimplemented) return null;
          throw error;
        }
      };
    }
    // Board history is Connect-only as well. The REST client is generated with
    // these reads, but Fleet's miner proxy forwards none of their routes, so
    // they follow the Connect-only ASIC stream.
    const {
      hashboardServiceGetHashboardEvents: getEvents,
      hashboardServiceListRecoveryEvidence: listEvidence,
      hashboardServiceGetRecoveryEvidence: getEvidence,
    } = client;
    if (followAsicHealth && getEvents && listEvidence && getEvidence) {
      this.getBoardEvents = (identifier, query, params) =>
        readBoardEvents(getEvents, identifier, query, this.decorate(params));
      this.listRecoveryEvidence = (identifier, params) =>
        listRecoveryEvidence(listEvidence, identifier, this.decorate(params));
      this.getRecoveryEvidence = (evidenceId, params) =>
        getRecoveryEvidence(getEvidence, evidenceId, this.decorate(params));
    }
  }

  /**
   * Build an adapter that owns its transport: constructs the generated MDK v2
   * client for `baseUrl`. The provider resolves miners through this factory so
   * no generated v2 runtime leaks into MinerHostingContext; tests construct the
   * class directly with a mock client.
   */
  static fromConfig(config: { baseUrl: string; protocol: MdkV2Protocol }, match: AdapterProbeMatch = {}): MdkV2Adapter {
    const { baseUrl } = config;
    // Only history reads need to distinguish a missing HTTP route from an RPC error.
    if (config.protocol === "rest") {
      const { api } = new Api({ baseUrl });
      const { telemetryServiceListContainerPlantAlarmEpisodes, telemetryServiceListContainerPlantEvents } = new Api({
        baseUrl,
        customFetch: plantHistoryFetch("rest"),
      }).api;
      return new MdkV2Adapter(
        { ...api, telemetryServiceListContainerPlantAlarmEpisodes, telemetryServiceListContainerPlantEvents },
        match,
      );
    }
    const options = { baseUrl, useBinaryFormat: true };
    const transport = createConnectTransport(options);
    const history = createConnectTransport({ ...options, fetch: plantHistoryFetch("connect") });
    return new MdkV2Adapter(
      createMdkV2Client(transport, history),
      match,
      createClient(ServerUpdateService, transport),
      true,
      createClient(RunInService, transport),
    );
  }

  private containerDeviceId(context?: { deviceId: string }) {
    if (context) this.deviceId ??= toWireDeviceId(context.deviceId);
    return this.deviceId ?? DEFAULT_DEVICE_ID;
  }

  private async verifyPerformanceTarget({ mac, serial }: PerformanceTestTarget) {
    const { data } = await withDeadline(this.decorate(), TEST_TARGET_READ_TIMEOUT_MS, (options) =>
      this.client.hashboardServiceGetContainerMap(options),
    );
    const boards = (data.containerMap?.tanks ?? []).flatMap((tank) =>
      (tank.modules ?? []).flatMap((module) =>
        (module.slots ?? []).filter((slot) => slot.occupied !== false).map((slot) => slot.hashboard),
      ),
    );
    if (!serial.trim() || uniquePerformanceSerial(mac, boards)?.toLowerCase() !== serial.trim().toLowerCase())
      throw new Error(
        "The controller could not confirm the selected hashboard. Check its serial number before starting the test.",
      );
  }

  private removeExpiredHashboardTimeSeriesCacheEntries(nowMs: number) {
    for (const [key, entry] of this.hashboardTimeSeriesCache.entries()) {
      if (entry.expiresAtMs <= nowMs) this.hashboardTimeSeriesCache.delete(key);
    }
  }

  decorate(params: AdapterRequestOptions = {}): AdapterRequestOptions {
    return { ...params, headers: { "X-Frigate-Actor": ACTOR, ...params.headers } };
  }

  async getSystemInfo(params: AdapterRequestOptions = {}) {
    const { data: wire } = await withDeadline(this.decorate(params), SYSTEM_INFO_TIMEOUT_MS, (options) =>
      this.client.systemServiceGetSystemInfo(options),
    );
    this.deviceId = wire.info?.id ?? this.deviceId;
    return toCanonicalSystemInfo(wire);
  }

  async getNetworkInfo(params: AdapterRequestOptions = {}) {
    const response = await this.client.systemServiceGetSystemInfo(this.decorate(params));
    return toCanonicalNetworkInfo(response.data);
  }

  async getSystemStatus(params: AdapterRequestOptions = {}) {
    const response = await this.client.systemServiceGetSystemStatus(this.decorate(params));
    return toCanonicalLifecycle(response.data);
  }

  async getControllerDiagnostics(params: AdapterRequestOptions = {}) {
    const decorated = this.decorate(params);
    // Each read has its own deadline, so one stalled source cannot hide the
    // other's answer or hold up the next poll.
    const [ha, status] = await Promise.allSettled([
      withDeadline(decorated, CONTROLLER_DIAGNOSTICS_TIMEOUT_MS, (options) =>
        this.client.systemServiceGetHaStatus(options).then(({ data }) => data),
      ),
      withDeadline(decorated, CONTROLLER_DIAGNOSTICS_TIMEOUT_MS, (options) =>
        this.client.systemServiceGetSystemStatus(options).then(({ data }) => data),
      ),
    ]);
    // With neither source there is nothing to diagnose; surface the failure.
    if (ha.status === "rejected" && status.status === "rejected") throw status.reason;
    return toCanonicalControllerDiagnostics(ha, status);
  }

  async getSystemTag(params: AdapterRequestOptions = {}) {
    const { data: wire } = await this.client.systemServiceGetSystemInfo(this.decorate(params));
    return wire.info?.hostname ?? wire.info?.id ?? "";
  }

  async setSystemTag() {
    unsupported("System tags");
  }

  private async readMiningStatus(params: AdapterRequestOptions) {
    const observation = this.clock.startObservation();
    const { data } = await this.client.miningServiceGetMiningStatus(params);
    if (!params.signal?.aborted) this.clock.observe(data.currentMeasurements?.evaluatedAt, observation);
    return data;
  }

  private async refreshTelemetryClock(params: AdapterRequestOptions) {
    // Regular mining-status polls will discover a firmware upgrade on this connection.
    if (this.clock.supportsEvaluationTime === false) return;
    await withDeadline(params, MAX_CLOCK_ROUND_TRIP_MS, (options) => this.readMiningStatus(options)).catch(
      () => undefined,
    );
  }

  private async revalidateTelemetryClock(params: AdapterRequestOptions, newGap: boolean) {
    const caller = params.signal;
    caller?.throwIfAborted();
    let refresh = this.clockRefresh;
    if (!refresh || refresh.controller.signal.aborted || newGap) {
      refresh?.controller.abort();
      const controller = new AbortController();
      const promise = this.refreshTelemetryClock(this.decorate({ ...params, signal: controller.signal })).finally(
        () => {
          if (this.clockRefresh?.controller === controller) this.clockRefresh = undefined;
        },
      );
      refresh = this.clockRefresh = { controller, promise, waiters: 0 };
    }

    // Each caller can stop waiting. Only the final caller can cancel the shared request.
    const { controller, promise } = refresh;
    refresh.waiters++;
    let onAbort: (() => void) | undefined;
    try {
      if (!caller) return await promise;
      await new Promise<void>((resolve, reject) => {
        onAbort = () => reject(caller.reason);
        if (caller.aborted) onAbort();
        else caller.addEventListener("abort", onAbort, { once: true });
        promise.then(resolve, reject);
      });
    } finally {
      if (onAbort) caller?.removeEventListener("abort", onAbort);
      refresh.waiters--;
      if (refresh.waiters === 0 && caller?.aborted) controller.abort(caller.reason);
    }
  }

  async getMiningStatus(params: AdapterRequestOptions = {}) {
    const wire = await this.readMiningStatus(this.decorate(params));
    return toCanonicalOperationalStatus(wire, ct1ContainerId(this.containerDeviceId()));
  }

  async getErrors(params: AdapterRequestOptions = {}) {
    const observations = await this.getErrorObservations(params);
    return visibleMinerErrors(observations, this.telemetryNow());
  }

  async getErrorObservations(params: AdapterRequestOptions = {}) {
    const decorated = this.decorate(params);
    // The shell rechecks retained thermal observations when this clock sample arrives.
    if (!Number.isFinite(this.telemetryNow())) {
      void this.revalidateTelemetryClock(params, false).catch((error: unknown) => {
        if (!params.signal?.aborted) console.error("Could not refresh the controller clock", error);
      });
    }
    const [map, health] = await Promise.all([
      this.client.hashboardServiceGetContainerMap(decorated),
      this.client.telemetryServiceGetContainerHealth({}, decorated).catch((error) => {
        // A mixed-version CT1 deployment may not expose plant health yet.
        // Preserve the existing board/PSU errors in that case.
        const status = (error as { status?: number })?.status;
        if (status === 404 || status === 405 || status === 501) return { data: {} };
        throw error;
      }),
    ]);
    return toErrorObservations(map.data, this.containerDeviceId(), health.data);
  }

  async getPools(params: AdapterRequestOptions = {}) {
    const decorated = this.decorate(params);
    const [pools, diagnostics] = await Promise.all([
      this.client.poolServiceListPools(decorated),
      this.client.poolServiceGetPoolDiagnostics({}, decorated),
    ]);
    return toCanonicalPools(pools.data, diagnostics.data);
  }

  async getPoolRecordedShares(params: AdapterRequestOptions = {}) {
    try {
      const { data } = await this.client.poolServiceGetPoolDiagnostics(
        { includeLastRecordedShares: true },
        this.decorate(params),
      );
      return toCanonicalPoolRecordedShares(data);
    } catch (error) {
      // Older Frigate versions reject the unknown query field at the REST
      // gateway. Keep the supplemental result absent during a rolling upgrade.
      const status = (error as { status?: number })?.status;
      if (status === 400 || status === 404 || status === 405 || status === 501) return {};
      throw error;
    }
  }

  getPlantHistory(request: PlantHistoryRequest, params: AdapterRequestOptions = {}): Promise<PlantHistoryPage> {
    return withDeadline(this.decorate(params), PLANT_HISTORY_READ_TIMEOUT_MS, (options) =>
      readPlantHistory(this.client, request, options),
    );
  }

  getPoolHistory(request: PoolHistoryRequest, params: AdapterRequestOptions = {}) {
    return withDeadline(this.decorate(params), POOL_READ_TIMEOUT_MS, (options) =>
      queryPoolHistory(this.client, request, options),
    );
  }

  async getPoolSettings(params: AdapterRequestOptions = {}) {
    const { data } = await withDeadline(this.decorate(params), POOL_READ_TIMEOUT_MS, (options) =>
      this.client.poolServiceListPools(options),
    );
    return (data.pools ?? [])
      .map((pool) => {
        if (!pool.id) throw new Error("Pool identity was not reported");
        return {
          id: pool.id,
          name: pool.name ?? "",
          url: pool.url ?? "",
          username: pool.username ?? "",
          password: "",
          priority: pool.priority ?? 0,
          enabled: pool.enabled ?? false,
        };
      })
      .sort((a, b) => a.priority - b.priority);
  }

  getContainerPoolConfiguration(params: AdapterRequestOptions = {}) {
    return readContainerPoolConfiguration(this.client, this.decorate(params));
  }

  getMiningGroupPoolSettings(groupId: string, revision: string, params: AdapterRequestOptions = {}) {
    return readMiningGroupPools(this.client, groupId, revision, this.decorate(params));
  }

  async savePoolSettings(pool: PoolInfo, id?: string, params: AdapterRequestOptions = {}) {
    await requireContainerPoolMode(this.client, this.decorate(params));
    const { name, url, username, password, priority } = pool;
    try {
      if (id) {
        await this.client.poolServiceUpdatePool(
          { poolId: id },
          { pool: { name, url, username }, password: password || undefined, updateMask: "name,url,username" },
          this.decorate(params),
        );
      } else {
        await this.client.poolServiceCreatePool(
          { pool: { name, url, username, priority, enabled: true }, password: password || undefined },
          this.decorate(params),
        );
      }
    } catch (error) {
      throw poolWriteError(error);
    }
  }

  async deletePoolSettings(id: string, params: AdapterRequestOptions = {}) {
    await requireContainerPoolMode(this.client, this.decorate(params));
    try {
      await this.client.poolServiceDeletePool({ id }, this.decorate(params));
    } catch (error) {
      throw poolWriteError(error);
    }
  }

  async reorderPoolSettings(ids: string[], params: AdapterRequestOptions = {}) {
    const modeRevision = await requireContainerPoolMode(this.client, this.decorate(params));
    const pools = await this.getPoolSettings(params);
    if (
      ids.length !== pools.length ||
      new Set(ids).size !== ids.length ||
      ids.some((id) => !pools.some((p) => p.id === id))
    ) {
      throw new Error("The pool configuration changed. Reload before reordering.");
    }
    const changed = ids
      .map((id, priority) => ({ id, priority }))
      .filter(({ id, priority }) => pools.find((pool) => pool.id === id)!.priority !== priority);
    // CT1 rejects duplicate priorities on each write. Park changed entries in
    // unused slots before assigning the final order; preserve credentials and
    // weighted/enabled settings through priority-only field masks.
    const temporaryStart = Math.max(ids.length, ...pools.map((pool) => pool.priority + 1));
    if (temporaryStart + changed.length > 2147483647) throw new Error("Pool priorities exceed the supported range");
    let savedPriorities = 0;
    const setPriority = async (id: string, priority: number) => {
      await requireContainerPoolMode(this.client, this.decorate(params), modeRevision);
      try {
        await this.client.poolServiceUpdatePool(
          { poolId: id },
          { pool: { priority }, updateMask: "priority" },
          this.decorate(params),
        );
      } catch (error) {
        throw poolWriteError(error);
      }
      savedPriorities++;
    };
    try {
      for (const [index, { id }] of changed.entries()) await setPriority(id, temporaryStart + index);
      for (const { id, priority } of changed) await setPriority(id, priority);
    } catch (error) {
      if (savedPriorities > 0) throw poolWriteError(error, savedPriorities);
      throw error;
    }
  }

  async getContainerSettings(params: AdapterRequestOptions = {}): Promise<ContainerSettings> {
    const { data } = await this.client.powerServiceGetContainerControls(this.decorate(params));
    return {
      supported: data.supported ?? false,
      controls: (data.controls ?? []).flatMap((control) => {
        if (!control.name) return [];
        return [
          {
            name: control.name,
            description: control.description,
            enabled: control.stateKnown ? (control.enabled ?? false) : undefined,
          },
        ];
      }),
      setpoints: (data.setpoints ?? []).flatMap((setting) => {
        if (!setting.name) return [];
        return [
          {
            name: setting.name,
            description: setting.description,
            value: setting.value,
            unit: setting.unit,
            min: setting.boundsKnown ? setting.min : undefined,
            max: setting.boundsKnown ? setting.max : undefined,
          },
        ];
      }),
      ...(data.mainCircuitBreakerSupported === true
        ? { mainCircuitBreaker: { closed: data.mainCircuitBreakerClosed } }
        : {}),
      alarmMute: data.alarmMuteSupported === true,
      alarmReset: data.alarmResetSupported === true,
      ...(data.dryCoolerFanReverseSupported === true
        ? { dryCoolerFanReversal: { status: toFanReversalStatus(data.dryCoolerFanReverse) } }
        : {}),
    };
  }

  private async containerState(deviceId: string, params: AdapterRequestOptions) {
    const decorated = this.decorate(params);
    const [map, status, telemetry] = await Promise.all([
      this.client.hashboardServiceGetContainerMap(decorated),
      this.readMiningStatus(decorated),
      this.client.telemetryServiceGetContainerHealth({}, decorated),
    ]);
    return toCanonicalContainer(map.data, status, telemetry.data, deviceId, this.telemetryNow());
  }

  async getMiningTarget(params: AdapterRequestOptions = {}): Promise<MiningTarget> {
    const response = await this.client.miningServiceGetTargetPower(this.decorate(params));
    return toCanonicalMiningTarget(response.data);
  }

  async updateMiningTarget(update: MiningTargetUpdate, params: AdapterRequestOptions = {}) {
    const valueWatts = update.valueWatts;
    if (valueWatts === undefined) throw new Error("A CT1 mining target requires a power value");
    await this.client.miningServiceSetTargetPower(
      {
        watts: valueWatts,
        performanceMode: toWirePerformanceMode(update.performanceMode),
        balanceBays: update.balanceBays,
        hashOnDisconnect: update.hashOnDisconnect,
      },
      this.decorate(params),
    );
    return this.getMiningTarget(params);
  }

  async setScopedPowerTarget(
    scope: MiningScope,
    watts: number,
    pllAlgorithm?: string,
    params: AdapterRequestOptions = {},
  ) {
    await this.client.miningServiceSetPowerTargetScoped(
      { scope, watts, pllAlgorithm: toWirePllAlgorithm(pllAlgorithm) },
      this.decorate(params),
    );
  }

  async clearScopedPowerTarget(scope: MiningScope, params: AdapterRequestOptions = {}) {
    await this.client.miningServiceClearPowerTargetScoped({ scope }, this.decorate(params));
  }

  async runHashboardAction(
    action: HashboardAction,
    identifiers: string[],
    params: AdapterRequestOptions = {},
  ): Promise<HashboardActionResult> {
    if (!identifiers.length || identifiers.some((id) => !id.trim())) throw new Error("No hashboards selected.");
    const scope = { identifiers: [...new Set(identifiers)] };
    const options = this.decorate(params);
    if (action === "identify") {
      const { data } = await this.client.hashboardServiceSetIdentifyLed(
        {
          scope,
          mode: V2HashboardIdentifyLEDMode.HASHBOARD_IDENTIFY_LED_MODE_BLINK,
        },
        options,
      );
      return { accepted: data.boardsUpdated ?? 0, failures: [] };
    }
    const { data } =
      action === "start"
        ? await this.client.miningServiceStartMiningScoped({ scope }, options)
        : action === "stop"
          ? await this.client.miningServiceStopMiningScoped({ scope }, options)
          : await this.client.miningServiceSetIsolation({ scope, isolated: action === "isolate" }, options);
    const results = data.results ?? [];
    return {
      accepted: results.filter((result) => result.applied === true).length,
      failures: results
        .filter((result) => result.applied !== true)
        .map((result) => ({
          identifier: result.macAddress ?? "Unknown board",
          message: result.message || "Command was not applied.",
        })),
    };
  }

  async startScopedMining(scope: MiningScope, params: AdapterRequestOptions = {}) {
    await this.client.miningServiceStartMiningScoped({ scope }, this.decorate(params));
  }

  async stopScopedMining(scope: MiningScope, params: AdapterRequestOptions = {}) {
    await this.client.miningServiceStopMiningScoped({ scope }, this.decorate(params));
  }

  async listModuleVoltageSettings(params: AdapterRequestOptions = {}) {
    return listModuleVoltageSettings(this.client, this.decorate(params));
  }

  /** One call, never retried. Failures carry `writeOutcome`; see MinerAdapter. */
  async setModuleFixedVoltage(moduleId: string, millivolts: number, params: AdapterRequestOptions = {}) {
    return writeModuleVoltage(this.client, moduleId, millivolts, this.decorate(params));
  }

  async clearModuleFixedVoltage(moduleId: string, params: AdapterRequestOptions = {}) {
    return writeModuleVoltage(this.client, moduleId, undefined, this.decorate(params));
  }

  async setContainerControl(name: string, enabled: boolean, params: AdapterRequestOptions = {}) {
    const { data } = await this.client.powerServiceSetContainerControl({ name }, { enabled }, this.decorate(params));
    this.checkContainerWriteConfirmation(data.confirmation);
  }

  async setContainerSetpoint(name: string, value: number, params: AdapterRequestOptions = {}) {
    if (!Number.isFinite(value) || !Number.isFinite(Math.fround(value))) throw new Error("Enter a finite number");
    const { data } = await this.client.powerServiceSetContainerSetpoint({ name }, { value }, this.decorate(params));
    this.checkContainerWriteConfirmation(data.confirmation);
  }

  async setMainCircuitBreakerState(closed: boolean, params: AdapterRequestOptions = {}) {
    let readback: boolean;
    try {
      const { data } = await this.client.powerServiceSetMainCircuitBreakerState({ closed }, this.decorate(params));
      // A plain proto3 bool: JSON gateways omit it when false.
      readback = data.closed ?? false;
    } catch (error) {
      if (params.signal?.aborted) throw error;
      throw breakerWriteError(error);
    }
    if (readback !== closed) {
      throw new Error(
        `The controller reports the breaker ${readback ? "closed" : "open"}. Check the current state before trying again.`,
      );
    }
  }

  /**
   * One call, never retried. Success means the controller accepted the command; it carries no
   * readback, so callers confirm from a later plant observation.
   */
  async muteContainerAlarm(params: AdapterRequestOptions = {}) {
    await this.alarmWrite("mute", (decorated) => this.client.powerServiceMuteContainerAlarm({}, decorated), params);
  }

  async resetContainerAlarm(params: AdapterRequestOptions = {}) {
    await this.alarmWrite("reset", (decorated) => this.client.powerServiceResetContainerAlarm({}, decorated), params);
  }

  /**
   * One call, never retried: the controller holds it open until the PLC procedure ends. The
   * terminal state comes from the controller, which reads it back from the PLC.
   */
  async runDryCoolerFanReversal(durationMinutes: number, params: AdapterRequestOptions = {}) {
    if (
      !Number.isInteger(durationMinutes) ||
      durationMinutes < FAN_REVERSAL_MIN_MINUTES ||
      durationMinutes > FAN_REVERSAL_MAX_MINUTES
    ) {
      throw Object.assign(
        new Error(
          `Choose a whole number of minutes from ${FAN_REVERSAL_MIN_MINUTES} to ${FAN_REVERSAL_MAX_MINUTES}. Nothing was sent.`,
        ),
        { writeOutcome: "refused" as const },
      );
    }
    try {
      const { data } = await this.client.powerServiceRunDryCoolerFanReverse({ durationMinutes }, this.decorate(params));
      return toFanReversalStatus(data.status) ?? { state: "unknown" as const };
    } catch (error) {
      if (params.signal?.aborted) throw error;
      throw fanReversalWriteError(error);
    }
  }

  private async alarmWrite(
    action: keyof typeof ALARM_WRITES,
    write: (params: AdapterRequestOptions) => Promise<unknown>,
    params: AdapterRequestOptions,
  ) {
    try {
      await write(this.decorate(params));
    } catch (error) {
      if (params.signal?.aborted) throw error;
      const { unchanged, outcomeUnknown } = ALARM_WRITES[action];
      throw containerWriteError(error, unchanged, outcomeUnknown);
    }
  }

  private checkContainerWriteConfirmation(confirmation?: { state?: V2PlantWriteConfirmationState }) {
    if (!confirmation || confirmation.state === V2PlantWriteConfirmationState.PLANT_WRITE_CONFIRMATION_STATE_CONFIRMED)
      return;
    if (confirmation.state === V2PlantWriteConfirmationState.PLANT_WRITE_CONFIRMATION_STATE_MISMATCH) {
      throw new Error("The controller did not apply the change. Check the current setting before trying again.");
    }
    throw new Error(
      "The command was sent, but the controller could not confirm it. Check the current setting before trying again.",
    );
  }

  async getModulePowerFeed(target: ModulePowerFeedTarget, params: AdapterRequestOptions = {}) {
    const decorated = this.decorate(params);
    const read = <T>(request: (options: AdapterRequestOptions) => Promise<{ data: T }>) =>
      withDeadline(decorated, POWER_FEED_READ_TIMEOUT_MS, (options) => request(options).then(({ data }) => data));
    // Read together, like Fleet's plugin, so one inspection reflects one moment.
    // Each read has its own deadline, so a stalled one cannot hold the others.
    const [map, feeds, cycle] = await Promise.allSettled([
      read((options) => this.client.hashboardServiceGetContainerMap(options)),
      read((options) => this.client.powerServiceListPowerFeeds(options)),
      read((options) => this.client.powerServiceGetActivePowerRecoveryCycle(options)),
    ]);
    if (map.status === "rejected") throw map.reason;
    const { tank, module, moduleId } = target;
    return modulePowerFeedInspection(
      { tank, module, reportedId: ct1ReportedModuleId(moduleId) },
      { map: map.value, feeds, cycle },
      new Date(),
    );
  }

  async startModuleRunIn(moduleId: string, request: ModuleRunInRequest, params: AdapterRequestOptions = {}) {
    const { taskId, duration, boardPowerTargetWatts, ...config } = request;
    if (!duration || !boardPowerTargetWatts || !Number.isFinite(boardPowerTargetWatts) || boardPowerTargetWatts <= 0) {
      throw new Error("A module run-in requires a duration and positive per-hashboard power target");
    }
    const response = await this.client.runInServiceStartModuleRunIn(
      { moduleId: ct1RunInModuleId(moduleId), taskId },
      {
        ...config,
        tuningSweep: {
          dwellDuration: duration,
          powerTarget: {
            startPowerTargetWatts: boardPowerTargetWatts,
            endPowerTargetWatts: boardPowerTargetWatts,
            stepPowerTargetWatts: 1,
          },
        },
      },
      this.decorate(params),
    );
    return {
      taskId: response.data.taskId,
      moduleId: response.data.moduleId,
      status: response.data.status,
      voltageLeaderMac: response.data.voltageLeaderMac,
    };
  }

  async getHardware(
    context: { deviceId: string; profile: "r2" | "ct1" | "unknown" },
    params: AdapterRequestOptions = {},
  ) {
    return this.containerState(this.containerDeviceId(context), params);
  }

  async getHashboards(params: AdapterRequestOptions = {}) {
    const response = await this.client.hashboardServiceGetContainerMap(this.decorate(params));
    return toCanonicalHashboards(response.data);
  }

  async getHashboardStatus(identifiers: string[], params: AdapterRequestOptions = {}): Promise<HashboardStatus[]> {
    const decorated = this.decorate(params);
    return mapWithConcurrency(
      identifiers,
      HASHBOARD_CONCURRENCY,
      async (identifier) =>
        toCanonicalHashboardStatus(
          identifier,
          (await this.client.hashboardServiceGetHashboardAsiCs({ identifier }, decorated)).data,
        ),
      params.signal ?? undefined,
    );
  }

  async login() {
    return unsupported("Password login");
  }

  async refreshAccessToken() {
    return unsupported("Bearer-token refresh");
  }

  async getSystemLogs(
    _query: { lines: number; source?: SystemLogSource },
    _params: AdapterRequestOptions = {},
  ): Promise<SystemLogs | undefined> {
    return undefined;
  }

  async getCurrentTelemetry(levels: TelemetryLevel[] = [], params: AdapterRequestOptions = {}) {
    if (!levels.length || levels.some((level) => level !== "miner")) {
      return (await this.containerState(this.containerDeviceId(), params)).telemetry;
    }
    const decorated = this.decorate(params);
    const [status, telemetry] = await Promise.all([
      this.readMiningStatus(decorated),
      this.client.telemetryServiceGetContainerHealth({}, decorated),
    ]);
    return toCanonicalContainerTelemetry(status, telemetry.data, this.containerDeviceId(), this.telemetryNow());
  }

  async getTimeSeries(request: TimeSeriesQuery, params: AdapterRequestOptions = {}) {
    const aggregation = request.aggregation ?? "mean";
    if (!["mean", "avg", "min", "max"].includes(aggregation)) {
      throw new Error(`Unsupported CT1 time-series aggregation: ${aggregation}`);
    }
    const containerFields = new Set<ContainerSeriesField>();
    const hashboardLevels: { fields: Set<ContainerSeriesField>; indexes: number[] }[] = [];
    for (const level of request.levels) {
      if (level.type === "miner") {
        for (const field of seriesFields(level.fields, level.type)) containerFields.add(field);
      } else if (level.type === "hashboard") {
        if (level.indexes === undefined) {
          throw new Error("CT1 hashboard time-series queries require explicit zero-based indexes");
        }
        hashboardLevels.push({ fields: seriesFields(level.fields, level.type), indexes: level.indexes });
      } else {
        unsupported(`${level.type} time-series telemetry`);
      }
    }

    const startMs = Date.parse(request.startTime);
    if (Number.isNaN(startMs)) throw new Error(`Invalid CT1 time-series start time: ${request.startTime}`);
    const windowMs = parseIsoDurationMs(request.duration);
    if (request.duration && windowMs === undefined) {
      throw new Error(`Invalid CT1 time-series duration: ${request.duration}`);
    }
    const end = request.endTime ?? (windowMs === undefined ? undefined : new Date(startMs + windowMs).toISOString());
    const bucket = bucketConfig(request.interval);
    const decorated = this.decorate(params);
    const bucketedBoundary = (value: string | undefined) => {
      if (!value) return undefined;
      const valueMs = Date.parse(value);
      return Number.isNaN(valueMs)
        ? value
        : new Date(Math.floor(valueMs / bucket.intervalMs) * bucket.intervalMs).toISOString();
    };
    const hashboardCacheKey = (query: TelemetryServiceQueryTimeSeriesParams) => {
      if (!query.identifier) return undefined;

      const slidingWindow = request.duration !== undefined && request.endTime === undefined;
      return JSON.stringify({
        deviceId: this.containerDeviceId(),
        identifier: query.identifier,
        metric: query.metric,
        bucketSize: query.bucketSize,
        aggregation,
        duration: slidingWindow ? request.duration : undefined,
        startTime: slidingWindow ? bucketedBoundary(query["range.start"]) : query["range.start"],
        endTime: slidingWindow ? bucketedBoundary(query["range.end"]) : query["range.end"],
      });
    };
    const queryTimeSeries = async (query: TelemetryServiceQueryTimeSeriesParams) => {
      const now = Date.now();
      this.removeExpiredHashboardTimeSeriesCacheEntries(now);

      const cacheKey = hashboardCacheKey(query);
      const cached = cacheKey ? this.hashboardTimeSeriesCache.get(cacheKey) : undefined;
      if (cached && cached.expiresAtMs > now) return cached.data;

      const response = await this.client.telemetryServiceQueryTimeSeries(query, decorated);
      if (cacheKey) {
        this.hashboardTimeSeriesCache.set(cacheKey, {
          expiresAtMs: now + HASHBOARD_TIMESERIES_CACHE_MS,
          data: response.data,
        });
      }
      return response.data;
    };
    const queryFields = async (fields: Set<ContainerSeriesField>, identifier?: string) =>
      Object.fromEntries(
        await Promise.all(
          [...fields].map(async (field) => {
            const query = {
              metric: SERIES_METRICS[field],
              "range.start": request.startTime,
              "range.end": end,
              bucketSize: bucket.size,
              identifier,
            };
            return [field, await queryTimeSeries(query)] as const;
          }),
        ),
      );
    const containerResponses = await queryFields(containerFields);
    let hashboardResponses: {
      hashboardId: ReturnType<typeof getHashboardId>;
      responses: Awaited<ReturnType<typeof queryFields>>;
    }[] = [];
    if (hashboardLevels.length) {
      const map = await this.client.hashboardServiceGetContainerMap(decorated);
      const selected = toCanonicalHashboards(map.data).flatMap((board, index) => {
        const fields = new Set<ContainerSeriesField>();
        for (const level of hashboardLevels) {
          if (level.indexes.includes(index)) {
            for (const field of level.fields) fields.add(field);
          }
        }
        return fields.size ? [{ identifier: board.serial, hashboardId: getHashboardId(board.serial), fields }] : [];
      });
      hashboardResponses = await mapWithConcurrency(
        selected,
        HASHBOARD_CONCURRENCY,
        async (board) => ({
          hashboardId: board.hashboardId,
          responses: await queryFields(board.fields, board.identifier),
        }),
        params.signal ?? undefined,
      );
    }
    return toCanonicalContainerTimeSeries(
      containerResponses,
      this.containerDeviceId(),
      bucket.intervalMs,
      aggregation as "mean" | "avg" | "min" | "max",
      hashboardResponses,
    );
  }

  getContainerHistory(request: ContainerHistoryRequest, params: AdapterRequestOptions = {}) {
    return queryContainerHistory(this.client, request, this.decorate(params));
  }

  async getBoardLastOnline(mac: string, params: AdapterRequestOptions = {}) {
    if (!isMacAddress(mac)) throw new Error("The hashboard MAC address is invalid.");
    const { data } = await withDeadline(this.decorate(params), BOARD_LAST_ONLINE_TIMEOUT_MS, (options) =>
      this.client.hashboardServiceGetHashboard({ identifier: mac }, options),
    );
    const board = data?.hashboard;
    if (typeof board?.macAddress !== "string" || macKey(board.macAddress) !== macKey(mac)) {
      throw new Error("The controller returned a different hashboard.");
    }
    // GetHashboard reads the latest stored firmware health row for this MAC even when the board is disconnected.
    const timestamp = board.health?.timestamp;
    return typeof timestamp === "string" ? sourceObservationTime(timestamp)?.observedAt : undefined;
  }

  async getCoolingStatus(params: AdapterRequestOptions = {}) {
    const response = await this.client.telemetryServiceGetContainerHealth({}, this.decorate(params));
    return { mode: "unknown" as CoolingMode, fans: toCanonicalContainerFans(response.data, this.containerDeviceId()) };
  }

  async setCoolingMode() {
    unsupported("Cooling control");
  }

  async startMining(params: AdapterRequestOptions = {}) {
    await this.client.miningServiceStartMining(this.decorate(params));
  }

  async stopMining(params: AdapterRequestOptions = {}) {
    await this.client.miningServiceStopMining(this.decorate(params));
  }

  async rebootSystem() {
    unsupported("System reboot");
  }

  async startFirmwareUpdate() {
    unsupported("Firmware updates");
  }

  async checkForFirmwareUpdate() {
    // The boot shell checks on every supported miner. CT1 has no equivalent
    // endpoint, so this capability is an intentional no-op.
  }

  async locateSystem() {
    unsupported("Locate");
  }

  async createPools(_pools: PoolInfo[]) {
    unsupported("Pool editing");
  }

  async editPool(_poolId: number, _pool: PoolInfo) {
    unsupported("Pool editing");
  }

  async testPoolConnection(_pool: PoolInfo) {
    unsupported("Pool connection tests");
  }

  async setPassword() {
    unsupported("Password management");
  }

  async changePassword() {
    unsupported("Password management");
  }
}
