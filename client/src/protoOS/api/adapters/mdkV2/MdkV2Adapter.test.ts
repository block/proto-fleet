import { afterEach, describe, expect, test, vi } from "vitest";
import { Code } from "@connectrpc/connect";
import { ALARM_MUTE_OUTCOME_UNKNOWN, ALARM_RESET_OUTCOME_UNKNOWN } from "../alarmMessages";
import { BREAKER_OUTCOME_UNKNOWN } from "../breakerMessages";
import { FAN_REVERSAL_OUTCOME_UNKNOWN } from "../fanReversalMessages";

import { LOG_TAIL_DEADLINE_MS } from "./connectClient";
import { AUDIT_READ_TIMEOUT_MS } from "./controllerRecords";
import {
  type V2GetContainerMapResponse,
  V2HashboardErrorCause,
  type V2HashboardHealth,
  V2MiningOperatingState,
  V2PerformanceMode,
  V2PlantWriteConfirmationState,
  V2PLLAlgorithm,
  V2PoolConnState,
  V2Severity,
} from "./generated/generatedApi";
import { MdkV2Adapter, type MdkV2Client } from "./MdkV2Adapter";
import { ROOT_MODULE_KEY } from "@/protoOS/store/contract";
import { psuFaultReportNotice, psuFreshness, psuHealth } from "@/protoOS/store/utils/psuFreshness";
import { isAbortError } from "@/shared/utils/abort";

const client = (overrides: Partial<MdkV2Client> = {}) =>
  ({
    miningServiceGetMiningStatus: vi.fn(async () => ({
      data: { currentMeasurements: { evaluatedAt: new Date().toISOString() } },
    })),
    miningGroupServiceGetMiningGroupCapability: vi.fn().mockResolvedValue({
      data: {
        capability: {
          name: "mining-groups-v1",
          assignmentGranularity: "PHYSICAL_HASHBOARD",
          version: 1,
          stateRevision: "1",
          enabled: false,
        },
      },
    }),
    miningGroupServiceListMiningGroups: vi.fn().mockResolvedValue({ data: {} }),
    miningServiceSetPowerTargetScoped: vi.fn(),
    miningServiceClearPowerTargetScoped: vi.fn(),
    miningServiceStartMiningScoped: vi.fn(),
    miningServiceStopMiningScoped: vi.fn(),
    miningServiceSetModuleFixedVoltage: vi.fn(),
    miningServiceClearModuleFixedVoltage: vi.fn(),
    powerServiceSetContainerControl: vi.fn().mockResolvedValue({ data: {} }),
    powerServiceSetContainerSetpoint: vi.fn().mockResolvedValue({ data: {} }),
    runInServiceStartModuleRunIn: vi.fn(),
    telemetryServiceQueryTimeSeries: vi.fn(),
    telemetryServiceGetContainerHealth: vi.fn().mockResolvedValue({ data: {} }),
    ...overrides,
  }) as unknown as MdkV2Client;

const mapWithBoardHealth = (health: V2HashboardHealth): V2GetContainerMapResponse => {
  const slot = { hashboard: { serial: "board", health } };
  const tank = { id: 1, modules: [{ id: 1, slots: [slot] }] };
  return { containerMap: { tanks: [tank] } };
};

const pendingMiningStatus = () => {
  type Response = Awaited<ReturnType<MdkV2Client["miningServiceGetMiningStatus"]>>;
  let resolve!: (response: Response) => void;
  const promise = new Promise<Response>((finish) => (resolve = finish));
  return { promise, resolve };
};

describe("MdkV2Adapter", () => {
  test.each([-180_000, 180_000])("uses controller time with browser skew of %i ms", async (skew) => {
    const controllerMs = Date.parse("2026-11-25T18:00:00Z");
    const observation = new Date(controllerMs - 10_000).toISOString();
    const dateNow = vi.spyOn(Date, "now").mockReturnValue(controllerMs + skew);
    const monotonic = vi.spyOn(performance, "now").mockReturnValue(100);
    try {
      const adapter = new MdkV2Adapter(
        client({
          miningServiceGetMiningStatus: vi.fn().mockResolvedValue({
            data: {
              currentMeasurements: { evaluatedAt: new Date(controllerMs).toISOString() },
            },
          }),
          hashboardServiceGetContainerMap: vi.fn().mockResolvedValue({
            data: mapWithBoardHealth({
              timestamp: observation,
              temperatures: [0],
              psuElectrical: { inputPower: 0, sampleAgeMs: 110_000 },
              psuThermal: { thermalStateValid: true, thermalStateAgeMs: 109_999 },
            }),
          }),
        }),
      );
      const data = await adapter.getCurrentTelemetry();
      const psu = [...data.psus.values()][0];
      expect(data.rollupsByEntity.get(ROOT_MODULE_KEY)?.temperature?.latest?.value).toBe(0);
      expect(psuHealth(psu, adapter.telemetryNow())).toBe("ok");
      expect(psuFreshness(psu, adapter.telemetryNow()).electrical).toBe("stale");
      dateNow.mockReturnValue(controllerMs - skew);
      monotonic.mockReturnValue(101);
      expect(psuHealth(psu, adapter.telemetryNow())).toBe("unknown");
    } finally {
      dateNow.mockRestore();
      monotonic.mockRestore();
    }
  });

  test("preserves board faults and retained power when the controller does not report an evaluation time", async () => {
    const getStatus = vi.fn().mockResolvedValue({ data: {} });
    const adapter = new MdkV2Adapter(
      client({
        miningServiceGetMiningStatus: getStatus,
        hashboardServiceGetContainerMap: vi.fn().mockResolvedValue({
          data: mapWithBoardHealth({
            timestamp: new Date().toISOString(),
            temperatures: [32],
            psuElectrical: { inputPower: 100 },
            errors: [{ cause: V2HashboardErrorCause.HASHBOARD_ERROR_CAUSE_BOARD_POWER_SUPPLY }],
          }),
        }),
      }),
    );
    const data = await adapter.getCurrentTelemetry();
    expect(data.rollupsByEntity.get(ROOT_MODULE_KEY)?.temperature?.latest?.value).toBeNull();
    const psu = [...data.psus.values()][0];
    expect(psu.inputPower?.latest?.value).toBe(100);
    expect(psuFreshness(psu, adapter.telemetryNow()).electrical).toBe("unavailable");
    const faults = await adapter.getErrors();
    expect(faults).toHaveLength(1);
    expect(psuFaultReportNotice(faults, adapter.telemetryNow())).toBe("Board fault report age unavailable");
    await adapter.getErrors();
    expect(getStatus).toHaveBeenCalledTimes(1);

    getStatus.mockResolvedValue({ data: { currentMeasurements: { evaluatedAt: new Date().toISOString() } } });
    await adapter.getMiningStatus();
    expect(psuFreshness(psu, adapter.telemetryNow()).electrical).toBe("current");
    expect(psuFaultReportNotice(await adapter.getErrors(), adapter.telemetryNow())).toBe("");
    expect(getStatus).toHaveBeenCalledTimes(2);
  });

  test("returns board and plant faults without AbortSignal.any on firmware that omits controller time", async () => {
    class LegacyAbortSignal extends AbortSignal {}
    Object.defineProperty(LegacyAbortSignal, "any", { value: undefined });
    vi.stubGlobal("AbortSignal", LegacyAbortSignal);
    try {
      const boardFault = V2HashboardErrorCause.HASHBOARD_ERROR_CAUSE_BOARD_POWER_SUPPLY;
      const getStatus = vi.fn().mockResolvedValue({ data: {} });
      const adapter = new MdkV2Adapter(
        client({
          miningServiceGetMiningStatus: getStatus,
          hashboardServiceGetContainerMap: vi.fn().mockResolvedValue({
            data: mapWithBoardHealth({ errors: [{ cause: boardFault }] }),
          }),
          telemetryServiceGetContainerHealth: vi.fn().mockResolvedValue({
            data: { alarms: [{ id: "pump_overload", severity: V2Severity.SEVERITY_CRITICAL }] },
          }),
        }),
      );
      const { signal } = new AbortController();
      for (let poll = 0; poll < 2; poll++) {
        const faults = await adapter.getErrors({ signal });
        expect(faults.map((fault) => fault.code)).toEqual([boardFault, "pump_overload"]);
      }
      expect(getStatus).toHaveBeenCalledOnce();
      expect(adapter.telemetryNow()).toBeNaN();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  test("returns board faults immediately and ignores a clock probe that times out", async () => {
    vi.useFakeTimers();
    try {
      const pending = pendingMiningStatus();
      const getStatus = vi.fn<MdkV2Client["miningServiceGetMiningStatus"]>(() => pending.promise);
      const adapter = new MdkV2Adapter(
        client({
          miningServiceGetMiningStatus: getStatus,
          hashboardServiceGetContainerMap: vi.fn().mockResolvedValue({
            data: mapWithBoardHealth({
              timestamp: new Date().toISOString(),
              errors: [{ cause: V2HashboardErrorCause.HASHBOARD_ERROR_CAUSE_BOARD_POWER_SUPPLY }],
            }),
          }),
        }),
      );
      const faults = await adapter.getErrors();
      expect(getStatus.mock.calls[0][0]?.signal?.aborted).toBe(false);
      await adapter.getErrors();
      expect(getStatus).toHaveBeenCalledTimes(1);
      await vi.advanceTimersByTimeAsync(10_000);
      expect(getStatus.mock.calls[0][0]?.signal?.aborted).toBe(true);
      expect(faults).toHaveLength(1);
      expect(psuFaultReportNotice(faults, adapter.telemetryNow())).toBe("Board fault report age unavailable");

      pending.resolve({ data: { currentMeasurements: { evaluatedAt: new Date().toISOString() } } });
      await vi.advanceTimersByTimeAsync(0);
      expect(adapter.telemetryNow()).toBeNaN();
      getStatus.mockResolvedValueOnce({ data: { currentMeasurements: { evaluatedAt: new Date().toISOString() } } });
      await adapter.getErrors();
      expect(getStatus).toHaveBeenCalledTimes(2);
      expect(Number.isFinite(adapter.telemetryNow())).toBe(true);
    } finally {
      vi.useRealTimers();
    }
  });

  test("accepts a slow clock probe without delaying fault polling", async () => {
    vi.useFakeTimers();
    try {
      const pending = pendingMiningStatus();
      const adapter = new MdkV2Adapter(
        client({
          miningServiceGetMiningStatus: () => pending.promise,
          hashboardServiceGetContainerMap: vi.fn().mockResolvedValue({ data: {} }),
        }),
      );
      await adapter.getErrors();
      expect(adapter.telemetryNow()).toBeNaN();
      await vi.advanceTimersByTimeAsync(3_000);
      const evaluatedAt = Date.now();
      pending.resolve({ data: { currentMeasurements: { evaluatedAt: new Date(evaluatedAt).toISOString() } } });
      await vi.advanceTimersByTimeAsync(0);
      expect(adapter.telemetryNow()).toBe(evaluatedAt + 1_500);
    } finally {
      vi.useRealTimers();
    }
  });

  test("discards a first status response delivered after sleep and recovers on the next evaluation", async () => {
    const at = Date.parse("2026-11-25T18:00:00Z");
    const dateNow = vi.spyOn(Date, "now").mockReturnValue(at);
    const monotonic = vi.spyOn(performance, "now").mockReturnValue(10);
    try {
      const first = pendingMiningStatus();
      const afterSleep = at + 180_000;
      const getStatus = vi
        .fn()
        .mockReturnValueOnce(first.promise)
        .mockResolvedValueOnce({ data: { currentMeasurements: { evaluatedAt: new Date(afterSleep).toISOString() } } });
      const adapter = new MdkV2Adapter(client({ miningServiceGetMiningStatus: getStatus }));
      const request = adapter.getMiningStatus();
      dateNow.mockReturnValue(afterSleep);
      monotonic.mockReturnValue(30);
      first.resolve({ data: { currentMeasurements: { evaluatedAt: new Date(at).toISOString() } } });
      await request;
      expect(adapter.telemetryNow()).toBeNaN();

      await adapter.checkTelemetryClock();
      expect(adapter.telemetryNow()).toBe(afterSleep);
      expect(getStatus).toHaveBeenCalledTimes(2);
    } finally {
      dateNow.mockRestore();
      monotonic.mockRestore();
    }
  });

  test.each([0, 240_000])(
    "refreshes the stopped clock on resume after correcting %i ms of browser skew",
    async (skew) => {
      const controllerMs = Date.parse("2026-11-25T18:00:00Z");
      const readAt = (at: number) => ({ data: { currentMeasurements: { evaluatedAt: new Date(at).toISOString() } } });
      const dateNow = vi.spyOn(Date, "now").mockReturnValue(controllerMs + skew);
      const monotonic = vi.spyOn(performance, "now").mockReturnValue(100);
      try {
        const pending = pendingMiningStatus();
        const getStatus = vi.fn().mockResolvedValueOnce(readAt(controllerMs)).mockReturnValueOnce(pending.promise);
        const adapter = new MdkV2Adapter(client({ miningServiceGetMiningStatus: getStatus }));

        await adapter.getMiningStatus();
        dateNow.mockReturnValue(controllerMs + 180_000);
        // A foreground timer can see the backward correction before the focus event.
        if (skew) {
          await adapter.checkTelemetryClock();
          expect(getStatus).toHaveBeenCalledTimes(1);
        }
        const resumed = adapter.resumeTelemetryClock();
        expect(adapter.telemetryNow()).toBeNaN();
        expect(getStatus).toHaveBeenCalledTimes(2);

        pending.resolve(readAt(controllerMs + 180_000));
        await resumed;
        expect(adapter.telemetryNow()).toBe(controllerMs + 180_000);
      } finally {
        dateNow.mockRestore();
        monotonic.mockRestore();
      }
    },
  );

  test.each([
    ["before", 0],
    ["after", 0],
    ["before", 240_000],
    ["after", 240_000],
  ] as const)("keeps a post-wake poll that finishes %s resume with %i ms of initial skew", async (order, skew) => {
    const at = Date.parse("2026-11-25T18:00:00Z");
    const afterWake = at + 180_000;
    const response = (time: number) => ({
      data: { currentMeasurements: { evaluatedAt: new Date(time).toISOString() } },
    });
    const dateNow = vi.spyOn(Date, "now").mockReturnValue(at + skew);
    const monotonic = vi.spyOn(performance, "now").mockReturnValue(100);
    try {
      const poll = pendingMiningStatus();
      const getStatus = vi
        .fn()
        .mockResolvedValueOnce(response(at))
        .mockReturnValueOnce(poll.promise)
        .mockRejectedValue(new Error("Clock check failed"));
      const adapter = new MdkV2Adapter(client({ miningServiceGetMiningStatus: getStatus }));
      await adapter.getMiningStatus();
      dateNow.mockReturnValue(afterWake);
      monotonic.mockReturnValue(120);
      const regularPoll = adapter.getMiningStatus();
      if (order === "after") {
        await adapter.resumeTelemetryClock();
        expect(adapter.telemetryNow()).toBeNaN();
      }
      poll.resolve(response(afterWake));
      await regularPoll;
      await adapter.resumeTelemetryClock();
      expect(adapter.telemetryNow()).toBe(afterWake);
      expect(getStatus).toHaveBeenCalledTimes(order === "before" ? 2 : 3);
    } finally {
      dateNow.mockRestore();
      monotonic.mockRestore();
    }
  });

  test.each([false, true])("discards the unconfirmed clock after system sleep (focus event: %s)", async (focus) => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    const controllerMs = Date.parse("2026-11-25T18:00:00Z");
    const dateNow = vi.spyOn(Date, "now").mockReturnValue(controllerMs);
    const monotonic = vi.spyOn(performance, "now").mockReturnValue(100);
    try {
      const getStatus = vi
        .fn<MdkV2Client["miningServiceGetMiningStatus"]>()
        .mockResolvedValueOnce({ data: { currentMeasurements: { evaluatedAt: new Date(controllerMs).toISOString() } } })
        .mockReturnValueOnce(pendingMiningStatus().promise);
      const adapter = new MdkV2Adapter(client({ miningServiceGetMiningStatus: getStatus }));
      await adapter.getMiningStatus();
      dateNow.mockReturnValue(controllerMs + 1_000);
      monotonic.mockReturnValue(1_100);
      await adapter.checkTelemetryClock();
      expect(getStatus).toHaveBeenCalledTimes(1);

      dateNow.mockReturnValue(controllerMs + 180_000);
      const afterSleep = adapter.checkTelemetryClock();
      expect(adapter.telemetryNow()).toBeNaN();
      const resumed = focus ? adapter.resumeTelemetryClock() : undefined;
      expect(getStatus).toHaveBeenCalledTimes(2);

      await vi.advanceTimersByTimeAsync(10_000);
      await afterSleep;
      await resumed;
      expect(getStatus.mock.calls[1][0]?.signal?.aborted).toBe(true);
      expect(adapter.telemetryNow()).toBeNaN();
    } finally {
      dateNow.mockRestore();
      monotonic.mockRestore();
      vi.useRealTimers();
    }
  });

  test("cancels a pending clock check when the caller aborts", async () => {
    const controllerMs = Date.parse("2026-11-25T18:00:00Z");
    const dateNow = vi.spyOn(Date, "now").mockReturnValue(controllerMs);
    const monotonic = vi.spyOn(performance, "now").mockReturnValue(100);
    try {
      const getStatus = vi
        .fn<MdkV2Client["miningServiceGetMiningStatus"]>()
        .mockResolvedValueOnce({ data: { currentMeasurements: { evaluatedAt: new Date(controllerMs).toISOString() } } })
        .mockReturnValueOnce(pendingMiningStatus().promise);
      const adapter = new MdkV2Adapter(client({ miningServiceGetMiningStatus: getStatus }));
      await adapter.getMiningStatus();
      dateNow.mockReturnValue(controllerMs + 180_000);

      const caller = new AbortController();
      const check = adapter.checkTelemetryClock({ signal: caller.signal });
      caller.abort();
      await expect(check).rejects.toBe(caller.signal.reason);
      expect(getStatus.mock.calls[1][0]?.signal?.aborted).toBe(true);
      expect(adapter.telemetryNow()).toBeNaN();
    } finally {
      dateNow.mockRestore();
      monotonic.mockRestore();
    }
  });

  test.each(["first", "second"] as const)("keeps a shared clock check when the %s caller leaves", async (leaving) => {
    vi.useFakeTimers();
    try {
      const pending = pendingMiningStatus();
      const getStatus = vi.fn<MdkV2Client["miningServiceGetMiningStatus"]>(() => pending.promise);
      const adapter = new MdkV2Adapter(client({ miningServiceGetMiningStatus: getStatus }));
      const callers = { first: new AbortController(), second: new AbortController() };
      const checks = {
        first: adapter.resumeTelemetryClock({ signal: callers.first.signal }),
        second: adapter.resumeTelemetryClock({ signal: callers.second.signal }),
      };
      expect(getStatus).toHaveBeenCalledTimes(1);

      const cancelled = vi.fn();
      void checks[leaving].catch(cancelled);
      callers[leaving].abort();
      await vi.advanceTimersByTimeAsync(0);
      expect(cancelled).toHaveBeenCalledWith(callers[leaving].signal.reason);
      expect(getStatus.mock.calls[0][0]?.signal?.aborted).toBe(false);

      const evaluatedAt = new Date();
      pending.resolve({ data: { currentMeasurements: { evaluatedAt: evaluatedAt.toISOString() } } });
      await expect(checks[leaving === "first" ? "second" : "first"]).resolves.toBeUndefined();
      expect(adapter.telemetryNow()).toBe(evaluatedAt.getTime());
    } finally {
      vi.useRealTimers();
    }
  });

  test("replaces an in-flight clock check after another clock gap", async () => {
    vi.useFakeTimers();
    try {
      const at = Date.now();
      const afterSleep = at + 180_000;
      const before = pendingMiningStatus();
      const after = pendingMiningStatus();
      const getStatus = vi
        .fn<MdkV2Client["miningServiceGetMiningStatus"]>()
        .mockReturnValueOnce(before.promise)
        .mockReturnValueOnce(after.promise);
      const adapter = new MdkV2Adapter(client({ miningServiceGetMiningStatus: getStatus }));
      const oldCheck = adapter.resumeTelemetryClock();

      vi.setSystemTime(afterSleep);
      const newCheck = adapter.resumeTelemetryClock();
      expect(getStatus).toHaveBeenCalledTimes(2);
      expect(getStatus.mock.calls[0][0]?.signal?.aborted).toBe(true);
      before.resolve({ data: { currentMeasurements: { evaluatedAt: new Date(at).toISOString() } } });
      await oldCheck;
      expect(adapter.telemetryNow()).toBeNaN();

      after.resolve({ data: { currentMeasurements: { evaluatedAt: new Date(afterSleep).toISOString() } } });
      await newCheck;
      expect(adapter.telemetryNow()).toBe(afterSleep);
    } finally {
      vi.useRealTimers();
    }
  });

  test("confirms a forward wall-clock adjustment and keeps the clock after a backward adjustment", async () => {
    const controllerMs = Date.parse("2026-11-25T18:00:00Z");
    const dateNow = vi.spyOn(Date, "now").mockReturnValue(controllerMs);
    const monotonic = vi.spyOn(performance, "now").mockReturnValue(100);
    try {
      const getStatus = vi.fn<MdkV2Client["miningServiceGetMiningStatus"]>().mockResolvedValueOnce({
        data: { currentMeasurements: { evaluatedAt: new Date(controllerMs).toISOString() } },
      });
      const pending = pendingMiningStatus();
      getStatus.mockReturnValueOnce(pending.promise);
      const adapter = new MdkV2Adapter(client({ miningServiceGetMiningStatus: getStatus }));
      await adapter.getMiningStatus();

      const nextControllerMs = controllerMs + 1_000;
      dateNow.mockReturnValue(nextControllerMs + 180_000);
      monotonic.mockReturnValue(1_100);
      const adjusted = adapter.checkTelemetryClock();
      expect(adapter.telemetryNow()).toBeNaN();
      pending.resolve({ data: { currentMeasurements: { evaluatedAt: new Date(nextControllerMs).toISOString() } } });
      await adjusted;
      expect(getStatus).toHaveBeenCalledTimes(2);
      expect(adapter.telemetryNow()).toBe(nextControllerMs);

      dateNow.mockReturnValue(nextControllerMs - 180_000);
      await adapter.checkTelemetryClock();
      expect(getStatus).toHaveBeenCalledTimes(2);
      expect(adapter.telemetryNow()).toBe(nextControllerMs);
    } finally {
      dateNow.mockRestore();
      monotonic.mockRestore();
    }
  });

  test("pool settings preserve string IDs and use masked edits without resetting credentials or weights", async () => {
    const update = vi.fn();
    const create = vi.fn();
    const remove = vi.fn();
    const adapter = new MdkV2Adapter(
      client({ poolServiceUpdatePool: update, poolServiceCreatePool: create, poolServiceDeletePool: remove }),
    );
    const pool = { name: "Renamed", url: "stratum+tcp://pool:3333", username: "worker", password: "", priority: 0 };
    await adapter.savePoolSettings(pool, "9007199254740993");
    expect(update).toHaveBeenCalledWith(
      { poolId: "9007199254740993" },
      {
        pool: { name: pool.name, url: pool.url, username: pool.username },
        password: undefined,
        updateMask: "name,url,username",
      },
      { headers: { "X-Frigate-Actor": "proto-os" } },
    );
    await adapter.savePoolSettings({ ...pool, priority: 3, password: "secret" });
    expect(create).toHaveBeenCalledWith(
      {
        pool: { name: pool.name, url: pool.url, username: pool.username, priority: 3, enabled: true },
        password: "secret",
      },
      expect.anything(),
    );
    await adapter.deletePoolSettings("42");
    expect(remove).toHaveBeenCalledWith({ id: "42" }, expect.anything());
  });

  test("reordering never writes duplicate priorities or other pool fields", async () => {
    const pools = [
      { id: "42", priority: 0 },
      { id: "91", priority: 1 },
      { id: "103", priority: 2 },
    ];
    const update = vi.fn(async ({ poolId }, { pool, updateMask }) => {
      expect(updateMask).toBe("priority");
      expect(Object.keys(pool)).toEqual(["priority"]);
      expect(pools.filter((p) => p.id !== poolId).map((p) => p.priority)).not.toContain(pool.priority);
      pools.find((p) => p.id === poolId)!.priority = pool.priority;
    });
    const adapter = new MdkV2Adapter(
      client({
        poolServiceListPools: vi.fn().mockResolvedValue({ data: { pools } }),
        poolServiceUpdatePool: update as never,
      }),
    );
    await adapter.reorderPoolSettings(["103", "42", "91"]);
    expect(pools.map((pool) => pool.priority)).toEqual([1, 2, 0]);
    update.mockClear();
    await expect(adapter.reorderPoolSettings(["42", "missing"])).rejects.toThrow("configuration changed");
    expect(update).not.toHaveBeenCalled();
  });

  test("a failed reorder stops without replaying or replacing pools", async () => {
    const update = vi.fn().mockResolvedValueOnce({}).mockRejectedValueOnce(new Error("reload failed"));
    const adapter = new MdkV2Adapter(
      client({
        poolServiceListPools: vi.fn().mockResolvedValue({
          data: {
            pools: [
              { id: "42", priority: 0 },
              { id: "91", priority: 1 },
            ],
          },
        }),
        poolServiceUpdatePool: update,
      }),
    );
    await expect(adapter.reorderPoolSettings(["91", "42"])).rejects.toMatchObject({
      writeOutcome: "unknown",
      message: expect.stringContaining("Some pool priorities were saved"),
    });
    expect(update).toHaveBeenCalledTimes(2);
  });

  test("container controls retain unknown states and only reported bounds", async () => {
    const setpoint = vi.fn().mockResolvedValue({ data: {} });
    const feed = vi.fn().mockResolvedValue({ data: {} });
    const control = vi.fn().mockResolvedValue({ data: {} });
    const adapter = new MdkV2Adapter(
      client({
        powerServiceGetContainerControls: vi.fn().mockResolvedValue({
          data: {
            supported: true,
            controls: [
              { name: "coolant_pump", enabled: false, stateKnown: false },
              { name: "dry_cooler", stateKnown: true },
            ],
            setpoints: [{ name: "temperature", value: 0, min: 0, max: 0 }],
          },
        }),
        powerServiceSetContainerControl: control,
        powerServiceSetContainerSetpoint: setpoint,
        powerServiceSetPowerFeedState: feed,
        telemetryServiceFollowAsicHealth: vi.fn(),
      }),
    );
    const settings = await adapter.getContainerSettings();
    expect(settings.controls.map((item) => item.enabled)).toEqual([undefined, false]);
    expect(settings.setpoints[0]).toMatchObject({ value: 0, min: undefined, max: undefined });
    await adapter.setContainerControl("coolant_pump", false);
    expect(control).toHaveBeenCalledWith({ name: "coolant_pump" }, { enabled: false }, expect.anything());
    await adapter.setPowerFeedState!("pdu-1-outlet-03", false);
    expect(feed).toHaveBeenCalledWith({ powerFeedId: "pdu-1-outlet-03" }, { disabled: true }, expect.anything());
    await expect(adapter.setContainerSetpoint("temperature", Infinity)).rejects.toThrow("finite");
    await expect(adapter.setContainerSetpoint("temperature", 1e99)).rejects.toThrow("finite");
    expect(setpoint).not.toHaveBeenCalled();
    await adapter.setContainerSetpoint("temperature", 39.5);
    expect(setpoint).toHaveBeenCalledWith({ name: "temperature" }, { value: 39.5 }, expect.anything());
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  test("returns board errors and warnings with canonical ownership for repeated board slots", async () => {
    const map: V2GetContainerMapResponse = {
      containerMap: {
        tanks: [1, 2].map((tank) => ({
          id: tank,
          modules: [
            {
              id: 1,
              slots: [
                {
                  hashboard: {
                    macAddress: `board-${tank}`,
                    moduleId: `T${tank}-M01`,
                    location: { tank, module: 1, hashboardPosition: 3 },
                    health:
                      tank === 1
                        ? {
                            errors: [
                              {
                                cause: V2HashboardErrorCause.HASHBOARD_ERROR_CAUSE_ASIC_OVER_TEMPERATURE,
                                asic: { id: 7, temperature: 98 },
                              },
                            ],
                          }
                        : {
                            warnings: [
                              {
                                cause: V2HashboardErrorCause.HASHBOARD_ERROR_CAUSE_STACK_DELTA_THERMAL_THROTTLE,
                                stack: 0,
                              },
                            ],
                          },
                  },
                },
              ],
            },
          ],
        })),
      },
    };
    const getContainerMap = vi.fn().mockResolvedValue({ data: map });
    const adapter = new MdkV2Adapter(
      client({
        hashboardServiceGetContainerMap: getContainerMap,
      }),
      { deviceId: "ct1-a" },
    );

    const errors = await adapter.getErrors();

    expect(errors).toHaveLength(2);
    expect(errors).toEqual(
      expect.arrayContaining([
        expect.objectContaining({
          owner: { kind: "module", id: "container:ct1-a:module:T1-M01" },
          component: {
            kind: "hashboard",
            id: "mac:board-1",
            owner: { kind: "module", id: "container:ct1-a:module:T1-M01" },
          },
          severity: "critical",
          message: expect.stringMatching(/ASIC.*7.*98/i),
        }),
        expect.objectContaining({
          owner: { kind: "module", id: "container:ct1-a:module:T2-M01" },
          component: {
            kind: "hashboard",
            id: "mac:board-2",
            owner: { kind: "module", id: "container:ct1-a:module:T2-M01" },
          },
          severity: "warning",
          message: expect.stringMatching(/stack/i),
        }),
      ]),
    );

    for (const tank of map.containerMap!.tanks!) {
      tank.modules![0].slots![0].hashboard!.health = { errors: [], warnings: [] };
    }
    expect(await adapter.getErrors()).toEqual([]);
  });

  test("shows active plant alarms with their reported severity and component, then clears them", async () => {
    const getContainerHealth = vi
      .fn()
      .mockResolvedValueOnce({
        data: {
          alarms: [
            {
              id: "pump_overload",
              name: "Coolant pump overload",
              componentId: "coolant_pump",
              severity: V2Severity.SEVERITY_CRITICAL,
            },
            {
              id: "fan_warning",
              name: "Cooling fan slow",
              componentId: "fan-2",
              severity: V2Severity.SEVERITY_WARNING,
            },
          ],
        },
      })
      .mockResolvedValueOnce({ data: { alarms: [] } });
    const adapter = new MdkV2Adapter(
      client({
        hashboardServiceGetContainerMap: vi.fn().mockResolvedValue({ data: { containerMap: { tanks: [] } } }),
        telemetryServiceGetContainerHealth: getContainerHealth,
      }),
      { deviceId: "ct1-a" },
    );

    expect(await adapter.getErrors()).toEqual([
      {
        id: "container:ct1-a:alarm:pump_overload",
        code: "pump_overload",
        title: "Coolant pump overload",
        message: "Critical: Coolant pump overload · Component coolant_pump",
        owner: { kind: "container", id: "container:ct1-a" },
        severity: "critical",
      },
      {
        id: "container:ct1-a:alarm:fan_warning",
        code: "fan_warning",
        title: "Cooling fan slow",
        message: "Warning: Cooling fan slow · Component fan-2",
        owner: { kind: "container", id: "container:ct1-a" },
        severity: "warning",
      },
    ]);
    expect(await adapter.getErrors()).toEqual([]);
    expect(getContainerHealth).toHaveBeenCalledTimes(2);
  });

  test("keeps board errors when an older CT1 lacks plant-health support", async () => {
    const adapter = new MdkV2Adapter(
      client({
        hashboardServiceGetContainerMap: vi.fn().mockResolvedValue({ data: { containerMap: { tanks: [] } } }),
        telemetryServiceGetContainerHealth: vi.fn().mockRejectedValue({ status: 404 }),
      }),
    );
    await expect(adapter.getErrors()).resolves.toEqual([]);
  });

  test.each([
    ["warning", { overTemperatureWarning: true }],
    ["critical", { overTemperatureFault: true }],
  ] as const)(
    "scopes PSU %s details to the owning module and clears them on refresh",
    async (severity, thermalFlags) => {
      const map = (active: boolean): V2GetContainerMapResponse => ({
        containerMap: {
          tanks: [
            {
              id: 1,
              modules: [1, 2].map((module) => ({
                id: module,
                slots: [1, 2].map((position) => ({
                  hashboard: {
                    macAddress: `board-${module}-${position}`,
                    moduleId: `T1-M0${module}`,
                    health: {
                      timestamp: new Date().toISOString(),
                      psuThermal: {
                        thermalStateValid: true,
                        thermalStateAgeMs: position * 10,
                        overTemperatureWarning: false,
                        overTemperatureFault: false,
                        ...(module === 1 && active ? thermalFlags : {}),
                      },
                    },
                  },
                })),
              })),
            },
          ],
        },
      });
      const getContainerMap = vi
        .fn()
        .mockResolvedValueOnce({ data: map(true) })
        .mockResolvedValueOnce({ data: map(false) });
      const adapter = new MdkV2Adapter(client({ hashboardServiceGetContainerMap: getContainerMap }), {
        deviceId: "ct1-a",
      });

      expect(await adapter.getErrors()).toEqual([
        expect.objectContaining({
          severity,
          component: {
            kind: "psu",
            id: "container:ct1-a:module:T1-M01:psu:1",
            owner: { kind: "module", id: "container:ct1-a:module:T1-M01" },
          },
          message: expect.stringMatching(/temperature/i),
        }),
      ]);
      expect(await adapter.getErrors()).toEqual([]);
    },
  );

  test("does not turn latched shutdown history or invalid PSU thermal state into active faults", async () => {
    const adapter = new MdkV2Adapter(
      client({
        hashboardServiceGetContainerMap: vi.fn().mockResolvedValue({
          data: {
            containerMap: {
              tanks: [
                {
                  id: 1,
                  modules: [
                    {
                      id: 1,
                      slots: [
                        {
                          hashboard: {
                            macAddress: "board-1",
                            moduleId: "T1-M01",
                            health: {
                              lastShutdownError: {
                                cause: V2HashboardErrorCause.HASHBOARD_ERROR_CAUSE_BOARD_OVER_TEMPERATURE,
                              },
                              psuThermal: {
                                thermalStateValid: false,
                                overTemperatureFault: true,
                                overTemperatureWarning: true,
                              },
                            },
                          },
                        },
                        { hashboard: { macAddress: "board-2", moduleId: "T1-M01" } },
                      ],
                    },
                  ],
                },
              ],
            },
          },
        }),
      }),
      { deviceId: "ct1-a" },
    );

    expect(await adapter.getErrors()).toEqual([]);
  });

  test("uses the freshest shared PSU thermal state when an older board report still has a warning", async () => {
    const adapter = new MdkV2Adapter(
      client({
        hashboardServiceGetContainerMap: vi.fn().mockResolvedValue({
          data: {
            containerMap: {
              tanks: [
                {
                  id: 1,
                  modules: [
                    {
                      id: 1,
                      slots: [100, 10].map((age) => ({
                        hashboard: {
                          macAddress: `board-${age}`,
                          moduleId: "T1-M01",
                          health: {
                            timestamp: new Date().toISOString(),
                            psuThermal: {
                              thermalStateAgeMs: age,
                              thermalStateValid: true,
                              overTemperatureWarning: age === 100,
                              overTemperatureFault: false,
                            },
                          },
                        },
                      })),
                    },
                  ],
                },
              ],
            },
          },
        }),
      }),
      { deviceId: "ct1-a" },
    );

    expect(await adapter.getErrors()).toEqual([]);
  });

  test("attributes requests while allowing an explicit caller actor to win", () => {
    const adapter = new MdkV2Adapter(client());
    expect(adapter.decorate()).toEqual({ headers: { "X-Frigate-Actor": "proto-os" } });
    expect(adapter.decorate({ headers: { "X-Frigate-Actor": "fleet-proxy", Trace: "abc" } })).toEqual({
      headers: { "X-Frigate-Actor": "fleet-proxy", Trace: "abc" },
    });
  });

  test("uses the canonical context device id without double-prefixing when no probe id was reported", async () => {
    const adapter = new MdkV2Adapter(
      client({
        hashboardServiceGetContainerMap: vi.fn().mockResolvedValue({ data: { containerMap: { tanks: [] } } }),
        miningServiceGetMiningStatus: vi.fn().mockResolvedValue({ data: {} }),
        telemetryServiceGetContainerHealth: vi.fn().mockResolvedValue({ data: { timestamp: "2026-09-02T12:00:00Z" } }),
      }),
    );

    const { hardware } = await adapter.getHardware({ deviceId: "device:ct1-context", profile: "ct1" });

    if (hardware.topology?.kind !== "container") throw new Error("expected container topology");
    expect(hardware.topology.deviceId).toBe("device:ct1-context");
    expect(hardware.topology.containerId).toBe("container:ct1-context");
  });

  test("uses the hardware context identity for subsequent component errors when the probe has no device ID", async () => {
    const adapter = new MdkV2Adapter(
      client({
        hashboardServiceGetContainerMap: vi.fn().mockResolvedValue({
          data: {
            containerMap: {
              tanks: [
                { id: 1, modules: [{ id: 1, slots: [{ hashboard: { serial: "HB-1", health: { errors: [{}] } } }] }] },
              ],
            },
          },
        }),
        miningServiceGetMiningStatus: vi.fn().mockResolvedValue({ data: {} }),
        telemetryServiceGetContainerHealth: vi.fn().mockResolvedValue({ data: {} }),
      }),
    );
    const { hardware } = await adapter.getHardware({ deviceId: "device:context-ct1", profile: "ct1" });
    const errors = await adapter.getErrors();
    expect(errors[0].component).toEqual([...hardware.hashboards.values()][0].ref);
  });

  test("forwards scoped power and module-voltage writes with actor attribution", async () => {
    const setScopedPower = vi.fn().mockResolvedValue(undefined);
    const setModuleFixedVoltage = vi.fn().mockResolvedValue({ data: {} });
    const adapter = new MdkV2Adapter(
      client({
        miningServiceSetPowerTargetScoped: setScopedPower,
        miningServiceSetModuleFixedVoltage: setModuleFixedVoltage,
      }),
    );

    await adapter.setScopedPowerTarget({ modules: [{ tank: 1, module: 2 }] }, 4_000, V2PLLAlgorithm.PLL_ALGORITHM_NONE);
    await adapter.setModuleFixedVoltage("container:ct1-a:module:T1-M02", 14_000);

    expect(setScopedPower).toHaveBeenCalledWith(
      {
        scope: { modules: [{ tank: 1, module: 2 }] },
        watts: 4_000,
        pllAlgorithm: V2PLLAlgorithm.PLL_ALGORITHM_NONE,
      },
      { headers: { "X-Frigate-Actor": "proto-os" } },
    );
    expect(setModuleFixedVoltage).toHaveBeenCalledWith(
      { moduleId: "T1-M02" },
      { millivolts: 14_000 },
      { headers: { "X-Frigate-Actor": "proto-os" } },
    );
  });

  test("forwards container controls and setpoints with actor attribution", async () => {
    const setControl = vi.fn().mockResolvedValue({ data: {} });
    const setSetpoint = vi.fn().mockResolvedValue({ data: {} });
    const adapter = new MdkV2Adapter(
      client({ powerServiceSetContainerControl: setControl, powerServiceSetContainerSetpoint: setSetpoint }),
    );

    await adapter.setContainerControl("dry_cooler_auto", true);
    await adapter.setContainerSetpoint("dry_cooler_auto_temp_c", 18.3);

    expect(setControl).toHaveBeenCalledWith(
      { name: "dry_cooler_auto" },
      { enabled: true },
      { headers: { "X-Frigate-Actor": "proto-os" } },
    );
    expect(setSetpoint).toHaveBeenCalledWith(
      { name: "dry_cooler_auto_temp_c" },
      { value: 18.3 },
      { headers: { "X-Frigate-Actor": "proto-os" } },
    );
  });

  test.each([
    [{ mainCircuitBreakerSupported: true, mainCircuitBreakerClosed: false }, { closed: false }],
    [{ mainCircuitBreakerSupported: true }, { closed: undefined }],
    [{ mainCircuitBreakerSupported: false, mainCircuitBreakerClosed: true }, undefined],
    [{ mainCircuitBreakerClosed: true }, undefined],
  ])("reads the dedicated breaker only when advertised: %j", async (data, expected) => {
    const adapter = new MdkV2Adapter(
      client({ powerServiceGetContainerControls: vi.fn().mockResolvedValue({ data: { supported: false, ...data } }) }),
    );
    const settings = await adapter.getContainerSettings();
    expect(settings.mainCircuitBreaker).toEqual(expected);
    expect(settings.controls).toEqual([]);
  });

  test("writes the dedicated breaker and accepts matching readback", async () => {
    const setBreaker = vi.fn().mockResolvedValue({ data: { closed: false, changed: true } });
    const adapter = new MdkV2Adapter(client({ powerServiceSetMainCircuitBreakerState: setBreaker }));
    await adapter.setMainCircuitBreakerState(false);
    expect(setBreaker).toHaveBeenCalledWith({ closed: false }, { headers: { "X-Frigate-Actor": "proto-os" } });
    // REST omits a false proto3 bool.
    setBreaker.mockResolvedValueOnce({ data: {} });
    await adapter.setMainCircuitBreakerState(false);
    // The omitted bool means open, even when the request was to close.
    setBreaker.mockResolvedValueOnce({ data: {} });
    await expect(adapter.setMainCircuitBreakerState(true)).rejects.toThrow("reports the breaker open");
  });

  test("reports breaker readback that differs from the request", async () => {
    const adapter = new MdkV2Adapter(
      client({ powerServiceSetMainCircuitBreakerState: vi.fn().mockResolvedValue({ data: { closed: true } }) }),
    );
    await expect(adapter.setMainCircuitBreakerState(false)).rejects.toThrow("reports the breaker closed");
  });

  const refusedCodes = new Set<number>([Code.InvalidArgument, Code.FailedPrecondition, Code.Unimplemented]);
  test.each(
    Object.values(Code)
      .filter((code): code is Code => typeof code === "number" && code !== Code.Unauthenticated)
      .map((code) => [Code[code], code] as const),
  )("classifies breaker failure code %s as refusal or unknown outcome", async (_name, code) => {
    const detail = "this node is not the container control primary";
    const adapter = new MdkV2Adapter(
      client({
        powerServiceSetMainCircuitBreakerState: vi
          .fn()
          .mockRejectedValue({ status: 400, error: { code, message: detail } }),
      }),
    );
    await expect(adapter.setMainCircuitBreakerState(true)).rejects.toThrow(
      refusedCodes.has(code)
        ? `The controller refused the request: ${detail}. The breaker was not changed.`
        : BREAKER_OUTCOME_UNKNOWN,
    );
  });

  test("treats a breaker network failure as an unknown outcome", async () => {
    const adapter = new MdkV2Adapter(
      client({ powerServiceSetMainCircuitBreakerState: vi.fn().mockRejectedValue(new TypeError("Failed to fetch")) }),
    );
    await expect(adapter.setMainCircuitBreakerState(true)).rejects.toThrow(BREAKER_OUTCOME_UNKNOWN);
  });

  test("leaves breaker authentication failures for token refresh", async () => {
    const unauthenticated = { status: 401, error: { code: 16, message: "token expired" } };
    const adapter = new MdkV2Adapter(
      client({ powerServiceSetMainCircuitBreakerState: vi.fn().mockRejectedValue(unauthenticated) }),
    );
    await expect(adapter.setMainCircuitBreakerState(true)).rejects.toBe(unauthenticated);
  });

  test.each([
    [
      { alarmMuteSupported: true, alarmResetSupported: false },
      { alarmMute: true, alarmReset: false },
    ],
    [
      { alarmMuteSupported: true, alarmResetSupported: true },
      { alarmMute: true, alarmReset: true },
    ],
    [
      { alarmMuteSupported: false, alarmResetSupported: true },
      { alarmMute: false, alarmReset: true },
    ],
    // Older controllers omit the flags: absence is never support.
    [{}, { alarmMute: false, alarmReset: false }],
  ])("reads alarm capability only when advertised: %j", async (data, expected) => {
    const adapter = new MdkV2Adapter(
      client({ powerServiceGetContainerControls: vi.fn().mockResolvedValue({ data: { supported: false, ...data } }) }),
    );
    expect(await adapter.getContainerSettings()).toMatchObject(expected);
  });

  describe.each([
    ["mute", "powerServiceMuteContainerAlarm", ALARM_MUTE_OUTCOME_UNKNOWN],
    ["reset", "powerServiceResetContainerAlarm", ALARM_RESET_OUTCOME_UNKNOWN],
  ] as const)("%s container alarm", (action, method, outcomeUnknown) => {
    const run = (adapter: MdkV2Adapter, params?: { signal?: AbortSignal }) =>
      action === "mute" ? adapter.muteContainerAlarm(params) : adapter.resetContainerAlarm(params);

    test("sends one command with the actor header and no readback", async () => {
      const write = vi.fn().mockResolvedValue({ data: {} });
      const other = vi.fn();
      const adapter = new MdkV2Adapter(
        client({
          [method]: write,
          [method === "powerServiceMuteContainerAlarm"
            ? "powerServiceResetContainerAlarm"
            : "powerServiceMuteContainerAlarm"]: other,
        }),
      );
      await expect(run(adapter)).resolves.toBeUndefined();
      expect(write).toHaveBeenCalledExactlyOnceWith({}, { headers: { "X-Frigate-Actor": "proto-os" } });
      expect(other).not.toHaveBeenCalled();
    });

    const refusedCodes = new Set<number>([Code.InvalidArgument, Code.FailedPrecondition, Code.Unimplemented]);
    test.each(
      Object.values(Code)
        .filter((code): code is Code => typeof code === "number" && code !== Code.Unauthenticated)
        .map((code) => [Code[code], code] as const),
    )("classifies failure code %s as refusal or unknown outcome without retrying", async (_name, code) => {
      const detail = "this node is not the container control primary";
      const write = vi.fn().mockRejectedValue({ status: 400, error: { code, message: detail } });
      const adapter = new MdkV2Adapter(client({ [method]: write }));
      const failure = await run(adapter).catch((error) => error);
      expect(failure).toBeInstanceOf(Error);
      expect(failure.message).toBe(
        refusedCodes.has(code)
          ? `The controller refused the request: ${detail}. The alarm state was not changed.`
          : outcomeUnknown,
      );
      expect(failure.writeOutcome).toBe(refusedCodes.has(code) ? "refused" : "unknown");
      expect(write).toHaveBeenCalledOnce();
    });

    test("treats a network failure as an unknown outcome", async () => {
      const write = vi.fn().mockRejectedValue(new TypeError("Failed to fetch"));
      const adapter = new MdkV2Adapter(client({ [method]: write }));
      await expect(run(adapter)).rejects.toThrow(outcomeUnknown);
      expect(write).toHaveBeenCalledOnce();
    });

    test("leaves authentication failures for token refresh", async () => {
      const unauthenticated = { status: 401, error: { code: 16, message: "token expired" } };
      const adapter = new MdkV2Adapter(client({ [method]: vi.fn().mockRejectedValue(unauthenticated) }));
      await expect(run(adapter)).rejects.toBe(unauthenticated);
    });

    test("rethrows an aborted request untouched", async () => {
      const controller = new AbortController();
      const abort = new DOMException("The operation was aborted.", "AbortError");
      const write = vi.fn().mockImplementation(() => {
        controller.abort();
        return Promise.reject(abort);
      });
      const adapter = new MdkV2Adapter(client({ [method]: write }));
      await expect(run(adapter, { signal: controller.signal })).rejects.toBe(abort);
    });
  });

  describe("dry cooler fan reversal", () => {
    test.each([
      [{}, undefined],
      [
        { dryCoolerFanReverseSupported: false, dryCoolerFanReverse: { state: "DRY_COOLER_FAN_REVERSE_STATE_STOPPED" } },
        undefined,
      ],
      [
        {
          dryCoolerFanReverseSupported: true,
          dryCoolerFanReverse: { state: "DRY_COOLER_FAN_REVERSE_STATE_IN_PROGRESS", durationMinutes: 6 },
        },
        { status: { state: "inProgress", durationMinutes: 6 } },
      ],
      [
        { dryCoolerFanReverseSupported: true, dryCoolerFanReverse: { state: "DRY_COOLER_FAN_REVERSE_STATE_FINISHED" } },
        { status: { state: "finished" } },
      ],
      [
        {
          dryCoolerFanReverseSupported: true,
          dryCoolerFanReverse: { state: "DRY_COOLER_FAN_REVERSE_STATE_UNKNOWN", durationMinutes: 0 },
        },
        { status: { state: "unknown" } },
      ],
      [{ dryCoolerFanReverseSupported: true }, { status: undefined }],
    ])("reads the procedure only when advertised: %j", async (data, expected) => {
      const adapter = new MdkV2Adapter(
        client({
          powerServiceGetContainerControls: vi.fn().mockResolvedValue({ data: { supported: false, ...data } }),
        }),
      );
      expect((await adapter.getContainerSettings()).dryCoolerFanReversal).toEqual(expected);
    });

    test("sends one fan reversal command with the actor header and returns the terminal state", async () => {
      const write = vi.fn().mockResolvedValue({
        data: { status: { state: "DRY_COOLER_FAN_REVERSE_STATE_FINISHED", durationMinutes: 4 } },
      });
      const control = vi.fn();
      const adapter = new MdkV2Adapter(
        client({ powerServiceRunDryCoolerFanReverse: write, powerServiceSetContainerControl: control }),
      );
      await expect(adapter.runDryCoolerFanReversal(4)).resolves.toEqual({ state: "finished", durationMinutes: 4 });
      expect(write).toHaveBeenCalledExactlyOnceWith(
        { durationMinutes: 4 },
        { headers: { "X-Frigate-Actor": "proto-os" } },
      );
      expect(control).not.toHaveBeenCalled();
    });

    test("reports a missing terminal state as unknown", async () => {
      const adapter = new MdkV2Adapter(
        client({ powerServiceRunDryCoolerFanReverse: vi.fn().mockResolvedValue({ data: {} }) }),
      );
      await expect(adapter.runDryCoolerFanReversal(3)).resolves.toEqual({ state: "unknown" });
    });

    test.each([0, 2, 11, 4.5, Number.NaN])("refuses duration %s without sending anything", async (minutes) => {
      const write = vi.fn();
      const adapter = new MdkV2Adapter(client({ powerServiceRunDryCoolerFanReverse: write }));
      const failure = await adapter.runDryCoolerFanReversal(minutes).catch((error) => error);
      expect(failure.message).toBe("Choose a whole number of minutes from 3 to 10. Nothing was sent.");
      expect(failure.writeOutcome).toBe("refused");
      expect(write).not.toHaveBeenCalled();
    });

    const refusedCodes = new Set<number>([Code.InvalidArgument, Code.FailedPrecondition, Code.Unimplemented]);
    test.each(
      Object.values(Code)
        .filter((code): code is Code => typeof code === "number" && code !== Code.Unauthenticated)
        .map((code) => [Code[code], code] as const),
    )("classifies fan reversal failure code %s as refusal or unknown outcome without retrying", async (_name, code) => {
      const detail = "a dry-cooler fan reversal is already in progress";
      const write = vi.fn().mockRejectedValue({ status: 400, error: { code, message: detail } });
      const adapter = new MdkV2Adapter(client({ powerServiceRunDryCoolerFanReverse: write }));
      const failure = await adapter.runDryCoolerFanReversal(5).catch((error) => error);
      expect(failure.message).toBe(
        refusedCodes.has(code)
          ? `The controller refused the request: ${detail}. The fan reversal did not start.`
          : FAN_REVERSAL_OUTCOME_UNKNOWN,
      );
      expect(failure.writeOutcome).toBe(refusedCodes.has(code) ? "refused" : "unknown");
      expect(write).toHaveBeenCalledOnce();
    });

    test("treats a fan reversal network failure as an unknown outcome", async () => {
      const adapter = new MdkV2Adapter(
        client({ powerServiceRunDryCoolerFanReverse: vi.fn().mockRejectedValue(new TypeError("Failed to fetch")) }),
      );
      await expect(adapter.runDryCoolerFanReversal(5)).rejects.toThrow(FAN_REVERSAL_OUTCOME_UNKNOWN);
    });

    test("leaves fan reversal authentication failures for token refresh", async () => {
      const unauthenticated = { status: 401, error: { code: 16, message: "token expired" } };
      const adapter = new MdkV2Adapter(
        client({ powerServiceRunDryCoolerFanReverse: vi.fn().mockRejectedValue(unauthenticated) }),
      );
      await expect(adapter.runDryCoolerFanReversal(5)).rejects.toBe(unauthenticated);
    });
  });

  test.each([
    V2PlantWriteConfirmationState.PLANT_WRITE_CONFIRMATION_STATE_MISMATCH,
    V2PlantWriteConfirmationState.PLANT_WRITE_CONFIRMATION_STATE_UNAVAILABLE,
    V2PlantWriteConfirmationState.PLANT_WRITE_CONFIRMATION_STATE_UNSPECIFIED,
  ])("does not report unconfirmed container writes as applied: %s", async (state) => {
    const adapter = new MdkV2Adapter(
      client({
        powerServiceSetContainerControl: vi.fn().mockResolvedValue({ data: { confirmation: { state } } }),
        powerServiceSetContainerSetpoint: vi.fn().mockResolvedValue({ data: { confirmation: { state } } }),
      }),
    );
    await expect(adapter.setContainerControl("coolant_pump", false)).rejects.toThrow(/readback/);
    await expect(adapter.setContainerSetpoint("coolant_pump_speed_hz", 45)).rejects.toThrow(/readback/);
  });

  test("accepts independently confirmed controller writes", async () => {
    const confirmation = { state: V2PlantWriteConfirmationState.PLANT_WRITE_CONFIRMATION_STATE_CONFIRMED };
    const adapter = new MdkV2Adapter(
      client({
        powerServiceSetContainerControl: vi.fn().mockResolvedValue({ data: { confirmation } }),
        powerServiceSetContainerSetpoint: vi.fn().mockResolvedValue({ data: { confirmation } }),
      }),
    );
    await expect(adapter.setContainerControl("coolant_pump", false)).resolves.toBeUndefined();
    await expect(adapter.setContainerSetpoint("coolant_pump_speed_hz", 45)).resolves.toBeUndefined();
  });

  test("uses the generated miner-wide target-power endpoints", async () => {
    const setTargetPower = vi.fn().mockResolvedValue({ data: {} });
    const getTargetPower = vi.fn().mockResolvedValue({
      data: {
        watts: 11_500,
        defaultWatts: 10_000,
        minimumWatts: 8_000,
        maximumWatts: 13_000,
        performanceMode: V2PerformanceMode.PERFORMANCE_MODE_MAXIMUM_HASHRATE,
        balanceBays: true,
        hashOnDisconnect: false,
      },
    });
    const adapter = new MdkV2Adapter(
      client({ miningServiceSetTargetPower: setTargetPower, miningServiceGetTargetPower: getTargetPower }),
    );

    const target = await adapter.updateMiningTarget({
      valueWatts: 11_500,
      performanceMode: "maximumHashrate",
      balanceBays: true,
      hashOnDisconnect: false,
    });

    expect(setTargetPower).toHaveBeenCalledWith(
      {
        watts: 11_500,
        performanceMode: V2PerformanceMode.PERFORMANCE_MODE_MAXIMUM_HASHRATE,
        balanceBays: true,
        hashOnDisconnect: false,
      },
      { headers: { "X-Frigate-Actor": "proto-os" } },
    );
    expect(target).toMatchObject({
      valueWatts: 11_500,
      defaultWatts: 10_000,
      boundsWatts: { min: 8_000, max: 13_000 },
      performanceMode: "maximumHashrate",
    });
  });

  test("combines configured pools with their runtime diagnostics", async () => {
    const listPools = vi.fn().mockResolvedValue({
      data: { pools: [{ id: "1", url: "stratum+tcp://primary", priority: 0, enabled: true }] },
    });
    const getPoolDiagnostics = vi.fn().mockResolvedValue({
      data: { pools: [{ poolId: "1", connState: V2PoolConnState.POOL_CONN_STATE_ACTIVE }] },
    });
    const adapter = new MdkV2Adapter(
      client({ poolServiceListPools: listPools, poolServiceGetPoolDiagnostics: getPoolDiagnostics }),
    );

    await expect(adapter.getPools()).resolves.toEqual([
      expect.objectContaining({ id: "pool:1", url: "stratum+tcp://primary", status: "Active" }),
    ]);
    expect(listPools).toHaveBeenCalledWith({ headers: { "X-Frigate-Actor": "proto-os" } });
    expect(getPoolDiagnostics).toHaveBeenCalledWith({}, { headers: { "X-Frigate-Actor": "proto-os" } });
  });

  test("requests retained pool results only through the opt-in method and keeps exact pool IDs", async () => {
    const getPoolDiagnostics = vi.fn().mockResolvedValue({
      data: {
        lastRecordedShares: [
          {
            poolId: "9007199254740993",
            resultAt: "2026-09-29T02:00:00Z",
            accepted: false,
            assignedDifficulty: "9007199254740993",
            rejectReason: "stale_job",
          },
          { poolId: "2", resultAt: "2026-09-29T02:01:00Z", accepted: false, rejectReason: "submit_error" },
        ],
      },
    });
    const adapter = new MdkV2Adapter(client({ poolServiceGetPoolDiagnostics: getPoolDiagnostics }));

    await expect(adapter.getPoolRecordedShares()).resolves.toEqual({
      "pool:9007199254740993": {
        resultAtMs: Date.parse("2026-09-29T02:00:00Z"),
        assignedDifficulty: "9007199254740993",
        outcome: "rejected",
      },
      "pool:2": {
        resultAtMs: Date.parse("2026-09-29T02:01:00Z"),
        assignedDifficulty: undefined,
        outcome: "submitError",
      },
    });
    expect(getPoolDiagnostics).toHaveBeenCalledWith(
      { includeLastRecordedShares: true },
      { headers: { "X-Frigate-Actor": "proto-os" } },
    );
    getPoolDiagnostics.mockResolvedValueOnce({ data: {} });
    await expect(adapter.getPoolRecordedShares()).resolves.toEqual({});
    getPoolDiagnostics.mockRejectedValueOnce({ status: 400 });
    await expect(adapter.getPoolRecordedShares()).resolves.toEqual({});
    getPoolDiagnostics.mockRejectedValueOnce({ status: 503 });
    await expect(adapter.getPoolRecordedShares()).rejects.toMatchObject({ status: 503 });
  });

  test("does not fetch the container map for miner-only telemetry", async () => {
    const getContainerMap = vi.fn();
    const getMiningStatus = vi.fn().mockResolvedValue({
      data: {
        hashrate: 806.2,
        power: 11_500,
        activeBoards: 288,
        totalBoards: 288,
        mining: true,
        operatingState: V2MiningOperatingState.MINING_OPERATING_STATE_MINING,
      },
    });
    const getContainerHealth = vi.fn().mockResolvedValue({
      data: { timestamp: "2026-09-02T12:00:00Z", plant: { facilityPowerW: 12_000 } },
    });
    const adapter = new MdkV2Adapter(
      client({
        hashboardServiceGetContainerMap: getContainerMap,
        miningServiceGetMiningStatus: getMiningStatus,
        telemetryServiceGetContainerHealth: getContainerHealth,
      }),
      { deviceId: "ct1-a" },
    );

    const telemetry = await adapter.getCurrentTelemetry(["miner"]);

    expect(getContainerMap).not.toHaveBeenCalled();
    expect(telemetry.rollupsByEntity.get(ROOT_MODULE_KEY)).toMatchObject({
      hashrate: { latest: { value: 806.2, units: "TH/s" } },
      power: { latest: { value: 11_500, units: "W" } },
      miningStatus: "mining",
      boardCount: 288,
      onlineBoardCount: 288,
    });
    expect(telemetry.plant.get("container:ct1-a:plant" as never)).toMatchObject({
      facilityPower: { latest: { value: 12_000, units: "W" } },
    });
  });

  test("starts a module run-in with the generated client and actor attribution", async () => {
    const startModuleRunIn = vi.fn().mockResolvedValue({
      data: { taskId: "task-1", moduleId: "T1-M02", status: "HASHBOARD_RUN_IN_STATUS_QUEUED" },
    });
    const adapter = new MdkV2Adapter(client({ runInServiceStartModuleRunIn: startModuleRunIn }));

    const result = await adapter.startModuleRunIn("container:ct1-a:module:T1-M02", {
      taskId: "task-1",
      duration: "1800s",
      sampleInterval: "10s",
      boardPowerTargetWatts: 5_000,
      stopMiningOnFinish: true,
    });

    expect(startModuleRunIn).toHaveBeenCalledWith(
      { moduleId: "T1-M02", taskId: "task-1" },
      {
        sampleInterval: "10s",
        tuningSweep: {
          dwellDuration: "1800s",
          powerTarget: { startPowerTargetWatts: 5_000, endPowerTargetWatts: 5_000, stepPowerTargetWatts: 1 },
        },
        stopMiningOnFinish: true,
      },
      { headers: { "X-Frigate-Actor": "proto-os" } },
    );
    expect(result).toMatchObject({ taskId: "task-1", moduleId: "T1-M02" });
  });

  test("queries and normalizes aggregate historical telemetry", async () => {
    const queryTimeSeries = vi.fn().mockImplementation(({ metric }) => {
      const value = metric === "TIME_SERIES_METRIC_HASHRATE" ? 100 : metric === "TIME_SERIES_METRIC_POWER" ? 1_500 : 65;
      return Promise.resolve({
        data: {
          metric,
          buckets: [{ time: "2026-09-02T11:00:00Z", avg: value, min: value - 1, max: value + 1, count: "10" }],
        },
      });
    });
    const adapter = new MdkV2Adapter(client({ telemetryServiceQueryTimeSeries: queryTimeSeries }), {
      deviceId: "ct1-a",
    });

    const telemetry = await adapter.getTimeSeries({
      startTime: "2026-09-02T11:00:00Z",
      duration: "PT1H",
      interval: "PT5M",
      aggregation: "mean",
      levels: [{ type: "miner", fields: ["hashrate", "power", "efficiency", "temperature"] }],
    });

    expect(queryTimeSeries).toHaveBeenCalledTimes(3);
    expect(queryTimeSeries).toHaveBeenCalledWith(
      expect.objectContaining({
        "range.start": "2026-09-02T11:00:00Z",
        "range.end": "2026-09-02T12:00:00.000Z",
        bucketSize: "BUCKET_SIZE_5M",
      }),
      { headers: { "X-Frigate-Actor": "proto-os" } },
    );
    expect(telemetry.rollupsByEntity.get(ROOT_MODULE_KEY)).toMatchObject({
      hashrate: { timeSeries: { points: [{ value: 100 }], bucketSizeMs: 300_000 } },
      power: { timeSeries: { points: [{ value: 1_500 }] } },
      efficiency: { timeSeries: { points: [{ value: 15, timestampMs: Date.parse("2026-09-02T11:00:00Z") }] } },
      temperature: { timeSeries: { points: [{ value: 65 }] } },
    });
  });

  test("uses the closest supported bucket for the shared 48-hour interval", async () => {
    const queryTimeSeries = vi.fn().mockResolvedValue({
      data: { buckets: [{ time: "2026-09-02T11:00:00Z", avg: 100, count: "10" }] },
    });
    const adapter = new MdkV2Adapter(client({ telemetryServiceQueryTimeSeries: queryTimeSeries }));

    const telemetry = await adapter.getTimeSeries({
      startTime: "2026-08-31T12:00:00Z",
      duration: "PT48H",
      interval: "PT30M",
      levels: [{ type: "miner", fields: ["hashrate"] }],
    });

    expect(queryTimeSeries).toHaveBeenCalledWith(
      expect.objectContaining({ bucketSize: "BUCKET_SIZE_15M" }),
      expect.anything(),
    );
    expect(telemetry.rollupsByEntity.get(ROOT_MODULE_KEY)?.hashrate?.timeSeries?.bucketSizeMs).toBe(900_000);
  });

  test("queries selected hashboard histories by v2 identifier", async () => {
    const getContainerMap = vi.fn().mockResolvedValue({
      data: {
        containerMap: {
          tanks: [
            {
              id: 1,
              modules: [
                {
                  id: 1,
                  slots: [
                    { hashboard: { macAddress: "26:B0:3F:F0:D7:91" } },
                    { hashboard: { macAddress: "26:B0:3F:F0:D7:92" } },
                  ],
                },
              ],
            },
          ],
        },
      },
    });
    const queryTimeSeries = vi.fn().mockImplementation(({ metric, identifier }) =>
      Promise.resolve({
        data: {
          metric,
          buckets: [
            {
              time: "2026-09-02T11:00:00Z",
              avg: metric === "TIME_SERIES_METRIC_HASHRATE" ? 2 : 30,
              count: "10",
            },
          ],
          identifier,
        },
      }),
    );
    const adapter = new MdkV2Adapter(
      client({ hashboardServiceGetContainerMap: getContainerMap, telemetryServiceQueryTimeSeries: queryTimeSeries }),
      { deviceId: "ct1-a" },
    );

    const telemetry = await adapter.getTimeSeries({
      startTime: "2026-09-02T11:00:00Z",
      duration: "PT1H",
      interval: "PT5M",
      levels: [{ type: "hashboard", indexes: [1], fields: ["hashrate", "power", "efficiency"] }],
    });

    expect(queryTimeSeries).toHaveBeenCalledTimes(2);
    expect(queryTimeSeries).toHaveBeenCalledWith(expect.objectContaining({ identifier: "26:B0:3F:F0:D7:92" }), {
      headers: { "X-Frigate-Actor": "proto-os" },
    });
    expect(telemetry.hashboards.has("mac:26:B0:3F:F0:D7:91" as never)).toBe(false);
    expect(telemetry.hashboards.get("mac:26:B0:3F:F0:D7:92" as never)).toMatchObject({
      hashrate: { timeSeries: { points: [{ value: 2 }] } },
      efficiency: { timeSeries: { points: [{ value: 15 }] } },
    });
  });

  test("caches selected hashboard histories between polling intervals", async () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-09-02T12:00:00Z"));
    const getContainerMap = vi.fn().mockResolvedValue({
      data: {
        containerMap: {
          tanks: [{ id: 1, modules: [{ id: 1, slots: [{ hashboard: { macAddress: "26:B0:3F:F0:D7:92" } }] }] }],
        },
      },
    });
    const queryTimeSeries = vi.fn().mockResolvedValue({
      data: {
        buckets: [{ time: "2026-09-02T11:00:00Z", avg: 2, count: "10" }],
      },
    });
    const adapter = new MdkV2Adapter(
      client({ hashboardServiceGetContainerMap: getContainerMap, telemetryServiceQueryTimeSeries: queryTimeSeries }),
      { deviceId: "ct1-a" },
    );
    const request = (startTime: string) => ({
      startTime,
      duration: "PT1H",
      interval: "PT5M",
      levels: [{ type: "hashboard" as const, indexes: [0], fields: ["hashrate" as const, "power" as const] }],
    });

    await adapter.getTimeSeries(request("2026-09-02T11:00:00Z"));
    await adapter.getTimeSeries(request("2026-09-02T11:00:30Z"));
    await adapter.getTimeSeries(request("2026-09-02T11:04:59Z"));

    expect(getContainerMap).toHaveBeenCalledTimes(3);
    expect(queryTimeSeries).toHaveBeenCalledTimes(2);

    await adapter.getTimeSeries(request("2026-09-02T11:05:01Z"));

    expect(getContainerMap).toHaveBeenCalledTimes(4);
    expect(queryTimeSeries).toHaveBeenCalledTimes(4);

    vi.setSystemTime(new Date("2026-09-02T12:05:01Z"));

    await adapter.getTimeSeries(request("2026-09-02T11:05:30Z"));

    expect(getContainerMap).toHaveBeenCalledTimes(5);
    expect(queryTimeSeries).toHaveBeenCalledTimes(6);
  });

  test.each([
    ["hashrate", 289],
    ["power", 289],
    ["temperature", 289],
    ["efficiency", 578],
  ] as const)("limits a full container's %s history to %i cold requests", async (field, expectedRequests) => {
    const boardCount = 288;
    const queryTimeSeries = vi.fn().mockResolvedValue({ data: { buckets: [] } });
    const adapter = new MdkV2Adapter(
      client({
        telemetryServiceQueryTimeSeries: queryTimeSeries,
        hashboardServiceGetContainerMap: vi.fn().mockResolvedValue({
          data: {
            containerMap: {
              tanks: [
                {
                  id: 1,
                  modules: [
                    {
                      id: 1,
                      slots: Array.from({ length: boardCount }, (_, index) => ({
                        hashboard: { serial: `board-${index}` },
                      })),
                    },
                  ],
                },
              ],
            },
          },
        }),
      }),
      { deviceId: "ct1-a" },
    );

    const query = {
      startTime: "2026-09-02T11:00:00Z",
      duration: "PT1H",
      interval: "PT5M",
    };
    await Promise.all([
      adapter.getTimeSeries({ ...query, levels: [{ type: "miner", fields: [field] }] }),
      adapter.getTimeSeries({
        ...query,
        levels: [{ type: "hashboard", fields: [field], indexes: Array.from({ length: boardCount }, (_, i) => i) }],
      }),
    ]);

    expect(queryTimeSeries).toHaveBeenCalledTimes(expectedRequests);
    const queriedMetrics = new Set(queryTimeSeries.mock.calls.map(([query]) => query.metric));
    expect(queriedMetrics.size).toBe(field === "efficiency" ? 2 : 1);
  });

  test("returns CT1 plant fans from the cooling-status adapter method", async () => {
    const getContainerHealth = vi.fn().mockResolvedValue({
      data: { coolingFans: [{ componentId: "dry-cooler-1", powerW: 400, speedPercent: 75 }] },
    });
    const adapter = new MdkV2Adapter(client({ telemetryServiceGetContainerHealth: getContainerHealth }), {
      deviceId: "ct1-a",
    });

    await expect(adapter.getCoolingStatus()).resolves.toMatchObject({
      mode: "unknown",
      fans: [
        {
          componentId: "container:ct1-a:fan:dry-cooler-1",
          power: { latest: { value: 400, units: "W" } },
          speedPercent: { latest: { value: 75, units: "%" } },
        },
      ],
    });
    expect(getContainerHealth).toHaveBeenCalledWith({}, { headers: { "X-Frigate-Actor": "proto-os" } });
  });

  test("rejects unsupported granular histories instead of returning a container aggregate", async () => {
    const adapter = new MdkV2Adapter(client());

    await expect(
      adapter.getTimeSeries({
        startTime: "2026-09-02T11:00:00Z",
        interval: "PT5M",
        levels: [{ type: "asic", fields: ["hashrate"] }],
      }),
    ).rejects.toThrow("asic time-series telemetry is not supported");
  });

  test("requires explicit hashboard indexes to avoid querying every CT1 board", async () => {
    const queryTimeSeries = vi.fn();
    const adapter = new MdkV2Adapter(client({ telemetryServiceQueryTimeSeries: queryTimeSeries }));

    await expect(
      adapter.getTimeSeries({
        startTime: "2026-09-02T11:00:00Z",
        interval: "PT5M",
        levels: [{ type: "hashboard", fields: ["hashrate"] }],
      }),
    ).rejects.toThrow("require explicit zero-based indexes");
    expect(queryTimeSeries).not.toHaveBeenCalled();
  });

  describe("outlet switches", () => {
    test("are not offered on the REST client, which Fleet's miner proxy does not forward them for", () => {
      const adapter = new MdkV2Adapter(client({ powerServiceSetPowerFeedState: vi.fn() }));
      expect(adapter.setPowerFeedState).toBeUndefined();
      expect(adapter.getActivePowerRecoveryCycle).toBeUndefined();
    });

    test("read no recovery cycle from firmware without the read, and throw other failures", async () => {
      const read = vi.fn().mockRejectedValueOnce({ error: { code: Code.Unimplemented } });
      const adapter = new MdkV2Adapter(
        client({ powerServiceGetActivePowerRecoveryCycle: read, telemetryServiceFollowAsicHealth: vi.fn() }),
      );
      await expect(adapter.getActivePowerRecoveryCycle!()).resolves.toBeNull();
      read.mockRejectedValueOnce({ error: { code: Code.Unavailable } });
      await expect(adapter.getActivePowerRecoveryCycle!()).rejects.toBeDefined();
    });
  });

  describe("controller logs and audit trail", () => {
    test("are only offered when the client can bound the log stream", () => {
      const adapter = new MdkV2Adapter(client({ systemServiceListAuditEvents: vi.fn() }));
      expect(adapter.getControllerLogs).toBeUndefined();
      expect(adapter.listAuditEvents).toBeUndefined();
    });

    test("reads a log tail with controller identity, attribution and coverage", async () => {
      const readLogTail = vi.fn().mockResolvedValue({
        entries: [
          { timestamp: "2026-11-13T10:00:00Z", level: "LOG_LEVEL_WARNING", component: "pool", message: "stale job" },
          { timestamp: "", level: "LOG_LEVEL_ERROR", component: "", message: "no time" },
        ],
      });
      const adapter = new MdkV2Adapter(
        client({
          systemServiceReadLogTail: readLogTail,
          systemServiceListAuditEvents: vi.fn(),
          systemServiceGetSystemStatus: vi.fn().mockResolvedValue({ data: { status: { serverId: "ct1-a" } } }),
        }),
      );

      const snapshot = await adapter.getControllerLogs!({ limit: 2, minSeverity: "warn", component: "pool" });

      expect(readLogTail).toHaveBeenCalledWith(
        { tail: 2, level: "LOG_LEVEL_WARNING", component: "pool" },
        { headers: { "X-Frigate-Actor": "proto-os" } },
      );
      expect(snapshot).toMatchObject({
        entries: [
          { timestamp: "2026-11-13T10:00:00Z", severity: "warn", component: "pool", message: "stale job" },
          { timestamp: undefined, severity: "error", component: "", message: "no time" },
        ],
        limit: 2,
        coverage: { state: "limit-reached" },
        controllerId: "ct1-a",
      });
    });

    test("marks an interrupted tail and still returns logs when identity is unavailable", async () => {
      const adapter = new MdkV2Adapter(
        client({
          systemServiceReadLogTail: vi.fn().mockResolvedValue({
            entries: [{ level: "LOG_LEVEL_INFO", component: "power", message: "ok" }],
            interruption: "log stream reset by controller",
          }),
          systemServiceListAuditEvents: vi.fn(),
          systemServiceGetSystemStatus: vi.fn().mockRejectedValue(new Error("status unavailable")),
        }),
      );

      const snapshot = await adapter.getControllerLogs!({ limit: 1000 });

      expect(snapshot.coverage).toEqual({ state: "interrupted", reason: "log stream reset by controller" });
      expect(snapshot.controllerId).toBeUndefined();
      expect(snapshot.entries).toHaveLength(1);
    });

    test("returns logs without waiting on a stalled identity lookup, and reports a silent controller", async () => {
      vi.useFakeTimers();
      try {
        const adapter = new MdkV2Adapter(
          client({
            systemServiceReadLogTail: vi.fn().mockResolvedValue({ entries: [], noResponse: true }),
            systemServiceListAuditEvents: vi.fn(),
            systemServiceGetSystemStatus: vi.fn(
              (params?: { signal?: AbortSignal | null }) =>
                new Promise<never>((_, reject) =>
                  params?.signal?.addEventListener("abort", () => reject(params.signal?.reason)),
                ),
            ),
          }),
        );

        const pending = adapter.getControllerLogs!({ limit: 1000 });
        await vi.advanceTimersByTimeAsync(LOG_TAIL_DEADLINE_MS);
        const snapshot = await pending;

        expect(snapshot.coverage).toEqual({ state: "no-response" });
        expect(snapshot.controllerId).toBeUndefined();
      } finally {
        vi.useRealTimers();
      }
    });

    test("fails an audit read the controller never answers instead of waiting forever", async () => {
      vi.useFakeTimers();
      try {
        const adapter = new MdkV2Adapter(
          client({
            systemServiceReadLogTail: vi.fn(),
            systemServiceListAuditEvents: vi.fn(
              (_query: unknown, params?: { signal?: AbortSignal | null }) =>
                new Promise<never>((_, reject) =>
                  params?.signal?.addEventListener("abort", () => reject(params.signal?.reason)),
                ),
            ),
          }),
        );

        const pending = adapter.listAuditEvents!({
          start: "2026-11-12T10:00:00Z",
          end: "2026-11-13T10:00:00Z",
          limit: 1,
        });
        pending.catch(() => undefined);
        await vi.advanceTimersByTimeAsync(AUDIT_READ_TIMEOUT_MS);

        await expect(pending).rejects.toThrow("The controller did not respond within 10 seconds.");
        await expect(pending).rejects.not.toSatisfy(isAbortError);
      } finally {
        vi.useRealTimers();
      }
    });

    test("lists audit events newest first with attribution and a full-page marker", async () => {
      const listAuditEvents = vi.fn().mockResolvedValue({
        data: {
          events: [
            {
              id: "7",
              time: "2026-11-13T10:00:00Z",
              actor: "operator@bridge",
              source: "rest:10.0.0.2:443",
              node: "ct1-a",
              action: "SetBreaker",
              target: "breaker-1",
              result: "error",
              error: "interlock",
              detailsJson: '{"state":"open"}',
            },
          ],
        },
      });
      const adapter = new MdkV2Adapter(
        client({ systemServiceReadLogTail: vi.fn(), systemServiceListAuditEvents: listAuditEvents }),
      );

      const page = await adapter.listAuditEvents!({
        start: "2026-11-12T10:00:00Z",
        end: "2026-11-13T10:00:00Z",
        limit: 1,
        result: "error",
      });

      expect(listAuditEvents).toHaveBeenCalledWith(
        { "range.start": "2026-11-12T10:00:00Z", "range.end": "2026-11-13T10:00:00Z", limit: 1, result: "error" },
        expect.objectContaining({ headers: { "X-Frigate-Actor": "proto-os" }, signal: expect.any(AbortSignal) }),
      );
      expect(page).toMatchObject({
        events: [
          {
            id: "7",
            actor: "operator@bridge",
            source: "rest:10.0.0.2:443",
            node: "ct1-a",
            result: "error",
            error: "interlock",
            details: '{"state":"open"}',
          },
        ],
        limit: 1,
        limitReached: true,
      });
    });
  });
});
