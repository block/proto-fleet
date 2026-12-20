import { createMemoryRouter, RouterProvider } from "react-router-dom";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import ContainerHomeLayout from "./ContainerHomeLayout";
import ContainerHomePage from "./ContainerHomePage";
import { containerHistoryKey, type ContainerHistoryRequest } from "@/protoOS/api/adapters/containerHistory";
import { MdkV2Adapter, type MdkV2Client } from "@/protoOS/api/adapters/mdkV2/MdkV2Adapter";
import { moduleFixture } from "@/protoOS/api/adapters/mdkV2/moduleFixtures";
import { toCanonicalSystemInfo } from "@/protoOS/api/adapters/mdkV2/normalize";
import { toCanonicalContainer } from "@/protoOS/api/adapters/mdkV2/normalize";
import type { ModuleVoltageSetting, ModuleVoltageWriteResult } from "@/protoOS/api/adapters/moduleVoltage";
import type { ContainerSettings } from "@/protoOS/api/adapters/types";
import { containerRoutePrefetch, importContainerHome, singleMinerRoutePrefetch } from "@/protoOS/routePrefetch";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { seedHardware } from "@/protoOS/tests/seedMinerStore";
import { createDeferred } from "@/tests/deferred";

const mocks = vi.hoisted(() => ({
  pushToast: vi.fn(),
  adapter: {
    getCurrentTelemetry: vi.fn(),
    getHashboardStatus: vi.fn().mockResolvedValue([]),
    getContainerHistory: vi.fn(),
    getTimeSeries: vi.fn(),
    getContainerSettings: vi.fn(),
    listModuleVoltageSettings: vi.fn(),
    setModuleFixedVoltage: vi.fn(),
    clearModuleFixedVoltage: vi.fn(),
    setContainerSetpoint: vi.fn(),
    setContainerControl: vi.fn(),
  },
}));
vi.mock("@/protoOS/contexts/MinerHostingContext", () => ({
  useMinerHosting: () => ({ adapter: mocks.adapter, minerRoot: "/miners/ct1", isFleetHosted: true }),
}));

vi.mock("@/shared/features/toaster", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/shared/features/toaster")>()),
  pushToast: mocks.pushToast,
}));

let currentSettings: ContainerSettings;
function configureSettings(settings: ContainerSettings) {
  currentSettings = structuredClone(settings);
  mocks.adapter.getContainerSettings.mockImplementation(async () => structuredClone(currentSettings));
}
const routes = [
  {
    path: "/miners/ct1",
    element: <ContainerHomeLayout />,
    children: [
      { index: true, element: <ContainerHomePage tab="overview" /> },
      { path: "hashrate", element: <ContainerHomePage tab="hashrate" /> },
      { path: "efficiency", element: <ContainerHomePage tab="efficiency" /> },
      { path: "power-usage", element: <ContainerHomePage tab="power" /> },
      { path: "temperature", element: <ContainerHomePage tab="temperature" /> },
    ],
  },
];

describe("container Home integration", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  beforeEach(() => {
    vi.resetAllMocks();
    vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(new DOMRect(20, 20, 240, 40));
    useMinerStore.getState().resetDeviceData();
    useMinerStore.getState().ui.setDuration("12h");
    useMinerStore.getState().ui.setFlowUnit("L/min");
    useMinerStore.getState().ui.setTemperatureUnit("C");
    const now = Date.now();
    const fixture = toCanonicalContainer(
      {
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
                        serial: "HB-1",
                        health: {
                          timestamp: new Date(now).toISOString(),
                          hashrate: 100,
                          temperatures: [60, 70],
                          averageAsicTemperatureC: 75,
                        },
                      },
                    },
                  ],
                },
              ],
            },
          ],
        },
      },
      { hashrate: 900, power: 1500, activeBoards: 3, totalBoards: 3 },
      {
        plant: {
          facilityPowerW: 2000,
          flowRateLpm: 120,
          coolantPumpSpeedHz: 50,
          tankALiquidLevelMm: 860,
          inletTemperatureC: 32,
          outletTemperatureC: 40,
          insideAmbientTemperatureC: 28,
          outsideAmbientTemperatureC: 24,
          pumpOutletPressurePa: 290000,
          dryCoolerInletTemperatureC: 39,
          heatRejectionInletPressurePa: 280000,
          heatRejectionOutletPressurePa: 190000,
        },
        coolingFans: [{ componentId: "fan-one", powerW: 10, speedPercent: 80 }],
        powerDistributions: [{ componentId: "pdu-west", activePowerW: 1500 }],
      },
      "ct1",
      now,
    );
    seedHardware(fixture.hardware);
    useMinerStore.getState().telemetry.mergeTelemetry(fixture.telemetry);
    mocks.adapter.getCurrentTelemetry.mockResolvedValue(fixture.telemetry);
    configureSettings({
      supported: true,
      controls: [{ name: "coolant_pump", enabled: true }],
      setpoints: [{ name: "coolant_pump_speed_hz", value: 50, unit: "Hz" }],
    });
    mocks.adapter.setContainerSetpoint.mockImplementation(async (name: string, value: number) => {
      currentSettings.setpoints.find((item) => item.name === name)!.value = value;
    });
    mocks.adapter.setContainerControl.mockImplementation(async (name: string, enabled: boolean) => {
      currentSettings.controls.find((item) => item.name === name)!.enabled = enabled;
    });
    mocks.adapter.getContainerHistory.mockImplementation(async (request: ContainerHistoryRequest) => ({
      series: Object.fromEntries(
        request.selections.map((selection) => [
          containerHistoryKey(selection),
          {
            units: "W",
            bucketSizeMs: request.intervalMs,
            points: [{ timestampMs: Date.parse(request.startTime), value: 10 }],
          },
        ]),
      ),
      unavailable: [],
    }));
  });

  it("shows distinct ambient readings without PDU temperatures or a Hashboards mode", async () => {
    const router = createMemoryRouter(routes, { initialEntries: ["/miners/ct1/temperature?mode=hashboards"] });
    render(<RouterProvider router={router} />);
    const readings = within(screen.getByRole("region", { name: "Live readings" }));
    expect(readings.getByRole("heading", { name: "Ambient inside" }).parentElement?.parentElement).toHaveTextContent(
      "28.0 °C",
    );
    expect(readings.getByRole("heading", { name: "Ambient outside" }).parentElement?.parentElement).toHaveTextContent(
      "24.0 °C",
    );
    expect(readings.queryByText("pdu-west")).not.toBeInTheDocument();
    for (const label of ["Hashboard high", "Hashboard low", "Hashboard avg"])
      expect(readings.getByRole("heading", { name: label })).toBeVisible();
    for (const label of ["Pumps", "Fans", "AC", "Aux"])
      expect(screen.queryByRole("region", { name: `${label} period statistics` })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Hashboards" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "System" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByRole("button", { name: "Fluid" })).toBeVisible();
    await waitFor(() => expect(mocks.adapter.getContainerHistory).toHaveBeenCalled());
    expect(mocks.adapter.getContainerHistory.mock.calls[0][0].selections).toEqual(
      expect.arrayContaining([{ metric: "insideTemperature" }, { metric: "outsideTemperature" }]),
    );
  });

  it("keeps one live polling owner across duration and tab changes, with no per-board histories", async () => {
    const router = createMemoryRouter(routes, { initialEntries: ["/miners/ct1/hashrate"] });
    render(<RouterProvider router={router} />);
    await waitFor(() => expect(mocks.adapter.getCurrentTelemetry).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(mocks.adapter.getContainerHistory).toHaveBeenCalledTimes(1));
    expect(mocks.adapter.getCurrentTelemetry).toHaveBeenCalledTimes(1);
    expect(screen.getAllByRole("navigation", { name: "Container Home" })).toHaveLength(1);

    fireEvent.click(screen.getByRole("button", { name: "48h" }));
    await waitFor(() => expect(mocks.adapter.getContainerHistory).toHaveBeenCalledTimes(2));
    expect(mocks.adapter.getCurrentTelemetry).toHaveBeenCalledTimes(1);
    expect(screen.getByText("100.0 TH/s")).toBeInTheDocument();
    const request = mocks.adapter.getContainerHistory.mock.calls[1][0];
    expect(Date.parse(request.endTime) - Date.parse(request.startTime)).toBe(48 * 3_600_000);

    fireEvent.click(screen.getByRole("link", { name: "Power" }));
    await waitFor(() => expect(mocks.adapter.getContainerHistory).toHaveBeenCalledTimes(3));
    expect(mocks.adapter.getCurrentTelemetry).toHaveBeenCalledTimes(1);
    expect(mocks.adapter.getContainerHistory.mock.calls[2][0].selections).toEqual([
      { metric: "facilityPower" },
      { metric: "power" },
      { metric: "distributionPower", identifier: "pdu-west" },
      { metric: "fanPower", identifier: "fan-one" },
    ]);
    expect(screen.queryByRole("button", { name: "Hashboards" })).not.toBeInTheDocument();
    expect(mocks.adapter.getTimeSeries).not.toHaveBeenCalled();
    expect(mocks.adapter.getCurrentTelemetry).toHaveBeenCalledTimes(1);
  });

  it("refreshes live module summaries with one bulk map call per poll and no board histories", async () => {
    vi.useFakeTimers();
    const now = Date.now();
    const map = {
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
                      serial: "HB-1",
                      health: {
                        timestamp: new Date(now).toISOString(),
                        temperatures: [20],
                        psuElectrical: { inputPower: 4000 },
                      },
                    },
                  },
                ],
              },
            ],
          },
        ],
      },
    };
    const fixture = toCanonicalContainer(map, {}, {}, "ct1", now);
    seedHardware(fixture.hardware);
    const client = {
      hashboardServiceGetContainerMap: vi.fn().mockResolvedValue({ data: map }),
      miningServiceGetMiningStatus: vi.fn(async () => ({
        data: { currentMeasurements: { evaluatedAt: new Date().toISOString() } },
      })),
      telemetryServiceGetContainerHealth: vi.fn().mockResolvedValue({ data: {} }),
      telemetryServiceQueryTimeSeries: vi.fn(),
    };
    const adapter = new MdkV2Adapter(client as unknown as MdkV2Client, { deviceId: "ct1" });
    mocks.adapter.getCurrentTelemetry.mockImplementation(adapter.getCurrentTelemetry.bind(adapter));
    const router = createMemoryRouter(routes, { initialEntries: ["/miners/ct1/power-usage"] });
    render(<RouterProvider router={router} />);
    await act(async () => {});
    expect(screen.getAllByText("4.0 kW")).toHaveLength(3);
    expect(client.hashboardServiceGetContainerMap).toHaveBeenCalledTimes(1);

    map.containerMap.tanks[0].modules[0].slots[0].hashboard.health.psuElectrical.inputPower = 6000;
    await act(() => vi.advanceTimersByTimeAsync(15_000));
    expect(screen.getAllByText("6.0 kW")).toHaveLength(3);
    expect(client.hashboardServiceGetContainerMap).toHaveBeenCalledTimes(2);
    expect(client.miningServiceGetMiningStatus).toHaveBeenCalledTimes(2);
    expect(client.telemetryServiceGetContainerHealth).toHaveBeenCalledTimes(2);

    await act(async () => fireEvent.click(screen.getByRole("link", { name: "Temperature" })));
    expect(screen.getAllByText("20.0 °C")).toHaveLength(3);
    expect(client.hashboardServiceGetContainerMap).toHaveBeenCalledTimes(2);
    expect(client.telemetryServiceQueryTimeSeries).not.toHaveBeenCalled();
    expect(mocks.adapter.getTimeSeries).not.toHaveBeenCalled();
  });

  it.each(["Done", "Close dialog", "Escape"])(
    "keeps Overview open after dismissing a module with %s",
    async (dismiss) => {
      const router = createMemoryRouter(routes, { initialEntries: ["/miners/ct1/?keep=value"] });
      render(<RouterProvider router={router} />);
      const tile = within(screen.getByRole("region", { name: "Module state" })).getByRole("button", {
        name: /^Tank 1 module 1,/,
      });
      fireEvent.click(tile);
      expect(await screen.findByRole("dialog", { name: "Modules" })).toBeInTheDocument();
      expect(router.state.location.pathname).toBe("/miners/ct1/");
      if (dismiss === "Escape") fireEvent.keyDown(document, { key: "Escape" });
      else fireEvent.click(screen.getAllByRole("button", { name: dismiss })[0]);
      await waitFor(() => expect(screen.queryByRole("dialog", { name: "Modules" })).not.toBeInTheDocument());
      expect(router.state.location.pathname).toBe("/miners/ct1/");
      expect(router.state.location.search).toBe("?keep=value");
      expect(screen.getByRole("heading", { name: "Container overview" })).toBeInTheDocument();
    },
  );

  it.each(["Back to module", "Done", "Escape"])("returns from ASIC details to Overview with %s", async (dismiss) => {
    const fixture = moduleFixture();
    const store = useMinerStore.getState();
    store.systemInfo.setSystemInfo(toCanonicalSystemInfo({ info: { id: "ct1", product: "CT1" } }));
    seedHardware(fixture.hardware);
    store.telemetry.mergeTelemetry(fixture.telemetry);
    mocks.adapter.getCurrentTelemetry.mockResolvedValue(fixture.telemetry);
    const router = createMemoryRouter(routes, { initialEntries: ["/miners/ct1/?keep=value"] });
    render(<RouterProvider router={router} />);
    const tile = screen.getByRole("button", { name: /^Tank 1 module 1,/ });
    tile.focus();
    fireEvent.click(tile);
    const module = await screen.findByRole("dialog", { name: "Modules" });
    const view = within(module).getAllByRole("button", { name: "View" })[0];
    view.focus();
    fireEvent.click(view);
    const board = await screen.findByRole("dialog", { name: "Hashboards" });
    expect(router.state.location.pathname).toBe("/miners/ct1/");
    fireEvent.click(within(board).getByRole("button", { name: "Board 1" }));
    fireEvent.click(await screen.findByRole("button", { name: "Board 2" }));
    expect(within(board).getByRole("button", { name: "Board 2" })).toBeInTheDocument();
    expect(router.state.location.pathname).toBe("/miners/ct1/");
    within(board).getByRole("button", { name: "Back to module" }).focus();
    if (dismiss === "Escape") fireEvent.keyDown(document, { key: "Escape" });
    else fireEvent.click(within(board).getByRole("button", { name: dismiss }));
    const restored = await screen.findByRole("dialog", { name: "Modules" });
    await waitFor(() => expect(view).toHaveFocus());
    fireEvent.click(within(restored).getByRole("button", { name: "Close dialog" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(router.state.location.pathname).toBe("/miners/ct1/");
    expect(tile).toHaveFocus();
    expect(router.state.location.search).toBe("?keep=value");
    expect(screen.getByRole("heading", { name: "Container overview" })).toBeInTheDocument();
  });

  it("clears the selected module when leaving Overview for another tab", async () => {
    const router = createMemoryRouter(routes, { initialEntries: ["/miners/ct1/"] });
    render(<RouterProvider router={router} />);
    fireEvent.click(screen.getByRole("button", { name: /^Tank 1 module 1,/ }));
    expect(await screen.findByRole("dialog", { name: "Modules" })).toBeInTheDocument();
    await act(() => router.navigate("/miners/ct1/hashrate"));
    expect(screen.queryByRole("dialog", { name: "Modules" })).not.toBeInTheDocument();
    await act(() => router.navigate("/miners/ct1/"));
    expect(screen.queryByRole("dialog", { name: "Modules" })).not.toBeInTheDocument();
  });

  it("keeps the selected slot across module ID changes and clears removed locations", async () => {
    const hardware = useMinerStore.getState().hardware;
    const topology = hardware.topology;
    if (topology?.kind !== "container") throw new Error("expected container");
    const originalModule = [...topology.modules.values()][0];
    const router = createMemoryRouter(routes, { initialEntries: ["/miners/ct1/"] });
    render(<RouterProvider router={router} />);
    fireEvent.click(screen.getByRole("button", { name: /^Tank 1 module 1,/ }));
    expect(await screen.findByRole("dialog", { name: "Modules" })).toBeInTheDocument();
    const nextId = `${originalModule.id}:remapped` as typeof originalModule.id;
    const modules = new Map([[nextId, { ...originalModule, id: nextId }]]);
    const tanks = new Map([...topology.tanks].map(([id, tank]) => [id, { ...tank, moduleIds: [nextId] }]));
    act(() =>
      seedHardware({
        ...hardware,
        topology: { ...topology, modules, tanks },
      }),
    );
    expect(screen.getByRole("dialog", { name: "Modules" })).toBeInTheDocument();
    act(() =>
      seedHardware({
        ...hardware,
        topology: { ...topology, modules: new Map() },
      }),
    );
    expect(screen.queryByRole("dialog", { name: "Modules" })).not.toBeInTheDocument();
    act(() => seedHardware(hardware));
    expect(screen.queryByRole("dialog", { name: "Modules" })).not.toBeInTheDocument();
  });

  it("shows the original voltage write result when a replacement takes the same slot", async () => {
    const originalId = "0011223344556677";
    const replacementId = "1122334455667788";
    const fixtureFor = (moduleId: string) =>
      toCanonicalContainer(
        {
          containerMap: {
            tanks: [{ id: 1, modules: [{ id: 1, slots: [{ hashboard: { moduleId, serial: `HB-${moduleId}` } }] }] }],
          },
        },
        {},
        {},
        "ct1",
        Date.now(),
      );
    const originalSetting: ModuleVoltageSetting = {
      moduleId: originalId,
      supportedRange: { minimumMillivolts: 26_000, maximumMillivolts: 30_000 },
      boardCount: 1,
      readiness: "ready",
    };
    const replacementSetting = { ...originalSetting, moduleId: replacementId, fixedMillivolts: 29_000 };
    const write = createDeferred<ModuleVoltageWriteResult>();
    const readback = createDeferred<ModuleVoltageSetting[]>();
    mocks.adapter.listModuleVoltageSettings
      .mockResolvedValueOnce([originalSetting])
      .mockReturnValueOnce(readback.promise)
      .mockResolvedValue([replacementSetting]);
    mocks.adapter.setModuleFixedVoltage.mockReturnValue(write.promise);

    const original = fixtureFor(originalId);
    seedHardware(original.hardware);
    mocks.adapter.getCurrentTelemetry.mockResolvedValue({ ...original.telemetry, containerInventory: undefined });
    mocks.adapter.getHashboardStatus.mockResolvedValue([]);
    const router = createMemoryRouter(routes, { initialEntries: ["/miners/ct1/"] });
    render(<RouterProvider router={router} />);
    const tile = () => screen.getByRole("button", { name: /^Tank 1 module 1,/ });
    fireEvent.click(tile());
    fireEvent.click(await screen.findByRole("button", { name: "Set fixed voltage" }));
    const confirmation = within(screen.getByRole("dialog", { name: "Set a fixed module voltage?" }));
    fireEvent.change(confirmation.getByLabelText("Fixed voltage"), { target: { value: "28000" } });
    fireEvent.click(confirmation.getByRole("button", { name: "Set voltage" }));
    expect(mocks.adapter.setModuleFixedVoltage).toHaveBeenCalledExactlyOnceWith(
      `container:ct1:module:${originalId}`,
      28_000,
      expect.anything(),
    );

    await act(() => seedHardware(fixtureFor(replacementId).hardware));
    const dialog = within(screen.getByRole("dialog", { name: "Modules" }));
    expect(dialog.getByRole("button", { name: "Done" })).toBeDisabled();
    expect(mocks.adapter.listModuleVoltageSettings).toHaveBeenCalledTimes(1);

    await act(() =>
      write.resolve({
        boardsUpdated: 0,
        boards: [{ macAddress: "aa:bb:cc:00:00:01", applied: false }],
      }),
    );
    expect(mocks.adapter.listModuleVoltageSettings).toHaveBeenCalledTimes(2);
    expect(dialog.getByRole("button", { name: "Done" })).toBeDisabled();

    await act(() => readback.resolve([replacementSetting, { ...originalSetting, fixedMillivolts: 28_000 }]));
    expect(dialog.getByText(/The controller reported a different module ID/)).toBeInTheDocument();
    expect(dialog.getByText(/Fixed voltage of 28,000 mV saved, but 1 of 1 hashboards/)).toBeInTheDocument();
    expect(dialog.getByRole("button", { name: "Change fixed voltage" })).toBeDisabled();
    expect(dialog.getByRole("button", { name: "Use automatic voltage" })).toBeDisabled();
    expect(dialog.getByRole("button", { name: "Done" })).toBeEnabled();
    expect(mocks.adapter.setModuleFixedVoltage).toHaveBeenCalledOnce();

    fireEvent.click(dialog.getByRole("button", { name: "Done" }));
    fireEvent.click(tile());
    expect(await screen.findByText("Fixed at 29,000 mV")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Change fixed voltage" })).toBeEnabled();
  });

  it.each([
    { description: "a duplicate", moduleSlot: 1 },
    { description: "an unknown", moduleSlot: undefined },
  ])("selects the exact module with $description position and closes when it is removed", async ({ moduleSlot }) => {
    const { hardware, telemetry } = moduleFixture();
    const topology = hardware.topology;
    if (topology?.kind !== "container") throw new Error("expected container");
    const [first, other] = topology.modules.values();
    const modules = new Map(topology.modules).set(other.id, { ...other, location: { ...other.location, moduleSlot } });
    const readings = { ...telemetry, containerInventory: undefined };
    seedHardware({ ...hardware, topology: { ...topology, modules } });
    useMinerStore.getState().telemetry.mergeTelemetry(readings);
    mocks.adapter.getCurrentTelemetry.mockResolvedValue(readings);
    mocks.adapter.getHashboardStatus.mockResolvedValue([]);

    const router = createMemoryRouter(routes, { initialEntries: ["/miners/ct1/"] });
    render(<RouterProvider router={router} />);
    const physicalGrid = screen.getByRole("group", { name: "Tank 1 module positions" });
    fireEvent.click(within(physicalGrid).getByRole("button", { name: /^Tank 1 module 1,/ }));
    const originalDialog = await screen.findByRole("dialog", { name: "Modules" });
    expect(mocks.adapter.getHashboardStatus).toHaveBeenLastCalledWith(
      ["T1-M1-HB1", "T1-M1-HB2", "T1-M1-HB3"],
      expect.anything(),
    );
    fireEvent.click(within(originalDialog).getByRole("button", { name: "Close dialog" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());

    const unknownGroup = screen.getByRole("group", { name: "Modules without a known position" });
    fireEvent.click(within(unknownGroup).getByRole("button"));
    expect(await screen.findByRole("dialog", { name: "Modules" })).toBeInTheDocument();
    expect(mocks.adapter.getHashboardStatus).toHaveBeenLastCalledWith(
      ["T1-M2-HB1", "T1-M2-HB2", "T1-M2-HB3"],
      expect.anything(),
    );

    const tanks = new Map([...topology.tanks].map(([id, tank]) => [id, { ...tank, moduleIds: [first.id] }]));
    act(() => seedHardware({ ...hardware, topology: { ...topology, modules: new Map([[first.id, first]]), tanks } }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(within(screen.getByRole("group", { name: "Tank 1 module positions" })).getAllByRole("button")).toHaveLength(
      1,
    );
  });

  it("keeps the module ID when an open slot becomes ambiguous", async () => {
    const hardware = useMinerStore.getState().hardware;
    const topology = hardware.topology;
    if (topology?.kind !== "container") throw new Error("expected container");
    const [first] = topology.modules.values();
    const otherId = `${first.id}:other` as typeof first.id;
    const other = { ...first, id: otherId, hashboardIds: [] };
    const modules = new Map(topology.modules).set(otherId, other);
    const tanks = new Map([...topology.tanks].map(([id, tank]) => [id, { ...tank, moduleIds: [first.id, otherId] }]));

    const router = createMemoryRouter(routes, { initialEntries: ["/miners/ct1/"] });
    render(<RouterProvider router={router} />);
    fireEvent.click(screen.getByRole("button", { name: /^Tank 1 module 1,/ }));
    expect(await screen.findByRole("dialog", { name: "Modules" })).toBeInTheDocument();

    act(() => seedHardware({ ...hardware, topology: { ...topology, modules, tanks } }));
    expect(screen.getByRole("dialog", { name: "Modules" })).toBeInTheDocument();

    const remainingModules = new Map([[otherId, other]]);
    act(() => seedHardware({ ...hardware, topology: { ...topology, modules: remainingModules, tanks } }));
    expect(screen.queryByRole("dialog", { name: "Modules" })).not.toBeInTheDocument();
  });

  it("switches modules without leaving Overview", async () => {
    const fixture = toCanonicalContainer(
      {
        containerMap: {
          tanks: [
            {
              id: 1,
              modules: [
                { id: 1, slots: [] },
                { id: 2, slots: [] },
              ],
            },
          ],
        },
      },
      {},
      {},
      "ct1",
      NaN,
    );
    seedHardware(fixture.hardware);
    mocks.adapter.getCurrentTelemetry.mockResolvedValue(fixture.telemetry);
    const router = createMemoryRouter(routes, { initialEntries: ["/miners/ct1/"] });
    render(<RouterProvider router={router} />);
    fireEvent.click(screen.getByRole("button", { name: /^Tank 1 module 1,/ }));
    fireEvent.click(await screen.findByRole("button", { name: "Module 1" }));
    fireEvent.click(screen.getByRole("button", { name: "Module 2" }));
    expect(screen.getByRole("dialog", { name: "Modules" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Module 2" })).toBeInTheDocument();
    expect(router.state.location.pathname).toBe("/miners/ct1/");
    fireEvent.click(screen.getAllByRole("button", { name: "Done" })[0]);
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "Modules" })).not.toBeInTheDocument());
    expect(router.state.location.pathname).toBe("/miners/ct1/");
  });

  it("summarizes the container on Overview from one combined history request", async () => {
    const router = createMemoryRouter(routes, { initialEntries: ["/miners/ct1/"] });
    render(<RouterProvider router={router} />);
    await waitFor(() => expect(mocks.adapter.getContainerHistory).toHaveBeenCalledTimes(1));
    expect(mocks.adapter.getContainerHistory.mock.calls[0][0].selections).toEqual([
      { metric: "hashrate" },
      { metric: "facilityPower" },
      { metric: "temperature" },
    ]);
    expect(screen.getByRole("link", { name: "Overview" })).toHaveAttribute("aria-current", "page");
    const performance = within(screen.getByRole("region", { name: "Performance history" }));
    expect(performance.getByRole("region", { name: "Hashrate" })).toHaveTextContent("100.0 TH/s");
    expect(performance.getByRole("region", { name: "Power" })).toHaveTextContent("2.0 kW");
    expect(performance.getByRole("region", { name: "Efficiency" })).toHaveTextContent("20.0 J/TH");
    const temperatures = within(performance.getByRole("region", { name: "Temperature" }));
    expect(
      temperatures.getByRole("heading", { name: "Average hashboard temp" }).closest('[data-testid="stats-item"]'),
    ).toHaveTextContent("65.0 °C");
    expect(temperatures.queryByRole("heading", { name: "Fluid inlet" })).not.toBeInTheDocument();
    expect(screen.queryByText("Hashboards active")).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "View tanks" })).not.toBeInTheDocument();
    expect(screen.queryByText(/Low .*High/)).not.toBeInTheDocument();

    expect(performance.queryByRole("link", { name: /^View / })).not.toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Active issues" })).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Container cooling system schematic" })).not.toBeInTheDocument();
    expect(mocks.adapter.getTimeSeries).not.toHaveBeenCalled();
  });

  it("shows API extrema instead of deriving ranges from plotted averages", async () => {
    mocks.adapter.getContainerHistory.mockImplementation(async (request: ContainerHistoryRequest) => ({
      series: Object.fromEntries(
        request.selections.map((selection) => {
          const [min, max, units] =
            selection.metric === "facilityPower"
              ? ([1000, 3000, "W"] as const)
              : selection.metric === "temperature"
                ? ([30, 80, "°C"] as const)
                : ([50, 900, "TH/s"] as const);
          return [
            containerHistoryKey(selection),
            {
              units,
              bucketSizeMs: request.intervalMs,
              points: [{ timestampMs: Date.parse(request.endTime) - request.intervalMs, value: 100 }],
              aggregates: { min: { value: min, units }, max: { value: max, units } },
            },
          ];
        }),
      ),
      unavailable: [],
    }));
    render(<RouterProvider router={createMemoryRouter(routes, { initialEntries: ["/miners/ct1/"] })} />);
    const performance = within(screen.getByRole("region", { name: "Performance history" }));
    await waitFor(() =>
      expect(performance.getByRole("region", { name: "Hashrate" })).toHaveTextContent("Max 900.0 TH/s · Min 50.0 TH/s"),
    );
    expect(performance.getByRole("region", { name: "Temperature" })).toHaveTextContent("Max 80.0 °C · Min 30.0 °C");
    expect(performance.getByRole("region", { name: "Power" })).toHaveTextContent("Max 3.0 kW · Min 1.0 kW");
    expect(performance.getByRole("region", { name: "Efficiency" })).toHaveTextContent("Max 1.0 J/TH · Min 1.0 J/TH");
  });

  it.each([
    [0, "0.0 TH/s"],
    [0.04, "40.0 GH/s"],
    [0.5, "500.0 GH/s"],
    [1, "1.0 TH/s"],
    [5_000, "5.0 PH/s"],
    [2_500_000, "2.5 EH/s"],
  ])("scales overview hashrate %s with the shared unit ladder", async (value, expected) => {
    const store = useMinerStore.getState();
    const rollupsByEntity = new Map(store.telemetry.rollupsByEntity);
    for (const [key, rollup] of rollupsByEntity) {
      rollupsByEntity.set(key, { ...rollup, hashrate: { latest: { value, units: "TH/s" } } });
    }
    const snapshot = { ...store.telemetry, rollupsByEntity };
    store.telemetry.mergeTelemetry(snapshot);
    mocks.adapter.getCurrentTelemetry.mockResolvedValue(snapshot);
    render(<RouterProvider router={createMemoryRouter(routes, { initialEntries: ["/miners/ct1/"] })} />);
    await waitFor(() => expect(mocks.adapter.getContainerHistory).toHaveBeenCalled());
    const performance = within(screen.getByRole("region", { name: "Performance history" }));
    expect(performance.getByRole("region", { name: "Hashrate" })).toHaveTextContent(expected);
    expect(performance.getAllByText("Max — · Min —")).toHaveLength(3);
  });

  it("shows and polls supported power histories even with an obsolete Hashboards query", async () => {
    vi.useFakeTimers();
    mocks.adapter.getContainerHistory.mockImplementation(async (request: ContainerHistoryRequest) => ({
      series: Object.fromEntries(
        request.selections.map((selection) => [
          containerHistoryKey(selection),
          {
            units: "W",
            bucketSizeMs: request.intervalMs,
            points: [
              {
                timestampMs: Date.parse(request.endTime) - request.intervalMs,
                value:
                  selection.metric === "facilityPower" ? 2000 : selection.metric === "distributionPower" ? 0 : 1000,
              },
            ],
          },
        ]),
      ),
      unavailable: [],
    }));
    const router = createMemoryRouter(routes, { initialEntries: ["/miners/ct1/power-usage?mode=hashboards"] });
    render(<RouterProvider router={router} />);
    await act(async () => {});
    expect(screen.queryByRole("group", { name: "Power chart mode" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Hashboards" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "System" })).not.toBeInTheDocument();
    for (const label of ["Pumps", "AC", "Aux"]) expect(screen.queryByText(label)).not.toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Fans period statistics" })).not.toBeInTheDocument();
    const legend = screen.getByRole("list", { name: "Latest series values" });
    expect(legend).toHaveTextContent("Facility total2.0 kW");
    expect(legend).toHaveTextContent("Mining power1.0 kW");
    expect(legend).toHaveTextContent("pdu-west0.0 kW");
    expect(screen.getByRole("region", { name: "Live readings" })).not.toHaveTextContent("pdu-west");
    expect(legend).toHaveTextContent("Fans1.0 kW");
    expect(mocks.adapter.getContainerHistory.mock.calls[0][0].selections).toEqual([
      { metric: "facilityPower" },
      { metric: "power" },
      { metric: "distributionPower", identifier: "pdu-west" },
      { metric: "fanPower", identifier: "fan-one" },
    ]);
    await act(() => vi.advanceTimersByTimeAsync(30_000));
    expect(mocks.adapter.getContainerHistory).toHaveBeenCalledTimes(2);
    expect(mocks.adapter.getTimeSeries).not.toHaveBeenCalled();
  });

  describe("history cache across tabs", () => {
    const withMaximum = (maximum: number) => async (request: ContainerHistoryRequest) => ({
      series: Object.fromEntries(
        request.selections.map((selection) => [
          containerHistoryKey(selection),
          {
            units: "TH/s",
            bucketSizeMs: request.intervalMs,
            points: [{ timestampMs: Date.parse(request.endTime) - request.intervalMs, value: 100 }],
            aggregates: { min: { value: 50, units: "TH/s" }, max: { value: maximum, units: "TH/s" } },
          },
        ]),
      ),
      unavailable: [],
    });
    const hashrateStats = () =>
      within(screen.getByRole("region", { name: "Performance history" })).getByRole("region", { name: "Hashrate" });

    it("shows a revisited tab from the cache and shares series between tabs", async () => {
      vi.useFakeTimers();
      mocks.adapter.getContainerHistory.mockImplementation(withMaximum(900));
      const router = createMemoryRouter(routes, { initialEntries: ["/miners/ct1/"] });
      render(<RouterProvider router={router} />);
      await act(async () => {});
      expect(hashrateStats()).toHaveTextContent("Max 900.0 TH/s · Min 50.0 TH/s");

      await act(() => router.navigate("/miners/ct1/power-usage"));
      expect(mocks.adapter.getContainerHistory).toHaveBeenCalledTimes(2);
      // Facility power is already cached from Overview.
      expect(mocks.adapter.getContainerHistory.mock.calls[1][0].selections).toEqual([
        { metric: "power" },
        { metric: "distributionPower", identifier: "pdu-west" },
        { metric: "fanPower", identifier: "fan-one" },
      ]);

      // A request now would never answer, so the chart can only come from the cache.
      mocks.adapter.getContainerHistory.mockReturnValue(new Promise(() => {}));
      await act(() => router.navigate("/miners/ct1/"));
      expect(hashrateStats()).toHaveTextContent("Max 900.0 TH/s · Min 50.0 TH/s");
      expect(mocks.adapter.getContainerHistory).toHaveBeenCalledTimes(2);

      mocks.adapter.getContainerHistory.mockImplementation(withMaximum(950));
      await act(() => vi.advanceTimersByTimeAsync(30_000));
      expect(mocks.adapter.getContainerHistory).toHaveBeenCalledTimes(3);
      expect(hashrateStats()).toHaveTextContent("Max 950.0 TH/s · Min 50.0 TH/s");
    });

    it("keeps a pending shared request when the user changes tabs", async () => {
      let answerOverview!: () => void;
      mocks.adapter.getContainerHistory.mockImplementationOnce(
        (request: ContainerHistoryRequest) =>
          new Promise((resolve) => (answerOverview = () => void withMaximum(900)(request).then(resolve))),
      );
      mocks.adapter.getContainerHistory.mockImplementation(withMaximum(900));
      const router = createMemoryRouter(routes, { initialEntries: ["/miners/ct1/"] });
      render(<RouterProvider router={router} />);
      await waitFor(() => expect(mocks.adapter.getContainerHistory).toHaveBeenCalledTimes(1));

      await act(() => router.navigate("/miners/ct1/power-usage"));
      expect(mocks.adapter.getContainerHistory).toHaveBeenCalledTimes(2);
      // Power joins the pending Overview request for facility power.
      expect(mocks.adapter.getContainerHistory.mock.calls[0][1].signal.aborted).toBe(false);
      expect(mocks.adapter.getContainerHistory.mock.calls[1][0].selections).toEqual([
        { metric: "power" },
        { metric: "distributionPower", identifier: "pdu-west" },
        { metric: "fanPower", identifier: "fan-one" },
      ]);
      await act(async () => answerOverview());
      expect(await screen.findByRole("list", { name: "Latest series values" })).toHaveTextContent(
        "Facility total0.1 kW",
      );
      expect(mocks.adapter.getContainerHistory).toHaveBeenCalledTimes(2);
    });

    it("does not show one device's cached history for another device", async () => {
      mocks.adapter.getContainerHistory.mockImplementation(withMaximum(900));
      const first = render(
        <RouterProvider router={createMemoryRouter(routes, { initialEntries: ["/miners/ct1/"] })} />,
      );
      await waitFor(() => expect(hashrateStats()).toHaveTextContent("Max 900.0 TH/s · Min 50.0 TH/s"));
      first.unmount();

      // A miner switch resets device data while the adapter mock stays the same object.
      useMinerStore.getState().resetDeviceData();
      mocks.adapter.getContainerHistory.mockReturnValue(new Promise(() => {}));
      render(<RouterProvider router={createMemoryRouter(routes, { initialEntries: ["/miners/ct1/"] })} />);
      await act(async () => {});
      expect(mocks.adapter.getContainerHistory).toHaveBeenCalledTimes(2);
      expect(hashrateStats()).not.toHaveTextContent("Max 900.0 TH/s");
    });
  });

  it("keeps successful power series when a PDU history is unavailable", async () => {
    mocks.adapter.getContainerHistory.mockImplementation(async (request: ContainerHistoryRequest) => ({
      series: {
        "facilityPower:": {
          units: "W",
          bucketSizeMs: request.intervalMs,
          points: [{ timestampMs: Date.parse(request.endTime) - request.intervalMs, value: 2000 }],
        },
      },
      unavailable: ["distributionPower:pdu-west", "power:", "fanPower:fan-one"],
    }));
    render(<RouterProvider router={createMemoryRouter(routes, { initialEntries: ["/miners/ct1/power-usage"] })} />);
    const legend = await screen.findByRole("list", { name: "Latest series values" });
    await waitFor(() => expect(legend).toHaveTextContent("Facility total2.0 kW"));
    expect(legend).toHaveTextContent("pdu-west—");
    expect(legend).toHaveTextContent("Fans—");
  });

  it("supports direct Fluid entry and back/forward navigation without unrelated history queries", async () => {
    const router = createMemoryRouter(routes, { initialEntries: ["/miners/ct1/temperature?mode=fluid"] });
    render(<RouterProvider router={router} />);
    await act(async () => {});
    expect(screen.getByRole("button", { name: "Fluid" })).toHaveAttribute("aria-pressed", "true");
    expect(mocks.adapter.getContainerHistory).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "System" }));
    await waitFor(() => expect(mocks.adapter.getContainerHistory).toHaveBeenCalledTimes(1));
    await act(() => router.navigate(-1));
    expect(screen.getByRole("button", { name: "Fluid" })).toHaveAttribute("aria-pressed", "true");
  });

  it("prefetches the container page standalone and when Fleet-hosted", () => {
    expect(containerRoutePrefetch).toContain(importContainerHome);
    expect(singleMinerRoutePrefetch).toContain(importContainerHome);
  });

  it("keeps efficiency history on facility power when the live facility reading is missing", async () => {
    const fixture = toCanonicalContainer(
      { containerMap: { tanks: [] } },
      { hashrate: 100, power: 1500 },
      { plant: { totalPowerW: 1500 } },
      "ct1",
      NaN,
    );
    useMinerStore.getState().resetDeviceData();
    seedHardware(fixture.hardware);
    useMinerStore.getState().telemetry.mergeTelemetry(fixture.telemetry);
    mocks.adapter.getCurrentTelemetry.mockResolvedValue(fixture.telemetry);
    mocks.adapter.getContainerHistory.mockResolvedValue({ series: {}, unavailable: ["facilityPower:"] });
    const router = createMemoryRouter(routes, { initialEntries: ["/miners/ct1/efficiency"] });
    render(<RouterProvider router={router} />);
    await waitFor(() => expect(mocks.adapter.getContainerHistory).toHaveBeenCalledTimes(1));
    expect(mocks.adapter.getContainerHistory.mock.calls[0][0].selections).toEqual([
      { metric: "hashrate" },
      { metric: "facilityPower" },
    ]);
    expect(screen.queryByText("15.0 J/TH")).not.toBeInTheDocument();
    // The message shows after the history request settles, so wait for it.
    expect(await screen.findByText("History unavailable for this selection.")).toBeVisible();
    expect(mocks.adapter.getTimeSeries).not.toHaveBeenCalled();
  });
});
