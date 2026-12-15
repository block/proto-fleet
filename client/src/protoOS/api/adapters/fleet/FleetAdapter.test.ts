import { afterEach, describe, expect, test, vi } from "vitest";

import type { MinerAdapter } from "../types";
import { fleetMiningStatus, toFleetCt1Errors, toFleetCt1Hardware } from "./ct1/normalize";
import { FleetAdapter } from "./FleetAdapter";
import type { FleetCt1ModuleView } from "./source";
import { asEntityKey, ROOT_MODULE_KEY } from "@/protoOS/store/contract";

const NOW = Date.parse("2026-12-09T12:00:00Z");

const moduleView = (overrides: Partial<FleetCt1ModuleView> = {}): FleetCt1ModuleView => ({
  moduleKey: "module:42",
  name: "Module A",
  tankPosition: 2,
  modulePosition: 3,
  state: "active",
  hashrateHs: 90e12,
  powerW: 3300,
  observedAtMs: NOW,
  slots: [
    {
      position: 1,
      occupancy: "occupied",
      board: {
        macAddress: "AA:BB:CC:00:00:01",
        serial: "HB-1",
        state: "active",
        firmwareVersion: "1.2.1",
        hashrateHs: 30e12,
        temperatureC: 61,
        powerW: 1001,
        observedAtMs: NOW,
        issues: [],
      },
    },
    {
      position: 2,
      occupancy: "occupied",
      board: {
        serial: "HB-2",
        state: "error",
        observedAtMs: NOW,
        issues: [{ component: "hashboard", cause: "BOARD_HASHRAIL", severity: "fault", observedAtMs: NOW }],
      },
    },
    { position: 3, occupancy: "empty" },
  ],
  psu: {
    serial: "PSU-1",
    vendor: "Acme",
    firmwareVersion: "4.5",
    inputPowerW: 3101,
    inletTemperatureC: 30,
    srHeatsinkTemperatureC: 40,
    electricalObservedAtMs: NOW - 100,
    thermalObservedAtMs: NOW - 200,
  },
  issues: [{ component: "psu", cause: "PSU_OVER_TEMPERATURE", severity: "warning", observedAtMs: NOW }],
  ...overrides,
});

describe("Fleet CT1 normalize", () => {
  test("builds one container, tank and module at the controller slots", () => {
    const { hardware, telemetry } = toFleetCt1Hardware(moduleView(), NOW);
    const topology = hardware.topology;
    expect(topology?.kind).toBe("container");
    if (topology?.kind !== "container") return;
    const [tank] = topology.tanks.values();
    const [module] = topology.modules.values();
    expect(tank.slot).toBe(2);
    expect(module.location?.moduleSlot).toBe(3);
    expect(module.hashboardIds).toEqual(["mac:aa:bb:cc:00:00:01", "serial:HB-2"]);
    expect([...topology.hashboards.values()].map((board) => board.location?.slot)).toEqual([1, 2]);
    expect(module.psuIds).toEqual([`${module.id}:psu:1`]);

    const board = telemetry.hashboards.get("mac:aa:bb:cc:00:00:01" as never);
    expect(board?.hashrate?.latest).toEqual({ value: 30, units: "TH/s" });
    expect(board?.averageAsicTemperature?.latest).toEqual({ value: 61, units: "°C" });
    expect(board?.health).toBe("ok");
    const faulted = telemetry.hashboards.get("serial:HB-2" as never);
    expect(faulted?.health).toBe("fault");
    expect(faulted?.faultSeverity).toBe("critical");

    const psu = telemetry.psus.get(module.psuIds[0]);
    expect(psu?.observedAt).toEqual({ electrical: NOW - 100, temperatures: NOW - 200 });
    expect(psu?.inputPower?.latest).toEqual({ value: 3101, units: "W" });
    expect(psu?.hotspotTemperature?.latest).toEqual({ value: 40, units: "°C" });
    expect(hardware.psus.get(module.psuIds[0])?.firmware?.application?.version).toBe("4.5");

    for (const key of [asEntityKey(module.id), ROOT_MODULE_KEY]) {
      expect(telemetry.rollupsByEntity.get(key)?.hashrate?.latest).toEqual({ value: 90, units: "TH/s" });
    }
    expect(telemetry.rollupsByEntity.get(ROOT_MODULE_KEY)?.health).toBe("fault");
  });

  test("leaves out a board that has no identity and a PSU that no board reports", () => {
    const view = moduleView({
      psu: undefined,
      slots: [{ position: 1, occupancy: "occupied", board: { state: "active", issues: [] } }],
    });
    const { hardware } = toFleetCt1Hardware(view, NOW);
    expect(hardware.hashboards.size).toBe(0);
    expect(hardware.psus.size).toBe(0);
  });

  test("reports PSU and board issues against their components", () => {
    const errors = toFleetCt1Errors(moduleView());
    expect(errors.map((error) => [error.component?.kind, error.severity, error.message])).toEqual([
      ["psu", "warning", "PSU · Over temperature"],
      ["hashboard", "critical", "Hashrail"],
    ]);
    expect(errors[1].source).toEqual({ kind: "hashboard", slot: 2 });
  });

  test("maps Fleet states to mining status", () => {
    expect(fleetMiningStatus("active")).toBe("mining");
    expect(fleetMiningStatus("inactive")).toBe("stopped");
    expect(fleetMiningStatus("needs_mining_pool")).toBe("noPools");
    expect(fleetMiningStatus("offline")).toBe("unknown");
  });

  test("shows an offline board as offline", () => {
    const view = moduleView();
    view.slots[0].board!.state = "offline";
    const { telemetry } = toFleetCt1Hardware(view, NOW);
    const board = telemetry.hashboards.get("mac:aa:bb:cc:00:00:01" as never);
    expect(board?.health).toBe("offline");
    expect(board?.disconnected).toBe(true);
  });
});

describe("FleetAdapter", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  test("shares one source read between pollers", async () => {
    vi.useFakeTimers();
    const getModuleView = vi.fn(async () => moduleView());
    const adapter = FleetAdapter.fromSource({ product: "ct1", scope: "module", getModuleView });

    const [info, status] = await Promise.all([adapter.getSystemInfo(), adapter.getMiningStatus()]);
    await adapter.getErrors();
    expect(getModuleView).toHaveBeenCalledTimes(1);
    expect(info.identity).toMatchObject({ deviceType: "container", adapterId: "fleet" });
    expect(info.moduleModel).toBe("ct1");
    expect(status.miningStatus).toBe("mining");

    vi.advanceTimersByTime(2_500);
    await adapter.getCurrentTelemetry();
    expect(getModuleView).toHaveBeenCalledTimes(2);
  });

  test("lets one caller abort without ending the shared read", async () => {
    let resolve!: (view: FleetCt1ModuleView) => void;
    const getModuleView = vi.fn(() => new Promise<FleetCt1ModuleView>((done) => (resolve = done)));
    const adapter = FleetAdapter.fromSource({ product: "ct1", scope: "module", getModuleView });
    const controller = new AbortController();

    const aborted = adapter.getSystemInfo({ signal: controller.signal });
    const kept = adapter.getMiningStatus();
    controller.abort(new Error("left"));
    resolve(moduleView());

    await expect(aborted).rejects.toThrow("left");
    await expect(kept).resolves.toMatchObject({ miningStatus: "mining" });
    expect(getModuleView).toHaveBeenCalledTimes(1);
  });

  test("runs no command", async () => {
    const adapter = FleetAdapter.fromSource({
      product: "ct1",
      scope: "module",
      getModuleView: async () => moduleView(),
    });
    expect(Object.values(adapter.commands).every((support) => support === "unsupported")).toBe(true);
    await expect(adapter.startMining()).rejects.toThrow("not supported by the Fleet API");
    expect((adapter as MinerAdapter).runHashboardAction).toBeUndefined();
  });
});

test("exposes and normalizes a host-supplied ASIC stream", async () => {
  const signal = new AbortController().signal;
  const streamBoardReadings = vi.fn(async function* () {
    yield {
      asicsPerStack: 52,
      asics: [
        {
          index: 0,
          temperatureC: 60,
          hashrateGhs: 100,
          voltageV: 0.3,
          frequencyMhz: 500,
          passRatePercent: 99,
          position: { stackId: 0, stackIndex: 0, x: 0, y: 0 },
        },
      ],
    };
  });
  const adapter = FleetAdapter.fromSource({
    product: "ct1",
    scope: "module",
    getModuleView: async () => moduleView(),
    streamBoardReadings,
  });
  const stream = adapter.streamHashboardStatus!("aa:bb:cc:dd:ee:ff", { signal })[Symbol.asyncIterator]();
  expect((await stream.next()).value?.asicTelemetry[0].temperature).toEqual({ value: 60, units: "°C" });
  expect(streamBoardReadings).toHaveBeenCalledWith("aa:bb:cc:dd:ee:ff", signal);
});
