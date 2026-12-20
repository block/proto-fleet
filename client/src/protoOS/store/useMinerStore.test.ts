import { beforeEach, describe, expect, test, vi } from "vitest";

import {
  asComponentId,
  asDeviceId,
  asHashboardId,
  asResourceKey,
  type HashboardTelemetry,
  type MetricUnit,
  ROOT_MODULE_KEY,
} from "./contract";
import useMinerStore from "./useMinerStore";
import { createEmptyTelemetryState } from "./utils/createEmptyTelemetryState";
import { getFanId, getPsuId } from "./utils/entityIds";
import { getAsicId } from "./utils/getAsicId";
import { seedFanTelemetry, seedHardware, seedHashboards, seedPsuTelemetry } from "@/protoOS/tests/seedMinerStore";

const systemInfo = (model: string, deviceType: "rig" | "container" = "rig") => ({
  identity: {
    deviceId: asDeviceId(`device:${model || "unknown"}`),
    deviceType,
    adapterId: "mdk-v1" as const,
    model,
    productName: deviceType === "container" ? "Proto CU1" : "Proto Rig",
    macAddresses: [],
  },
  moduleModel: deviceType === "container" ? ("ct1" as const) : ("r2" as const),
});

describe("flow unit preference", () => {
  beforeEach(() => {
    localStorage.clear();
    useMinerStore.getState().ui.setFlowUnit("GPM");
  });

  test("defaults to gallons per minute", () => {
    expect(useMinerStore.getInitialState().ui.flowUnit).toBe("GPM");
  });

  test.each(["GPM", "L/min"] as const)("persists and restores %s across reloads and device switches", async (unit) => {
    useMinerStore.getState().ui.setFlowUnit(unit);
    const saved = localStorage.getItem("proto-ui-preferences")!;
    expect(JSON.parse(saved).state.ui.flowUnit).toBe(unit);
    useMinerStore.getState().ui.setFlowUnit(unit === "GPM" ? "L/min" : "GPM");
    localStorage.setItem("proto-ui-preferences", saved);
    await useMinerStore.persist.rehydrate();
    expect(useMinerStore.getState().ui.flowUnit).toBe(unit);
    useMinerStore.getState().resetDeviceData();
    expect(useMinerStore.getState().ui.flowUnit).toBe(unit);
  });

  test.each([undefined, "invalid"])("uses GPM when a saved preference is %s", async (flowUnit) => {
    useMinerStore.getState().ui.setFlowUnit("L/min");
    localStorage.setItem("proto-ui-preferences", JSON.stringify({ state: { ui: { flowUnit } }, version: 0 }));
    await useMinerStore.persist.rehydrate();
    expect(useMinerStore.getState().ui.flowUnit).toBe("GPM");
  });
});

describe("useMinerStore.resetDeviceData", () => {
  beforeEach(() => {
    useMinerStore.getState().resetDeviceData();
  });

  test("clears every device slice", () => {
    const s = useMinerStore.getState();
    s.pools.setPoolsInfo([{ url: "stratum+tcp://a" }] as never);
    seedHashboards([{ serial: "HB-A-1" }] as never);
    seedFanTelemetry(0, { rpm: 4200 } as never);
    s.telemetry.updateCoolingMode("automatic");
    s.systemInfo.setSystemInfo(systemInfo("Rig"));
    s.networkInfo.setNetworkInfo(new Map([["primary", { id: "primary", macAddress: "AA:BB", isPrimary: true }]]));

    // Sanity: the flattened info slices actually hold the seeded data first.
    expect(useMinerStore.getState().systemInfo.data?.identity.model).toBe("Rig");
    expect(useMinerStore.getState().networkInfo.interfaces.get("primary")?.macAddress).toBe("AA:BB");

    useMinerStore.getState().resetDeviceData();

    const after = useMinerStore.getState();
    expect(after.pools.byOwner.has(ROOT_MODULE_KEY)).toBe(false);
    expect(after.hardware.hashboards.size).toBe(0);
    expect(after.telemetry.fans.size).toBe(0);
    expect(after.telemetry.coolingModeByOwner.size).toBe(0);
    // setSystemInfo(undefined)/setNetworkInfo(undefined) are no-ops, so these
    // assert the real reset clears the flattened fields.
    expect(after.systemInfo.data).toBeUndefined();
    expect(after.networkInfo.interfaces.size).toBe(0);
  });

  test("preserves UI preferences and onboarding/identity flags", () => {
    const s = useMinerStore.getState();
    s.minerStatus.setOnboarded(true);
    s.minerStatus.setDefaultPasswordActive(false);
    const theme = s.ui.theme;

    useMinerStore.getState().resetDeviceData();

    const after = useMinerStore.getState();
    expect(after.minerStatus.lifecycle.onboarded).toBe(true);
    expect(after.minerStatus.lifecycle.defaultPasswordActive).toBe(false);
    expect(after.ui.theme).toBe(theme);
  });

  test("rejects stale writes after a device reset and out-of-order responses", () => {
    const resource = asResourceKey("telemetry:current");
    const beforeReset = useMinerStore.getState().beginStoreWrite();

    useMinerStore.getState().resetDeviceData();
    expect(useMinerStore.getState().acceptStoreWrite(resource, beforeReset)).toBe(false);

    const older = useMinerStore.getState().beginStoreWrite();
    const newer = useMinerStore.getState().beginStoreWrite();
    expect(useMinerStore.getState().acceptStoreWrite(resource, newer)).toBe(true);
    expect(useMinerStore.getState().acceptStoreWrite(resource, older)).toBe(false);
  });
});

describe("partial normalized store updates", () => {
  beforeEach(() => {
    useMinerStore.getState().resetDeviceData();
  });

  test("preserves fan calibration fields when a cooling poll only updates live values", () => {
    seedFanTelemetry(1, {
      minimumRpm: { latest: { value: 1_200, units: "RPM" } },
      maximumRpm: { latest: { value: 6_000, units: "RPM" } },
    });

    seedFanTelemetry(1, {
      rpm: { latest: { value: 4_800, units: "RPM" } },
      speedPercent: { latest: { value: 75, units: "%" } },
    });

    const fan = useMinerStore.getState().telemetry.fans.get(getFanId(1));
    expect(fan?.minimumRpm?.latest?.value).toBe(1_200);
    expect(fan?.maximumRpm?.latest?.value).toBe(6_000);
    expect(fan?.rpm?.latest?.value).toBe(4_800);
  });

  test("clears live fan power when a cooling poll no longer reports the fan", () => {
    const telemetry = useMinerStore.getState().telemetry;
    const id = getFanId(1);
    telemetry.replaceFanLiveTelemetry([{ componentId: id, power: { latest: { value: 400, units: "W" } } }]);
    expect(useMinerStore.getState().telemetry.fans.get(id)?.power?.latest?.value).toBe(400);

    telemetry.replaceFanLiveTelemetry([]);

    expect(useMinerStore.getState().telemetry.fans.get(id)?.power).toBeUndefined();
  });

  test("keeps the time series of PSU and fan telemetry, not only the latest value", () => {
    const psuPoints = [{ timestampMs: 1_000, value: 3_000 }];
    const fanPoints = [{ timestampMs: 1_000, value: 4_800 }];

    seedPsuTelemetry(2, {
      inputPower: {
        latest: { value: 3_000, units: "W" },
        timeSeries: { points: psuPoints, bucketSizeMs: 1_000, units: "W" },
      },
    });
    seedFanTelemetry(3, {
      rpm: {
        latest: { value: 4_800, units: "RPM" },
        timeSeries: { points: fanPoints, bucketSizeMs: 1_000, units: "RPM" },
      },
    });

    const psu = useMinerStore.getState().telemetry.psus.get(getPsuId(2));
    const fan = useMinerStore.getState().telemetry.fans.get(getFanId(3));
    // Regression: the old mapMeasurement writer copied only `latest`, dropping this.
    expect(psu?.inputPower?.timeSeries?.points).toEqual(psuPoints);
    expect(psu?.inputPower?.latest?.value).toBe(3_000);
    expect(fan?.rpm?.timeSeries?.points).toEqual(fanPoints);
    expect(fan?.rpm?.latest?.value).toBe(4_800);
  });

  test("preserves independently loaded system tags across system-info refreshes", () => {
    const store = useMinerStore.getState();
    store.systemInfo.setSystemTag("rack-7");

    store.systemInfo.setSystemInfo(systemInfo("Rig"));
    expect(useMinerStore.getState().systemInfo.systemTag).toBe("rack-7");

    useMinerStore.getState().systemInfo.setSystemInfo(systemInfo("Rig refreshed"));
    expect(useMinerStore.getState().systemInfo.systemTag).toBe("rack-7");
  });

  test("preserves ASIC enrichment when refreshing the same hardware inventory", () => {
    const hardware = useMinerStore.getState().hardware;
    const asicId = getAsicId("HB-1", 0);
    const removed = getAsicId("HB-1", 1);
    seedHashboards([{ serial: "HB-1", asicIds: [asicId, removed] }]);
    hardware.batchAddAsics([
      { id: asicId, hashboardSerial: "HB-1", index: 0, row: 2, column: 3 },
      { id: removed, hashboardSerial: "HB-1", index: 1, row: 2, column: 4 },
    ]);
    hardware.batchAddHashboards([{ serial: "HB-1", asicIds: [asicId] }]);

    const current = useMinerStore.getState().hardware;
    seedHardware({
      resource: { status: "ready", updatedAtMs: Date.now() },
      topology: current.topology
        ? {
            ...current.topology,
            hashboards: new Map([...current.topology.hashboards].map(([id, node]) => [id, { ...node, asicIds: [] }])),
          }
        : undefined,
      controlBoards: new Map(current.controlBoards),
      hashboards: new Map(current.hashboards),
      asics: new Map(),
      psus: new Map(current.psus),
      fans: new Map(current.fans),
      plant: new Map(current.plant),
    });

    const refreshed = useMinerStore.getState().hardware;
    expect(refreshed.asics.get(asicId)).toMatchObject({ index: 0, row: 2, column: 3 });
    expect(refreshed.topology?.hashboards.get(asHashboardId("serial:HB-1"))?.asicIds).toEqual([asicId]);
  });

  test("ignores undefined metric parts instead of clearing last-known telemetry", () => {
    const hashboardId = asHashboardId("serial:HB-1");
    const telemetry = useMinerStore.getState().telemetry;
    telemetry.mergeTelemetry({
      resourceByScope: new Map(),
      rollupsByEntity: new Map(),
      hashboards: new Map([[hashboardId, { hashboardId, temperature: { latest: { value: 65, units: "°C" } } }]]),
      asics: new Map(),
      psus: new Map(),
      fans: new Map(),
      plant: new Map(),
      coolingModeByOwner: new Map(),
      asicLoadByHashboard: new Map(),
    });

    telemetry.mergeTelemetry({
      resourceByScope: new Map(),
      rollupsByEntity: new Map(),
      hashboards: new Map([[hashboardId, { hashboardId, temperature: { latest: undefined } }]]),
      asics: new Map(),
      psus: new Map(),
      fans: new Map(),
      plant: new Map(),
      coolingModeByOwner: new Map(),
      asicLoadByHashboard: new Map(),
    });

    expect(useMinerStore.getState().telemetry.hashboards.get(hashboardId)?.temperature?.latest).toEqual({
      value: 65,
      units: "°C",
    });
  });
});

describe("a change of the chart duration", () => {
  beforeEach(() => {
    useMinerStore.getState().resetDeviceData();
    useMinerStore.getState().ui.setDuration("24h");
  });

  const metric = (value: number, units: MetricUnit) => ({
    latest: { value, units },
    timeSeries: { points: [{ timestampMs: 1_000, value }], bucketSizeMs: 1_000, units },
  });
  const hashboardId = asHashboardId("serial:HB-1");
  const asicId = getAsicId("HB-1", 0);
  const psuId = getPsuId(2);
  const fanId = getFanId(3);
  const plantId = asComponentId("plant:pump:1");
  const boardTemperatureSnapshot = { samples: [{ at: 1_000, values: [60] }], evaluatedAt: 1_000, nextChangeAt: 2_000 };
  const rawObservations = { electrical: [], temperatures: [], thermalState: [] };

  const seedEachTelemetryMap = () =>
    useMinerStore.getState().telemetry.mergeTelemetry({
      ...createEmptyTelemetryState(),
      rollupsByEntity: new Map([[ROOT_MODULE_KEY, { hashrate: metric(100, "TH/s"), boardTemperatureSnapshot }]]),
      hashboards: new Map([[hashboardId, { hashboardId, inletTemperature: metric(65, "°C") }]]),
      asics: new Map([[asicId, { asicId, frequency: metric(500, "MHz") }]]),
      psus: new Map([[psuId, { componentId: psuId, inputPower: metric(3_000, "W"), rawObservations }]]),
      fans: new Map([[fanId, { componentId: fanId, rpm: metric(4_800, "RPM") }]]),
      plant: new Map([[plantId, { componentId: plantId, ambientTemperature: metric(25, "°C") }]]),
    });

  test("removes each time series and keeps the latest values and the source readings", () => {
    seedEachTelemetryMap();

    useMinerStore.getState().ui.setDuration("1h");

    const telemetry = useMinerStore.getState().telemetry;
    const rollup = telemetry.rollupsByEntity.get(ROOT_MODULE_KEY);
    expect(rollup?.hashrate).toEqual({ latest: { value: 100, units: "TH/s" } });
    expect(rollup?.boardTemperatureSnapshot).toEqual(boardTemperatureSnapshot);
    expect(telemetry.hashboards.get(hashboardId)?.inletTemperature).toEqual({ latest: { value: 65, units: "°C" } });
    expect(telemetry.asics.get(asicId)?.frequency).toEqual({ latest: { value: 500, units: "MHz" } });
    expect(telemetry.psus.get(psuId)?.inputPower).toEqual({ latest: { value: 3_000, units: "W" } });
    expect(telemetry.psus.get(psuId)?.rawObservations).toEqual(rawObservations);
    expect(telemetry.fans.get(fanId)?.rpm).toEqual({ latest: { value: 4_800, units: "RPM" } });
    expect(telemetry.plant.get(plantId)?.ambientTemperature).toEqual({ latest: { value: 25, units: "°C" } });
  });

  test("keeps each time series when the duration is set to the same value", () => {
    seedEachTelemetryMap();

    useMinerStore.getState().ui.setDuration("24h");

    const telemetry = useMinerStore.getState().telemetry;
    expect(telemetry.rollupsByEntity.get(ROOT_MODULE_KEY)?.hashrate).toEqual(metric(100, "TH/s"));
    expect(telemetry.fans.get(fanId)?.rpm).toEqual(metric(4_800, "RPM"));
  });
});

describe("last confirmed board online time", () => {
  const mac = "02:00:00:00:00:01";
  const hashboardId = asHashboardId(`mac:${mac}`);
  const replacementId = asHashboardId("mac:02:00:00:00:00:02");
  const telemetry = () => useMinerStore.getState().telemetry;
  const board = (id = hashboardId) => telemetry().hashboards.get(id);
  const online = (id = hashboardId) => telemetry().boardOnline.get(id);
  const poll = (
    requestId: number,
    fields: Partial<HashboardTelemetry>,
    id = hashboardId,
    now = fields.healthObservedAt ?? NaN,
  ) => {
    const snapshot = { ...createEmptyTelemetryState(), boardHealthClockAt: now };
    snapshot.hashboards.set(id, { hashboardId: id, ...fields });
    telemetry().mergeTelemetry(snapshot, requestId);
  };

  beforeEach(() => useMinerStore.getState().resetDeviceData());

  test("orders confirmed evidence by source time and keeps live fields in request order", () => {
    poll(2, { healthObservedAt: 2_000 });
    poll(1, { healthObservedAt: 3_000 });
    expect(board()?.healthObservedAt).toBe(2_000);
    expect(online()?.observedAt).toBe(3_000);

    poll(3, { healthObservedAt: 1_000 });
    poll(4, { healthObservedAt: 400_000 }, hashboardId, 3_000);
    poll(5, { healthObservedAt: undefined, disconnected: true });
    poll(6, { healthObservedAt: undefined }, replacementId);
    expect(board()?.healthObservedAt).toBeUndefined();
    expect(online()?.observedAt).toBe(3_000);
    expect(online(replacementId)?.observedAt).toBeUndefined();
  });

  test("keeps confirmed evidence while the clock is unavailable and verifies a deferred frame on recovery", () => {
    poll(1, { healthObservedAt: 1_000 });
    poll(2, { healthObservedAt: 2_000 }, hashboardId, NaN);
    poll(3, { healthObservedAt: undefined });
    telemetry().refreshBoardOnlineTimes(NaN);
    expect(online()).toMatchObject({ observedAt: 1_000, deferredPollAt: 2_000 });

    telemetry().refreshBoardOnlineTimes(1_900);
    expect(online()?.observedAt).toBe(2_000);
    expect(online()?.deferredPollAt).toBeUndefined();
  });

  test("discards an unverified future frame on clock recovery without replacing confirmed evidence", () => {
    poll(1, { healthObservedAt: 1_000 });
    poll(2, { healthObservedAt: 8_000 }, hashboardId, NaN);
    poll(3, { healthObservedAt: 20_000 }, replacementId, NaN);
    expect(online(replacementId)?.deferredPollAt).toBe(20_000);

    telemetry().refreshBoardOnlineTimes(2_999);
    telemetry().refreshBoardOnlineTimes(20_000);
    expect(online()?.observedAt).toBe(1_000);
    expect(online()?.deferredPollAt).toBeUndefined();
    expect(online(replacementId)?.observedAt).toBeUndefined();
    expect(online(replacementId)?.deferredPollAt).toBeUndefined();
  });

  test("discards deferred evidence when a subsequent poll rejects the same frame", () => {
    poll(1, { healthObservedAt: 8_000 }, hashboardId, NaN);
    poll(2, { healthObservedAt: 8_000 }, hashboardId, 2_999);
    telemetry().refreshBoardOnlineTimes(8_000);
    expect(online()?.observedAt).toBeUndefined();
    expect(online()?.deferredPollAt).toBeUndefined();
  });

  test("accepts a verified map frame after a backward clock correction invalidates the previous frame", () => {
    poll(1, { healthObservedAt: 20_000 }, hashboardId, 20_000);
    poll(2, { healthObservedAt: 10_000 }, hashboardId, 15_000);
    expect(online()?.observedAt).toBe(20_000);

    poll(3, { healthObservedAt: 10_001 }, hashboardId, 14_999);
    expect(online()?.observedAt).toBe(10_001);
  });

  test("an older map cannot retract evidence using its earlier clock estimate", () => {
    poll(2, { healthObservedAt: 20_000 }, hashboardId, 15_000);
    poll(1, { healthObservedAt: 20_000 }, hashboardId, 14_999);
    expect(online()?.observedAt).toBe(20_000);
  });

  test("a clock correction retracts future confirmed times even without any new health poll", () => {
    poll(1, { healthObservedAt: 20_000 }, hashboardId, 20_000);
    telemetry().recordBoardLastOnline(mac, 21_000, 20_000);
    const before = telemetry();
    const scan = vi.spyOn(Map.prototype, "forEach");
    try {
      telemetry().refreshBoardOnlineTimes(16_000);
      expect(telemetry()).toBe(before);
      expect(scan.mock.contexts).toContain(before.boardOnline);

      scan.mockClear();
      telemetry().refreshBoardOnlineTimes(17_000);
      telemetry().refreshBoardOnlineTimes(18_000);
      expect(scan.mock.contexts).not.toContain(before.boardOnline);

      telemetry().refreshBoardOnlineTimes(17_500);
      expect(scan.mock.contexts).toContain(before.boardOnline);
    } finally {
      scan.mockRestore();
    }

    telemetry().refreshBoardOnlineTimes(15_000);
    expect(online()?.observedAt).toBe(20_000);
    expect(online()?.retainedAt).toBeUndefined();

    telemetry().refreshBoardOnlineTimes(14_999);
    telemetry().refreshBoardOnlineTimes(NaN);
    expect(board()?.healthObservedAt).toBe(20_000);
    expect(online()?.observedAt).toBeUndefined();
    expect(online()?.retainedAt).toBeUndefined();
  });

  test("checks new board observations after skipping unchanged maps", () => {
    telemetry().refreshBoardOnlineTimes(10_000);
    telemetry().refreshBoardOnlineTimes(11_000);
    poll(1, { healthObservedAt: 12_000 }, hashboardId, NaN);
    telemetry().recordBoardLastOnline(mac, 12_500, NaN);
    telemetry().refreshBoardOnlineTimes(12_000);

    expect(online()?.observedAt).toBe(12_500);
    expect(online()?.retainedAt).toBe(12_500);
  });

  test("accepts a verified retained frame after a backward clock correction", () => {
    telemetry().recordBoardLastOnline(mac, 20_000, 20_000);
    telemetry().recordBoardLastOnline(mac, 10_000, 14_999);
    expect(online()?.retainedAt).toBe(10_000);
    expect(board()).toBeUndefined();
  });

  test.each([
    { now: 14_999, expected: 10_000 },
    { now: 15_000, expected: 20_000 },
  ])("checks a lower deferred frame when controller time returns at $now", ({ now, expected }) => {
    poll(1, { healthObservedAt: 20_000 }, hashboardId, 20_000);
    poll(2, { healthObservedAt: 10_000 }, hashboardId, NaN);
    expect(online()).toMatchObject({ observedAt: 20_000, deferredPollAt: 10_000 });

    telemetry().refreshBoardOnlineTimes(now);
    expect(online()?.observedAt).toBe(expected);
    expect(online()?.deferredPollAt).toBeUndefined();
  });

  test.each([
    { at: 1_000, valid: true },
    { at: 5_000, valid: true },
    { at: 60_000, valid: false },
  ])("checks both deferred sources when retained time is $at and the clock returns", ({ at, valid }) => {
    poll(1, { healthObservedAt: 3_000 }, hashboardId, NaN);
    telemetry().recordBoardLastOnline(mac, at, NaN);
    expect(online()?.deferredPollAt).toBe(3_000);
    expect(online()?.deferredRetainedAt).toBe(at);

    telemetry().refreshBoardOnlineTimes(3_000);
    expect(online()?.observedAt).toBe(valid ? Math.max(at, 3_000) : 3_000);
    expect(online()?.retainedAt).toBe(valid ? at : undefined);
  });

  test("records retained evidence without adding a live board and clears it on a device reset", () => {
    telemetry().recordBoardLastOnline(mac, 1_000, 2_000);
    expect(online()?.retainedAt).toBe(1_000);
    expect(telemetry().hashboards.size).toBe(0);

    useMinerStore.getState().resetDeviceData();
    expect(online()?.retainedAt).toBeUndefined();
    expect(telemetry().hashboards.size).toBe(0);
  });
});
