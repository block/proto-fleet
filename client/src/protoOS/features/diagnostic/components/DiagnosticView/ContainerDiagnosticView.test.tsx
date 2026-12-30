import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import userEvent from "@testing-library/user-event";

import ContainerDiagnosticView from "./ContainerDiagnosticView";
import { resetPowerFeedBatch } from "./usePowerFeeds";
import { toCanonicalContainer, toCanonicalSystemInfo } from "@/protoOS/api/adapters/mdkV2/normalize";
import type { ContainerSettings, MinerAdapter } from "@/protoOS/api/adapters/types";
import { useTelemetry } from "@/protoOS/api/hooks/useTelemetry";
import { recordFanReversalReadback } from "@/protoOS/features/containerHome/hooks/useFanReversalOutcome";
import { FeedMappingContext, type FeedMappingState } from "@/protoOS/features/feedMapping/feedMappingContext";
import { tanksFixture } from "@/protoOS/features/tanks/Tanks.fixtures";
import { asComponentId, asEntityKey, type PlantTelemetry } from "@/protoOS/store/contract";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { createEmptyTelemetryState } from "@/protoOS/store/utils/createEmptyTelemetryState";
import { seedHardware } from "@/protoOS/tests/seedMinerStore";
import { pushToast } from "@/shared/features/toaster";
import { createDeferred } from "@/tests/deferred";

const hosting = vi.hoisted(() => ({ adapter: null as MinerAdapter | null, isFleetHosted: true }));
vi.mock("@/protoOS/contexts/MinerHostingContext", () => ({ useMinerHosting: () => hosting }));
vi.mock("@/protoOS/api/hooks/useTelemetry", () => ({ useTelemetry: vi.fn() }));
vi.mock("@/shared/features/toaster", () => ({ pushToast: vi.fn(() => 1), updateToast: vi.fn() }));

const feedId = (name: string) => asComponentId(`container:ct1:power-feed:${name}`);

/** Switches the Cooling section to its table and returns one reading's value cell. */
const showTable = () => fireEvent.click(screen.getByRole("button", { name: "Table" }));
const tableReading = (label: string) =>
  within(screen.getByLabelText("Cooling readings")).getByText(label, { selector: "dt" }).nextElementSibling;

const settings = (overrides: Partial<ContainerSettings> = {}): ContainerSettings => ({
  supported: true,
  controls: [
    { name: "coolant_pump", enabled: true },
    { name: "dry_cooler", enabled: true },
    { name: "dry_cooler_auto", enabled: true },
    { name: "air_conditioner_1", enabled: false },
    { name: "tank_led_light", enabled: true },
  ],
  setpoints: [
    { name: "coolant_pump_speed_hz", value: 50, unit: "Hz", min: 20, max: 60 },
    { name: "dry_cooler_auto_temp_c", value: 18, unit: "°C" },
    { name: "air_conditioner_1_temp_c", value: 24, unit: "°C" },
  ],
  mainCircuitBreaker: { closed: true },
  alarmMute: true,
  alarmReset: true,
  dryCoolerFanReversal: { status: { state: "stopped", durationMinutes: 5 } },
  ...overrides,
});

const plantId = asComponentId("container:ct1:plant");
const fanId = asComponentId("container:ct1:fan:dry-cooler-fan-1");
const pduId = asComponentId("container:ct1:distribution:pdu-1");

describe("Container diagnostics", () => {
  // Most tests read tank-level values. One module for each tank keeps the render small.
  const loadContainer = (moduleCount = 1) => {
    const fixture = tanksFixture(6, moduleCount);
    const owner = { kind: "container" as const, id: fixture.topology.containerId };
    fixture.hardware.plant.set(plantId, { ref: { id: plantId, kind: "plant", owner }, kind: "plant", name: "Plant" });
    fixture.hardware.plant.set(pduId, {
      ref: { id: pduId, kind: "plant", owner },
      kind: "distribution",
      name: "PDU 1",
    });
    fixture.hardware.fans.set(fanId, { ref: { id: fanId, kind: "fan", owner }, name: "dry-cooler-fan-1" });
    fixture.topology.container.plantComponentIds.push(plantId, pduId);
    fixture.topology.container.fanIds.push(fanId);
    fixture.telemetry.rollupsByEntity.set(asEntityKey(fixture.topology.containerId), {
      miningStatus: "mining",
      power: { latest: { value: 124_800, units: "W" } },
    });
    fixture.topology.tanks.forEach((tank) => {
      const key = asEntityKey(tank.id);
      fixture.telemetry.rollupsByEntity.set(key, {
        ...fixture.telemetry.rollupsByEntity.get(key),
        boardCount: 48,
        onlineBoardCount: 48,
        temperature: { latest: { value: 40, units: "°C" } },
        averageAsicTemperature: { latest: { value: 60, units: "°C" } },
      });
    });
    fixture.telemetry.plant.set(plantId, {
      componentId: plantId,
      powered: true,
      heatRejectionActive: true,
      totalPower: { latest: { value: 124_800, units: "W" } },
      facilityPower: { latest: { value: 131_400, units: "W" } },
      outsideAmbientTemperature: { latest: { value: 25.5, units: "°C" } },
      inletTemperature: { latest: { value: 33.3, units: "°C" } },
      outletTemperature: { latest: { value: 43.3, units: "°C" } },
      outletATemperature: { latest: { value: 43.1, units: "°C" } },
      outletBTemperature: { latest: { value: 43.5, units: "°C" } },
      flowRate: { latest: { value: 161.3, units: "L/min" } },
      coolantPumpSpeed: { latest: { value: 50, units: "Hz" } },
      pumpInletPressure: { latest: { value: 194_430, units: "Pa" } },
      pumpOutletPressure: { latest: { value: 293_710, units: "Pa" } },
      heatRejectionInletPressure: { latest: { value: 293_710, units: "Pa" } },
      heatRejectionOutletPressure: { latest: { value: 194_430, units: "Pa" } },
      tankALiquidLevel: { latest: { value: 860, units: "mm" } },
      tankBLiquidLevel: { latest: { value: 870, units: "mm" } },
      alarmActive: false,
      controls: [
        { name: "dry_cooler_auto", enabled: true, stateKnown: true },
        { name: "coolant_pump", enabled: true, stateKnown: true },
        { name: "tank_led_light", enabled: false, stateKnown: true },
      ],
      setpoints: [{ name: "dry_cooler_auto_temp_c", value: 18, unit: "°C" }],
    });
    fixture.telemetry.plant.set(pduId, { componentId: pduId, powered: true, health: "ok" });
    fixture.telemetry.fans.set(fanId, {
      componentId: fanId,
      speedPercent: { latest: { value: 85, units: "%" } },
      health: "ok",
    });

    useMinerStore.getState().resetDeviceData();
    useMinerStore.getState().systemInfo.setSystemInfo(toCanonicalSystemInfo({ info: { id: "ct1", product: "CT1" } }));
    seedHardware(fixture.hardware);
    useMinerStore.getState().telemetry.mergeTelemetry(fixture.telemetry);
    vi.mocked(useTelemetry).mockReturnValue({
      pending: false,
      error: undefined,
      data: useMinerStore.getState().telemetry,
    });
  };

  beforeEach(() => {
    vi.clearAllMocks();
    hosting.adapter = null;
    useMinerStore.getState().ui.setTemperatureUnit("C");
    useMinerStore.getState().ui.setFlowUnit("GPM");
    loadContainer();
  });

  afterEach(() => {
    act(() => resetPowerFeedBatch());
    act(() => useMinerStore.getState().ui.setTemperatureUnit("C"));
  });

  test("shows no summary cards above the sections", () => {
    render(<ContainerDiagnosticView />);
    for (const label of ["State", "Total power", "Ambient temperature", "Pressure delta"]) {
      expect(screen.queryByText(label)).not.toBeInTheDocument();
    }
  });

  test("shows the tabs for the remaining sections and switches among them", async () => {
    hosting.adapter = coolingAdapter();
    render(<ContainerDiagnosticView />);
    expect(
      within(screen.getAllByTestId("segmented-control")[0])
        .getAllByRole("button")
        .map((tab) => tab.textContent),
    ).toEqual(["All", "Cooling", "Power", "Alarms"]);
    expect(screen.queryByRole("heading", { name: "Tanks" })).not.toBeInTheDocument();
    expect(screen.queryByRole("checkbox", { name: /tanks power/ })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Cooling" }));
    expect(screen.getByRole("heading", { name: "Cooling" })).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Container cooling system schematic" })).toBeInTheDocument();
    expect(screen.getByRole("img", { name: "Pump speed: 50.0 Hz" })).toBeInTheDocument();
    expect(screen.queryByLabelText("Cooling readings")).not.toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Power" })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Power" }));
    expect(screen.getByRole("heading", { name: "Power" })).toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: "PDU 1 power" })).toBeInTheDocument();
    // Lighting sits after the power table now that there is no Controls section.
    expect(await screen.findByRole("checkbox", { name: "Tank lights" })).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Cooling" })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Alarms" }));
    expect(screen.getByRole("heading", { name: "Alarms" })).toBeInTheDocument();
    // Nothing active: the card is only the quiet state, without the title or actions.
    expect(screen.queryByRole("heading", { name: "Active plant alarms" })).not.toBeInTheDocument();
    expect(screen.getByText("No active alarms")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /buzzer|Reset alarms/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Controls" })).not.toBeInTheDocument();
    expect(screen.queryByRole("checkbox", { name: "Tank lights" })).not.toBeInTheDocument();
    // Cooling equipment is controlled under the Cooling schematic now.
    expect(screen.queryByRole("checkbox", { name: "Coolant pump" })).not.toBeInTheDocument();
    expect(screen.queryByRole("checkbox", { name: "AC 1" })).not.toBeInTheDocument();
  });

  test("offers the Controllers tab only when the adapter serves controller diagnostics", () => {
    hosting.adapter = { getControllerDiagnostics: () => new Promise(() => {}) } as unknown as MinerAdapter;
    render(<ContainerDiagnosticView />);
    expect(screen.getByRole("button", { name: "Controllers" })).toBeInTheDocument();
  });

  test("polls plant-level telemetry on every tab", () => {
    render(<ContainerDiagnosticView />);
    expect(useTelemetry).toHaveBeenCalledWith({ level: ["miner"] });
    for (const name of ["Cooling", "Power", "Alarms"]) {
      vi.mocked(useTelemetry).mockClear();
      fireEvent.click(screen.getByRole("button", { name }));
      expect(useTelemetry).toHaveBeenCalledWith({ level: ["miner"] });
    }
    expect(vi.mocked(useTelemetry).mock.calls.every(([options]) => options?.level?.length === 1)).toBe(true);
  });

  test("switches the cooling section between the schematic and a table of readings in flow order", () => {
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Cooling" }));
    expect(screen.getByRole("region", { name: "Container cooling system schematic" })).toBeInTheDocument();
    expect(screen.queryByLabelText("Cooling readings")).not.toBeInTheDocument();

    showTable();
    expect(screen.queryByRole("region", { name: "Container cooling system schematic" })).not.toBeInTheDocument();
    const table = within(screen.getByLabelText("Cooling readings"));
    expect(table.getAllByRole("term").map((term) => term.textContent)).toEqual([
      "Left tank outlet temperature",
      "Right tank outlet temperature",
      "Left tank fluid level",
      "Right tank fluid level",
      "Pump inlet pressure",
      "Pump speed",
      "Pump outlet pressure",
      "Flow rate",
      "Dry cooler inlet pressure",
      "Dry cooler inlet temperature",
      "Dry cooler outlet pressure",
    ]);
    const readings: Array<[string, string]> = [
      ["Flow rate", "42.6 GPM"],
      ["Pump speed", "50.0 Hz"],
      ["Pump inlet pressure", "28.2 psi"],
      ["Pump outlet pressure", "42.6 psi"],
      ["Dry cooler inlet pressure", "42.6 psi"],
      ["Dry cooler outlet pressure", "28.2 psi"],
    ];
    for (const [label, value] of readings) expect(tableReading(label)).toHaveTextContent(value);
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /readings/ })).not.toBeInTheDocument();

    act(() => {
      useMinerStore.getState().telemetry.mergeTelemetry(toCanonicalContainer({}, {}, {}, "ct1", NaN).telemetry);
    });
    for (const [label] of readings) expect(tableReading(label)).toHaveTextContent("—");
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Diagram" }));
    expect(screen.getByRole("region", { name: "Container cooling system schematic" })).toBeInTheDocument();
  });

  test("keeps bank and pump flow in the selected units", () => {
    useMinerStore.getState().ui.setFlowUnit("L/min");
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Cooling" }));
    expect(screen.getByRole("img", { name: "Flow rate: 161.3 L/min" })).toBeInTheDocument();
    showTable();
    expect(tableReading("Flow rate")).toHaveTextContent("161.3 L/min");
  });

  test("draws the live readings on the cooling schematic", () => {
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Cooling" }));
    expect(screen.getByRole("region", { name: "Left tanks: 43.1 °C, 860.0 mm" })).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Right tanks: 43.5 °C, 870.0 mm" })).toBeInTheDocument();
    expect(screen.getByRole("img", { name: "Pump speed: 50.0 Hz" })).toBeInTheDocument();
    expect(screen.getByRole("img", { name: "Pump outlet pressure: 42.6 psi" })).toBeInTheDocument();
    expect(screen.getByRole("img", { name: "Dry cooler outlet pressure: 28.2 psi" })).toBeInTheDocument();
    expect(screen.getByRole("img", { name: "1: 85%, Healthy" })).toBeInTheDocument();
    // The fan widgets are gone: the schematic is the only fan view.
    expect(screen.queryByRole("button", { name: /Fan 1 info/ })).not.toBeInTheDocument();
    expect(screen.queryByText("85% PWM")).not.toBeInTheDocument();
  });

  test("shows measured fan power and health in the schematic, distinct from missing and stale readings", () => {
    const show = (coolingFan: { powerW?: number; alarmActive?: boolean }, timestamp?: string) =>
      act(() => {
        useMinerStore
          .getState()
          .telemetry.mergeTelemetry(
            toCanonicalContainer(
              {},
              {},
              { timestamp, coolingFans: [{ componentId: "dry-cooler-fan-1", speedPercent: 85, ...coolingFan }] },
              "ct1",
              NaN,
            ).telemetry,
          );
      });
    const fan = () => within(screen.getByRole("region", { name: "Dry cooler fans" })).getByRole("img");
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Cooling" }));

    show({ powerW: 3_480 }, new Date().toISOString());
    expect(fan()).toHaveAccessibleName("1: 85%, power 3.5 kW, Healthy");
    expect(fan()).toHaveTextContent("3.5 kW");

    show({ powerW: 999.6 }, new Date().toISOString());
    expect(fan()).toHaveTextContent("1.0 kW");

    show({ powerW: 47 }, new Date().toISOString());
    expect(fan()).toHaveTextContent("47 W");

    show({ powerW: 0 }, new Date().toISOString());
    expect(fan()).toHaveTextContent("0 W");

    // Measured draw only: a missing reading is never shown as zero.
    show({}, new Date().toISOString());
    expect(fan()).toHaveAccessibleName("1: 85%, Healthy");
    expect(fan()).not.toHaveTextContent("0 W");

    show({ powerW: 3_480, alarmActive: true }, new Date().toISOString());
    expect(fan()).toHaveAccessibleName("1: 85%, power 3.5 kW, Fault, critical");

    show({ powerW: 3_480 }, new Date(Date.now() - 60_000).toISOString());
    expect(fan()).toHaveAccessibleName("1: speed unavailable, power Stale, Healthy");
    expect(fan()).not.toHaveTextContent("3.5 kW");
  });

  test("marks fan power stale once its snapshot ages past the plant window", () => {
    vi.useFakeTimers();
    try {
      render(<ContainerDiagnosticView />);
      fireEvent.click(screen.getByRole("button", { name: "Cooling" }));
      act(() => {
        useMinerStore.getState().telemetry.mergeTelemetry(
          toCanonicalContainer(
            {},
            {},
            {
              timestamp: new Date().toISOString(),
              coolingFans: [{ componentId: "dry-cooler-fan-1", speedPercent: 85, powerW: 3_480 }],
            },
            "ct1",
            NaN,
          ).telemetry,
        );
      });
      expect(screen.getByRole("img", { name: "1: 85%, power 3.5 kW, Healthy" })).toBeInTheDocument();

      act(() => vi.advanceTimersByTime(46_000));
      expect(screen.getByRole("img", { name: "1: speed unavailable, power Stale, Healthy" })).toBeInTheDocument();
      expect(screen.queryByText("3.5 kW")).not.toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });

  test("shows no cooling controls when the adapter cannot read container settings", () => {
    hosting.adapter = { setContainerControl: vi.fn() } as unknown as MinerAdapter;
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Cooling" }));
    expect(screen.queryByRole("region", { name: /controls$/ })).not.toBeInTheDocument();
    expect(screen.queryByText(/cooling controls/)).not.toBeInTheDocument();
    expect(screen.queryByRole("checkbox", { name: "Coolant pump power" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Manage/ })).not.toBeInTheDocument();
    // The readings do not depend on the controls.
    showTable();
    expect(tableReading("Flow rate")).toHaveTextContent("42.6 GPM");
  });

  const coolingAdapter = (overrides: Partial<MinerAdapter> = {}) =>
    ({
      getContainerSettings: vi.fn().mockResolvedValue(settings()),
      setContainerControl: vi.fn(),
      setContainerSetpoint: vi.fn(),
      setMainCircuitBreakerState: vi.fn(),
      muteContainerAlarm: vi.fn(),
      runDryCoolerFanReversal: vi.fn(),
      getCurrentTelemetry: vi.fn().mockResolvedValue(createEmptyTelemetryState()),
      ...overrides,
    }) as unknown as MinerAdapter;

  test("lays out one card per piece of cooling equipment with its switch, setting, and Manage modal", async () => {
    hosting.adapter = coolingAdapter();
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Cooling" }));
    expect(screen.getByText("Loading cooling controls…")).toBeInTheDocument();

    const pump = within(await screen.findByRole("region", { name: "Coolant pump controls" }));
    expect(pump.getByRole("checkbox", { name: "Coolant pump power" })).toBeChecked();
    expect(pump.getByText("50 Hz")).toBeInTheDocument();
    // Settings are edited in a modal, not inline.
    expect(pump.queryByLabelText("Pump speed (Hz)")).not.toBeInTheDocument();
    fireEvent.click(pump.getByRole("button", { name: "Manage coolant pump" }));
    const pumpModal = within(screen.getByRole("dialog", { name: "Manage pump speed settings" }));
    expect(pumpModal.getByLabelText("Pump speed (Hz)")).toHaveValue("50");
    fireEvent.click(pumpModal.getByRole("button", { name: /close/i }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

    const cooler = within(screen.getByRole("region", { name: "Dry cooler controls" }));
    expect(cooler.getByRole("checkbox", { name: "Dry cooler power" })).toBeChecked();
    expect(cooler.getByText("Auto · 18°C")).toBeInTheDocument();
    fireEvent.click(cooler.getByRole("button", { name: "Manage dry cooler" }));
    const coolerModal = within(screen.getByRole("dialog", { name: "Manage dry cooler settings" }));
    expect(coolerModal.getByRole("button", { name: "Auto" })).toBeInTheDocument();
    expect(coolerModal.getByLabelText("Target inlet temperature (°C)")).toHaveValue("18");
    fireEvent.click(coolerModal.getByRole("button", { name: /close/i }));

    const fanReversal = within(screen.getByRole("region", { name: "Fan reversal" }));
    expect(fanReversal.getByText("5 min")).toBeInTheDocument();
    expect(fanReversal.getByRole("button", { name: "Run fan reversal" })).toBeInTheDocument();
    fireEvent.click(fanReversal.getByRole("button", { name: "Manage fan reversal" }));
    const reversalModal = within(screen.getByRole("dialog", { name: "Manage fan reversal settings" }));
    const user = userEvent.setup();
    await user.click(reversalModal.getByRole("button", { name: "Duration" }));
    const options = await screen.findAllByRole("option", { hidden: true });
    await user.click(options.find((option) => option.textContent?.includes("10 min"))!);
    fireEvent.click(reversalModal.getAllByRole("button", { name: "Done" })[0]);
    expect(fanReversal.getByText("10 min")).toBeInTheDocument();

    const airConditioner = within(screen.getByRole("region", { name: "Air conditioner 1 controls" }));
    expect(airConditioner.getByRole("checkbox", { name: "Air conditioner 1 power" })).not.toBeChecked();
    expect(airConditioner.getByText("24°C")).toBeInTheDocument();
    fireEvent.click(airConditioner.getByRole("button", { name: "Manage air conditioner 1" }));
    const airModal = within(screen.getByRole("dialog", { name: "Manage air conditioner 1 settings" }));
    expect(airModal.getByLabelText("Target temperature (°C)")).toHaveValue("24");
    fireEvent.click(airModal.getByRole("button", { name: /close/i }));

    // Whole-container and non-cooling controls stay out of the Cooling section.
    expect(screen.queryByRole("region", { name: "Main circuit breaker controls" })).not.toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Lighting controls" })).not.toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Tank lights controls" })).not.toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Container alarms" })).not.toBeInTheDocument();
    expect(screen.queryByText("Changes save automatically.")).not.toBeInTheDocument();
  });

  test("shows the main circuit breaker beside the tank lights in the Power section", async () => {
    hosting.adapter = coolingAdapter();
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Power" }));
    const power = within(screen.getByRole("region", { name: "Power" }));
    const breaker = within(await power.findByRole("region", { name: "Main circuit breaker controls" }));
    expect(breaker.getByText("Closed")).toBeInTheDocument();
    expect(breaker.getByText(/^Affects the whole container\./)).toBeInTheDocument();
    expect(breaker.getByLabelText("Main circuit breaker closed")).toBeChecked();
    expect(power.getByRole("checkbox", { name: "Tank lights" })).toBeInTheDocument();
    // The breaker is not a cooling control.
    fireEvent.click(screen.getByRole("button", { name: "Cooling" }));
    expect(screen.queryByRole("region", { name: "Main circuit breaker controls" })).not.toBeInTheDocument();
  });

  test("saves a setting from its Manage modal, confirms it by re-reading, and shows it on the card", async () => {
    const getContainerSettings = vi
      .fn()
      .mockResolvedValueOnce(settings())
      .mockResolvedValue(
        settings({
          setpoints: settings().setpoints.map((item) =>
            item.name === "coolant_pump_speed_hz" ? { ...item, value: 45 } : item,
          ),
        }),
      );
    hosting.adapter = coolingAdapter({
      getContainerSettings,
      setContainerSetpoint: vi.fn().mockResolvedValue(undefined),
    });
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Cooling" }));
    const pump = within(await screen.findByRole("region", { name: "Coolant pump controls" }));
    fireEvent.click(pump.getByRole("button", { name: "Manage coolant pump" }));
    const modal = within(screen.getByRole("dialog", { name: "Manage pump speed settings" }));
    const input = modal.getByLabelText("Pump speed (Hz)");

    // Out of the documented range: nothing is sent and the range is spelled out.
    fireEvent.change(input, { target: { value: "65" } });
    fireEvent.click(modal.getAllByRole("button", { name: "Save" })[0]);
    expect(await modal.findByText("Enter a value from 20–60 Hz.")).toBeInTheDocument();
    expect(hosting.adapter.setContainerSetpoint).not.toHaveBeenCalled();

    fireEvent.change(input, { target: { value: "45" } });
    fireEvent.click(modal.getAllByRole("button", { name: "Save" })[0]);
    await waitFor(() =>
      expect(hosting.adapter!.setContainerSetpoint).toHaveBeenCalledWith(
        "coolant_pump_speed_hz",
        45,
        expect.anything(),
      ),
    );
    await waitFor(() =>
      expect(screen.queryByRole("dialog", { name: "Manage pump speed settings" })).not.toBeInTheDocument(),
    );
    expect(pump.getByText("45 Hz")).toBeInTheDocument();
    expect(getContainerSettings).toHaveBeenCalledTimes(2);
  });

  test("keeps a saved setting on the card after leaving and reopening the Cooling section", async () => {
    const getContainerSettings = vi
      .fn()
      .mockResolvedValueOnce(settings())
      .mockResolvedValue(
        settings({
          setpoints: settings().setpoints.map((item) =>
            item.name === "coolant_pump_speed_hz" ? { ...item, value: 45 } : item,
          ),
        }),
      );
    hosting.adapter = coolingAdapter({
      getContainerSettings,
      setContainerSetpoint: vi.fn().mockResolvedValue(undefined),
    });
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Cooling" }));
    const pump = within(await screen.findByRole("region", { name: "Coolant pump controls" }));
    fireEvent.click(pump.getByRole("button", { name: "Manage coolant pump" }));
    const modal = within(screen.getByRole("dialog", { name: "Manage pump speed settings" }));
    fireEvent.change(modal.getByLabelText("Pump speed (Hz)"), { target: { value: "45" } });
    fireEvent.click(modal.getAllByRole("button", { name: "Save" })[0]);
    await waitFor(() => expect(pump.getByText("45 Hz")).toBeInTheDocument());

    // The section is hidden on the Power tab; coming back must not fall back to the first read.
    fireEvent.click(screen.getByRole("button", { name: "Power" }));
    expect(screen.queryByRole("region", { name: "Coolant pump controls" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Cooling" }));
    const reopened = within(await screen.findByRole("region", { name: "Coolant pump controls" }));
    expect(reopened.getByText("45 Hz")).toBeInTheDocument();
    expect(getContainerSettings).toHaveBeenCalledTimes(2);
  });

  test("keeps a cooling write and its confirming read alive across a tab change", async () => {
    const write = createDeferred<void>();
    let signal: AbortSignal | undefined;
    const getContainerSettings = vi
      .fn()
      .mockResolvedValueOnce(settings())
      .mockResolvedValue(
        settings({
          controls: settings().controls.map((control) =>
            control.name === "coolant_pump" ? { ...control, enabled: false } : control,
          ),
        }),
      );
    hosting.adapter = coolingAdapter({
      getContainerSettings,
      setContainerControl: vi.fn((_name: string, _value: boolean, params?: { signal?: AbortSignal }) => {
        signal = params?.signal;
        return write.promise;
      }),
    });
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Cooling" }));
    const pump = within(await screen.findByRole("region", { name: "Coolant pump controls" }));
    fireEvent.click(pump.getByRole("checkbox", { name: "Coolant pump power" }));
    fireEvent.click(
      within(screen.getByRole("dialog", { name: "Turn off Coolant pump?" })).getByRole("button", { name: "Turn off" }),
    );
    await waitFor(() => expect(hosting.adapter!.setContainerControl).toHaveBeenCalledOnce());

    // Leaving for Power while the controller still works on the write neither cancels it nor loses
    // its confirming read.
    fireEvent.click(screen.getByRole("button", { name: "Power" }));
    expect(screen.queryByRole("checkbox", { name: "Coolant pump power" })).not.toBeInTheDocument();
    expect(signal?.aborted).toBe(false);
    await act(async () => write.resolve());
    await waitFor(() => expect(getContainerSettings).toHaveBeenCalledTimes(2));
    expect(pushToast).toHaveBeenCalledWith({ message: "Coolant pump power turned off.", status: "success" });

    fireEvent.click(screen.getByRole("button", { name: "Cooling" }));
    expect(screen.getByRole("checkbox", { name: "Coolant pump power" })).not.toBeChecked();
    expect(hosting.adapter.setContainerControl).toHaveBeenCalledOnce();
  });

  test("writes the chosen dry cooler mode even when the target's confirming read shows another mode", async () => {
    const initial = settings();
    const withTarget = (value: number) =>
      initial.setpoints.map((item) => (item.name === "dry_cooler_auto_temp_c" ? { ...item, value } : item));
    const getContainerSettings = vi
      .fn()
      .mockResolvedValueOnce(initial)
      // Another operator switched the cooler to Manual while the target was being saved.
      .mockResolvedValueOnce(
        settings({
          controls: initial.controls.map((item) =>
            item.name === "dry_cooler_auto" ? { ...item, enabled: false } : item,
          ),
          setpoints: withTarget(20),
        }),
      )
      .mockResolvedValue(settings({ setpoints: withTarget(20) }));
    hosting.adapter = coolingAdapter({
      getContainerSettings,
      setContainerSetpoint: vi.fn().mockResolvedValue(undefined),
      setContainerControl: vi.fn().mockResolvedValue(undefined),
    });
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Cooling" }));
    const cooler = within(await screen.findByRole("region", { name: "Dry cooler controls" }));
    fireEvent.click(cooler.getByRole("button", { name: "Manage dry cooler" }));
    const modal = within(screen.getByRole("dialog", { name: "Manage dry cooler settings" }));
    fireEvent.change(modal.getByLabelText("Target inlet temperature (°C)"), { target: { value: "20" } });
    fireEvent.click(modal.getAllByRole("button", { name: "Save" })[0]);

    // The operator saved Auto, so Auto is written back even though the form was already showing it.
    await waitFor(() =>
      expect(hosting.adapter!.setContainerControl).toHaveBeenCalledWith("dry_cooler_auto", true, expect.anything()),
    );
    await waitFor(() =>
      expect(screen.queryByRole("dialog", { name: "Manage dry cooler settings" })).not.toBeInTheDocument(),
    );
    expect(cooler.getByText("Auto · 20°C")).toBeInTheDocument();
  });

  test("switches the dry cooler to manual from its Manage modal, writing the fan speed before the mode", async () => {
    const manual = { name: "dry_cooler_manual_speed_percent", value: 40, unit: "%" };
    const initial = settings({ setpoints: [...settings().setpoints, manual] });
    const getContainerSettings = vi
      .fn()
      .mockResolvedValueOnce(initial)
      .mockResolvedValueOnce(
        settings({
          setpoints: [...settings().setpoints, { ...manual, value: 60 }],
        }),
      )
      .mockResolvedValue(
        settings({
          controls: initial.controls.map((item) =>
            item.name === "dry_cooler_auto" ? { ...item, enabled: false } : item,
          ),
          setpoints: [...settings().setpoints, { ...manual, value: 60 }],
        }),
      );
    const calls: string[] = [];
    hosting.adapter = coolingAdapter({
      getContainerSettings,
      setContainerSetpoint: vi.fn((name: string) => {
        calls.push(name);
        return Promise.resolve();
      }),
      setContainerControl: vi.fn((name: string) => {
        calls.push(name);
        return Promise.resolve();
      }),
    });
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Cooling" }));
    const cooler = within(await screen.findByRole("region", { name: "Dry cooler controls" }));
    fireEvent.click(cooler.getByRole("button", { name: "Manage dry cooler" }));
    const modal = within(screen.getByRole("dialog", { name: "Manage dry cooler settings" }));
    fireEvent.click(modal.getByRole("button", { name: "Manual" }));
    expect(modal.queryByLabelText("Target inlet temperature (°C)")).not.toBeInTheDocument();
    const speed = modal.getByLabelText("Fan speed (%)");
    expect(speed).toHaveValue("40");
    fireEvent.change(speed, { target: { value: "60" } });
    fireEvent.click(modal.getAllByRole("button", { name: "Save" })[0]);

    await waitFor(() => expect(calls).toEqual(["dry_cooler_manual_speed_percent", "dry_cooler_auto"]));
    expect(hosting.adapter.setContainerSetpoint).toHaveBeenCalledWith(
      "dry_cooler_manual_speed_percent",
      60,
      expect.anything(),
    );
    expect(hosting.adapter.setContainerControl).toHaveBeenCalledWith("dry_cooler_auto", false, expect.anything());
    await waitFor(() =>
      expect(screen.queryByRole("dialog", { name: "Manage dry cooler settings" })).not.toBeInTheDocument(),
    );
    expect(cooler.getByText("Manual · 60%")).toBeInTheDocument();
  });

  test("does not change the dry cooler mode when its target cannot be saved first", async () => {
    const manual = { name: "dry_cooler_manual_speed_percent", value: 40, unit: "%" };
    hosting.adapter = coolingAdapter({
      getContainerSettings: vi.fn().mockResolvedValue(settings({ setpoints: [...settings().setpoints, manual] })),
      setContainerSetpoint: vi.fn().mockRejectedValue(new Error("Disconnected")),
    });
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Cooling" }));
    const cooler = within(await screen.findByRole("region", { name: "Dry cooler controls" }));
    fireEvent.click(cooler.getByRole("button", { name: "Manage dry cooler" }));
    const modal = within(screen.getByRole("dialog", { name: "Manage dry cooler settings" }));
    fireEvent.click(modal.getByRole("button", { name: "Manual" }));
    fireEvent.change(modal.getByLabelText("Fan speed (%)"), { target: { value: "60" } });
    fireEvent.click(modal.getAllByRole("button", { name: "Save" })[0]);

    expect(await modal.findByText(/Disconnected/)).toBeInTheDocument();
    expect(hosting.adapter.setContainerSetpoint).toHaveBeenCalledOnce();
    expect(hosting.adapter.setContainerControl).not.toHaveBeenCalled();
    expect(screen.getByRole("dialog", { name: "Manage dry cooler settings" })).toBeInTheDocument();
    expect(modal.getAllByRole("button", { name: "Save" })[0]).toBeEnabled();
    expect(cooler.getByText("Auto · 18°C")).toBeInTheDocument();
  });

  test("closes the Manage modal after a confirmed save even when live readings cannot be refreshed", async () => {
    hosting.adapter = coolingAdapter({
      getContainerSettings: vi
        .fn()
        .mockResolvedValueOnce(settings())
        .mockResolvedValue(
          settings({
            setpoints: settings().setpoints.map((item) =>
              item.name === "coolant_pump_speed_hz" ? { ...item, value: 45 } : item,
            ),
          }),
        ),
      setContainerSetpoint: vi.fn().mockResolvedValue(undefined),
      getCurrentTelemetry: vi.fn().mockRejectedValue(new Error("Offline")),
    });
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Cooling" }));
    const pump = within(await screen.findByRole("region", { name: "Coolant pump controls" }));
    fireEvent.click(pump.getByRole("button", { name: "Manage coolant pump" }));
    const modal = within(screen.getByRole("dialog", { name: "Manage pump speed settings" }));
    fireEvent.change(modal.getByLabelText("Pump speed (Hz)"), { target: { value: "45" } });
    fireEvent.click(modal.getAllByRole("button", { name: "Save" })[0]);

    await waitFor(() =>
      expect(screen.queryByRole("dialog", { name: "Manage pump speed settings" })).not.toBeInTheDocument(),
    );
    expect(pump.getByText("45 Hz")).toBeInTheDocument();
    expect(pushToast).toHaveBeenCalledWith(
      expect.objectContaining({ message: expect.stringMatching(/saved\. Live readings could not be refreshed\.$/) }),
    );
    expect(hosting.adapter.setContainerSetpoint).toHaveBeenCalledOnce();
  });

  test("keeps Save clickable when a fan reversal starts while the dry cooler modal is open", async () => {
    hosting.adapter = coolingAdapter();
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Cooling" }));
    const cooler = within(await screen.findByRole("region", { name: "Dry cooler controls" }));
    fireEvent.click(cooler.getByRole("button", { name: "Manage dry cooler" }));
    const modal = within(screen.getByRole("dialog", { name: "Manage dry cooler settings" }));
    const target = modal.getByLabelText("Target inlet temperature (°C)");
    act(() =>
      recordFanReversalReadback(useMinerStore.getState().connectionGeneration, {
        status: { state: "inProgress", durationMinutes: 4 },
        readAtMs: Date.now(),
      }),
    );
    expect(await modal.findByText("Dry cooler settings are locked while the fan reversal runs.")).toBeInTheDocument();
    const save = modal.getAllByRole("button", { name: "Save" })[0];
    expect(save).toBeEnabled();

    // A changed value is refused at the point of writing; nothing is sent.
    fireEvent.change(target, { target: { value: "20" } });
    fireEvent.click(save);
    await waitFor(() => expect(modal.getAllByText(/locked while the fan reversal runs/)).toHaveLength(2));
    expect(hosting.adapter.setContainerSetpoint).not.toHaveBeenCalled();
    expect(screen.getByRole("dialog", { name: "Manage dry cooler settings" })).toBeInTheDocument();

    // An unchanged value is a no-op and still closes.
    fireEvent.change(target, { target: { value: "18" } });
    fireEvent.click(save);
    await waitFor(() =>
      expect(screen.queryByRole("dialog", { name: "Manage dry cooler settings" })).not.toBeInTheDocument(),
    );
    expect(hosting.adapter.setContainerSetpoint).not.toHaveBeenCalled();
    expect(hosting.adapter.setContainerControl).not.toHaveBeenCalled();
  });

  test("writes a cooling control from the Cooling section and confirms it by re-reading", async () => {
    const getContainerSettings = vi
      .fn()
      .mockResolvedValueOnce(settings())
      .mockResolvedValue(
        settings({
          controls: settings().controls.map((control) =>
            control.name === "coolant_pump" ? { ...control, enabled: false } : control,
          ),
        }),
      );
    hosting.adapter = {
      getContainerSettings,
      setContainerControl: vi.fn().mockResolvedValue(undefined),
      setContainerSetpoint: vi.fn(),
      getCurrentTelemetry: vi.fn().mockResolvedValue(createEmptyTelemetryState()),
    } as unknown as MinerAdapter;
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Cooling" }));
    const pump = within(await screen.findByRole("region", { name: "Coolant pump controls" }));
    fireEvent.click(pump.getByRole("checkbox", { name: "Coolant pump power" }));
    expect(hosting.adapter.setContainerControl).not.toHaveBeenCalled();
    const dialog = screen.getByRole("dialog", { name: "Turn off Coolant pump?" });
    fireEvent.click(within(dialog).getByRole("button", { name: "Turn off" }));
    await waitFor(() =>
      expect(hosting.adapter!.setContainerControl).toHaveBeenCalledWith("coolant_pump", false, expect.anything()),
    );
    await waitFor(() => expect(pump.getByRole("checkbox", { name: "Coolant pump power" })).not.toBeChecked());
    expect(getContainerSettings).toHaveBeenCalledTimes(2);
  });

  test.each<{ reading: Partial<PlantTelemetry> | undefined; expected: string }>([
    { reading: { activeFeedCount: 0, health: "ok" }, expected: "Offline" },
    { reading: { activeFeedCount: 2, health: "ok" }, expected: "Online" },
    { reading: { activeFeedCount: 0, health: "fault" }, expected: "Fault" },
    { reading: { activeFeedCount: 2, health: "offline" }, expected: "Offline" },
    { reading: { powered: false, activeFeedCount: 2 }, expected: "Offline" },
    { reading: { powered: true }, expected: "Online" },
    { reading: { health: "ok" }, expected: "Unknown" },
    { reading: {}, expected: "Unknown" },
    { reading: undefined, expected: "Unknown" },
  ])("shows PDU status $expected for $reading", ({ reading, expected }) => {
    useMinerStore.getState().telemetry.clearAllData();
    if (reading) {
      const telemetry = createEmptyTelemetryState();
      telemetry.plant.set(pduId, { componentId: pduId, ...reading });
      useMinerStore.getState().telemetry.mergeTelemetry(telemetry);
    }
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Power" }));
    const dot = screen.getByRole("img", { name: `PDU 1 status: ${expected}` });
    expect(dot).toHaveAttribute("title", expected);
    // Only a status that needs attention is spelled out beside the name.
    const row = within(dot.closest("tr")!);
    if (expected === "Online") expect(row.queryByText("Online")).not.toBeInTheDocument();
    else expect(row.getByText(expected)).toBeInTheDocument();
  });

  test.each([
    [true, "The controller reports an active alarm but does not list it."],
    [false, "No active alarms"],
    [undefined, "Alarm state not reported"],
  ] as const)("describes alarm activity %s without inventing arming state", (alarmActive, expected) => {
    const telemetry = createEmptyTelemetryState();
    telemetry.plant.set(plantId, { componentId: plantId, alarmActive });
    useMinerStore.getState().telemetry.mergeTelemetry(telemetry);
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Alarms" }));
    expect(screen.getByText(expected)).toBeInTheDocument();
    expect(screen.queryByText("Armed")).not.toBeInTheDocument();
    expect(screen.queryByRole("switch", { name: "Alarm" })).not.toBeInTheDocument();
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
  });

  test("lists active alarms by severity with alarm actions", () => {
    const telemetry = createEmptyTelemetryState();
    telemetry.plant.set(plantId, {
      componentId: plantId,
      alarmActive: true,
      buzzerActive: true,
      alarmMuteSupported: true,
      alarms: [
        { id: "ac-1-fault", name: "air conditioner #1 fault", severity: "error", componentId: "air-conditioner-1" },
        { id: "psu-limit", name: "power supply over-limit alarm", severity: "error", componentId: "air-conditioner-2" },
        { id: "breaker", name: "PDU 5 outlet 01 circuit breaker open", severity: "warning" },
      ],
    });
    useMinerStore.getState().telemetry.mergeTelemetry(telemetry);
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Alarms" }));
    const section = within(screen.getByRole("region", { name: "Container alarms" }));
    const rows = section.getAllByRole("row").slice(1);
    const cells = rows.map((row) =>
      within(row)
        .getAllByRole("cell")
        .map((cell) => cell.textContent),
    );
    expect(cells.map((row) => row.slice(0, 3))).toEqual([
      ["Error", "Air conditioner #1 fault", "Air conditioner 1"],
      ["Error", "Power supply over-limit alarm", "Air conditioner 2"],
      ["Warning", "PDU 5 outlet 01 circuit breaker open", "Component unknown"],
    ]);
    // The controller does not say when an alarm was raised; the column is when this browser first saw it.
    expect(section.getByRole("columnheader", { name: "First seen" })).toBeInTheDocument();
    expect(cells.every((row) => row[3]?.startsWith("Just now"))).toBe(true);
    expect(section.getByRole("button", { name: "Mute buzzer" })).toBeInTheDocument();
    // No controls response has said this controller can reset alarms, so there is no Reset button.
    expect(section.queryByRole("button", { name: "Reset alarms" })).not.toBeInTheDocument();
  });

  test("switches the tank lights through the shared queue, confirming first and re-reading after", async () => {
    const lightsOff = settings({
      controls: settings().controls.map((item) =>
        item.name === "tank_led_light" ? { ...item, enabled: false } : item,
      ),
    });
    hosting.adapter = coolingAdapter({
      getContainerSettings: vi.fn().mockResolvedValueOnce(settings()).mockResolvedValue(lightsOff),
      setContainerControl: vi.fn().mockResolvedValue(undefined),
    });
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Power" }));
    const lights = await screen.findByRole("checkbox", { name: "Tank lights" });
    expect(lights).toBeChecked();
    fireEvent.click(lights);
    expect(hosting.adapter.setContainerControl).not.toHaveBeenCalled();
    const dialog = screen.getByRole("dialog", { name: "Turn off Tank lights?" });
    fireEvent.click(within(dialog).getByRole("button", { name: "Turn off" }));

    await waitFor(() =>
      expect(hosting.adapter!.setContainerControl).toHaveBeenCalledWith("tank_led_light", false, expect.anything()),
    );
    await waitFor(() => expect(screen.getByRole("checkbox", { name: "Tank lights" })).not.toBeChecked());
    expect(hosting.adapter.getContainerSettings).toHaveBeenCalledTimes(2);
    expect(pushToast).toHaveBeenCalledWith({ message: "Tank lights turned off.", status: "success" });
  });

  test("runs Cooling and Power writes through one queue", async () => {
    hosting.isFleetHosted = false;
    const reread = createDeferred<ContainerSettings>();
    hosting.adapter = coolingAdapter({
      getContainerSettings: vi
        .fn()
        .mockResolvedValueOnce(settings())
        .mockImplementationOnce(() => reread.promise)
        .mockResolvedValue(settings()),
      setContainerControl: vi.fn().mockResolvedValue(undefined),
      setMainCircuitBreakerState: vi.fn().mockResolvedValue(undefined),
    });
    try {
      render(<ContainerDiagnosticView />);
      const breaker = await screen.findByLabelText("Main circuit breaker closed");
      expect(breaker).toBeEnabled();
      fireEvent.click(screen.getByRole("checkbox", { name: "Coolant pump power" }));
      fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Turn off" }));
      await waitFor(() => expect(hosting.adapter!.setContainerControl).toHaveBeenCalledOnce());

      // The pump write is still waiting for its confirming read, so the Power switches wait too.
      expect(screen.getByLabelText("Main circuit breaker closed")).toBeDisabled();
      expect(screen.getByRole("checkbox", { name: "Tank lights" })).toBeDisabled();
      await act(async () => reread.resolve(settings()));
      await waitFor(() => expect(screen.getByLabelText("Main circuit breaker closed")).toBeEnabled());
    } finally {
      hosting.isFleetHosted = true;
    }
  });

  test("follows control states from a telemetry poll sent after the last read, not before it", async () => {
    hosting.adapter = coolingAdapter();
    // A poll already in flight when the page opened: its sequence number predates the controls read.
    const earlier = useMinerStore.getState().beginStoreWrite();
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Cooling" }));
    const pump = await screen.findByRole("checkbox", { name: "Coolant pump power" });
    expect(pump).toBeChecked();
    const poll = (enabled: boolean, requestId: number) =>
      act(() => {
        const telemetry = createEmptyTelemetryState();
        telemetry.plant.set(plantId, {
          componentId: plantId,
          controls: [{ name: "coolant_pump", enabled, stateKnown: true }],
        });
        useMinerStore.getState().telemetry.mergeTelemetry(telemetry, requestId);
      });

    await poll(false, earlier.requestId);
    expect(screen.getByRole("checkbox", { name: "Coolant pump power" })).toBeChecked();
    await poll(false, useMinerStore.getState().beginStoreWrite().requestId);
    await waitFor(() => expect(screen.getByRole("checkbox", { name: "Coolant pump power" })).not.toBeChecked());
    expect(hosting.adapter.setContainerControl).not.toHaveBeenCalled();
  });

  const addFeeds = (
    states: Array<"ENABLED" | "DISABLED" | "UNSPECIFIED">,
    readings: Array<Partial<PlantTelemetry>> = [],
  ) => {
    const state = useMinerStore.getState();
    const owner = state.hardware.plant.get(pduId)!.ref.owner;
    const plant = new Map(state.hardware.plant);
    const telemetry = createEmptyTelemetryState();
    states.forEach((feedState, index) => {
      const name = `PDU 1-outlet-0${index + 1}`;
      const id = feedId(name);
      plant.set(id, { ref: { id, kind: "plant", owner }, kind: "powerFeed", name });
      telemetry.plant.set(id, {
        componentId: id,
        operatingState: `POWER_FEED_STATE_${feedState}`,
        ...readings[index],
      });
    });
    seedHardware({ ...state.hardware, plant });
    state.telemetry.mergeTelemetry(telemetry);
  };

  test("shows PDU electrical readings and lists each outlet with its module and readings", () => {
    const reading = (value: number, units: "W" | "V" | "A" | "kWh") => ({ latest: { value, units } });
    const telemetry = createEmptyTelemetryState();
    telemetry.plant.set(pduId, {
      componentId: pduId,
      powered: true,
      health: "ok",
      totalPower: reading(61_250, "W"),
      activeEnergy: reading(12_345.6, "kWh"),
      voltageAb: reading(480.1, "V"),
      voltageBc: reading(479.6, "V"),
      voltageCa: reading(481.2, "V"),
      currentA: reading(72.4, "A"),
      currentB: reading(71.9, "A"),
      currentC: reading(73.1, "A"),
    });
    useMinerStore.getState().telemetry.mergeTelemetry(telemetry);
    addFeeds(
      ["ENABLED", "DISABLED"],
      [
        { phase: "PHASE_A", totalPower: reading(3_120, "W"), current: reading(6.5, "A"), voltage: reading(479.8, "V") },
        { phase: "PHASE_B" },
      ],
    );
    // One board reports the outlet that feeds it, which names the module on that outlet.
    const topology = useMinerStore.getState().hardware.topology;
    if (topology?.kind !== "container") throw new Error("expected a container");
    const module = [...topology.modules.values()].find((item) => item.location?.moduleSlot === 1)!;
    const tank = topology.tanks.get(module.tankId!)!;
    const boardId = module.hashboardIds[0];
    const hashboards = new Map(topology.hashboards);
    hashboards.set(boardId, { ...hashboards.get(boardId)!, powerFeedId: "PDU 1-outlet-01" });
    const hardware = useMinerStore.getState().hardware;
    seedHardware({ ...hardware, topology: { ...topology, hashboards } });
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Power" }));
    // One table: the container, then each PDU, with power, current, and voltage before the switch.
    const header = screen.getAllByRole("row")[0];
    expect(header).toHaveTextContent(/^Source\s*Power\s*Current\s*Voltage\s*Switch$/);
    const row = (name: string) => screen.getByRole("checkbox", { name }).closest("tr")!;
    const cells = (name: string) =>
      within(row(name))
        .getAllByRole("cell")
        .map((cell) => cell.textContent);
    // The container reads facility power, the same figure as Home.
    expect(cells("All PDUs power")).toEqual(["ContainerAll PDUs", "131.4 kW", "—", "—", ""]);
    // Three-phase readings read as one number: total current, mean line voltage. Phones fold
    // current and voltage under power instead.
    expect(cells("PDU 1 power")).toEqual(["PDU 11 of 2 off", "61.3 kW217.4 A · 480.3 V", "217.4 A", "480.3 V", ""]);
    expect(screen.queryByText("72.4 / 71.9 / 73.1 A")).not.toBeInTheDocument();
    expect(screen.queryByText("Energy")).not.toBeInTheDocument();
    expect(screen.queryByText("Outlets on")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "PDU 1 outlets" }));
    const rows = within(screen.getByRole("rowgroup", { name: "PDU 1 outlets" })).getAllByRole("row");
    expect(rows).toHaveLength(2);
    expect(rows[0]).toHaveTextContent(`T${tank.slot}-M01Outlet 013.1 kW6.5 A · 480 V6.5 A480 V`);
    expect(within(rows[0]).getByRole("img", { name: `T${tank.slot}-M01 status: Online` })).toBeInTheDocument();
    expect(rows[1]).toHaveTextContent("Outlet 02———");
    expect(within(rows[1]).getByRole("img", { name: "Outlet 02 status: Offline" })).toBeInTheDocument();
  });

  test("reads the container's current and voltage from its phases", () => {
    const state = useMinerStore.getState();
    const owner = state.hardware.plant.get(pduId)!.ref.owner;
    const plant = new Map(state.hardware.plant);
    const telemetry = createEmptyTelemetryState();
    for (const [phase, watts] of [
      ["PHASE_A", 41_200],
      ["PHASE_B", 41_500],
      ["PHASE_C", 42_100],
    ] as const) {
      const id = asComponentId(`container:ct1:phase:${phase}`);
      plant.set(id, { ref: { id, kind: "plant", owner }, kind: "phase", name: phase });
      telemetry.plant.set(id, {
        componentId: id,
        phase,
        totalPower: { latest: { value: watts, units: "W" } },
        current: { latest: { value: 86.2, units: "A" } },
        voltage: { latest: { value: 277.4, units: "V" } },
      });
    }
    seedHardware({ ...state.hardware, plant });
    state.telemetry.mergeTelemetry(telemetry);
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Power" }));
    const row = screen.getByRole("checkbox", { name: "All PDUs power" }).closest("tr")!;
    expect(row).toHaveTextContent("258.6 A");
    expect(row).toHaveTextContent("277.4 V");
  });

  test.each([
    ["PDU 1 power", "PDU 1"],
    ["All PDUs power", "all PDUs"],
  ])("%s switches every enabled outlet off after confirmation", async (name, label) => {
    const setPowerFeedState = vi.fn().mockResolvedValue(undefined);
    hosting.adapter = {
      setPowerFeedState,
      getCurrentTelemetry: vi.fn().mockResolvedValue(createEmptyTelemetryState()),
    } as unknown as MinerAdapter;
    addFeeds(["ENABLED", "ENABLED"]);
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Power" }));
    expect(screen.getByRole("checkbox", { name })).toBeChecked();
    fireEvent.click(screen.getByRole("checkbox", { name }));
    expect(setPowerFeedState).not.toHaveBeenCalled();
    const dialog = screen.getByRole("dialog", { name: `Power off ${label}?` });
    expect(dialog).toHaveTextContent("cuts line power to 2 outlets");
    fireEvent.click(within(dialog).getByRole("button", { name: "Power off" }));
    await waitFor(() => expect(hosting.adapter!.getCurrentTelemetry).toHaveBeenCalledWith(["miner"]));
    expect(setPowerFeedState.mock.calls.map(([id, enabled]) => [id, enabled])).toEqual([
      ["PDU 1-outlet-01", false],
      ["PDU 1-outlet-02", false],
    ]);
  });

  test("a partly-off PDU reads off, and its switch powers on only the outlets that are off", async () => {
    const setPowerFeedState = vi.fn().mockResolvedValue(undefined);
    hosting.adapter = {
      setPowerFeedState,
      getCurrentTelemetry: vi.fn().mockResolvedValue(createEmptyTelemetryState()),
    } as unknown as MinerAdapter;
    addFeeds(["ENABLED", "DISABLED"]);
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Power" }));
    expect(screen.getByRole("checkbox", { name: "PDU 1 power" })).not.toBeChecked();
    expect(screen.getByText("1 of 2 off")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: "PDU 1 power" }));
    const dialog = screen.getByRole("dialog", { name: "Power on PDU 1?" });
    expect(dialog).toHaveTextContent("restores line power to 1 outlet on PDU 1");
    expect(within(dialog).queryByRole("button", { name: "Power off" })).not.toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole("button", { name: "Power on" }));
    await waitFor(() => expect(setPowerFeedState).toHaveBeenCalledOnce());
    expect(setPowerFeedState).toHaveBeenCalledWith("PDU 1-outlet-02", true, expect.anything());
  });

  test("outlets stay collapsed until a PDU is opened, then switch one at a time", async () => {
    const setPowerFeedState = vi.fn().mockResolvedValue(undefined);
    hosting.adapter = {
      setPowerFeedState,
      getCurrentTelemetry: vi.fn().mockResolvedValue(createEmptyTelemetryState()),
    } as unknown as MinerAdapter;
    addFeeds(["ENABLED", "DISABLED"]);
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Power" }));
    const toggle = screen.getByRole("button", { name: "PDU 1 outlets" });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByRole("rowgroup", { name: "PDU 1 outlets" })).not.toBeInTheDocument();

    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    // The outlets open directly under the row of the PDU they belong to.
    const outlets = screen.getByRole("rowgroup", { name: "PDU 1 outlets" });
    expect(toggle.closest("tbody")!.nextElementSibling).toBe(outlets);
    const region = within(outlets);
    expect(region.getByRole("checkbox", { name: "PDU 1-outlet-01 power" })).toBeChecked();
    expect(region.getByRole("checkbox", { name: "PDU 1-outlet-02 power" })).not.toBeChecked();
    expect(region.getByRole("img", { name: "Outlet 02 status: Offline" })).toBeInTheDocument();

    fireEvent.click(region.getByRole("checkbox", { name: "PDU 1-outlet-01 power" }));
    const dialog = screen.getByRole("dialog", { name: "Power off Outlet 01 on PDU 1?" });
    expect(dialog).toHaveTextContent("cuts line power to the module on this outlet");
    fireEvent.click(within(dialog).getByRole("button", { name: "Power off" }));
    await waitFor(() => expect(setPowerFeedState).toHaveBeenCalledOnce());
    expect(setPowerFeedState).toHaveBeenCalledWith("PDU 1-outlet-01", false, expect.anything());

    fireEvent.click(toggle);
    expect(screen.queryByRole("rowgroup", { name: "PDU 1 outlets" })).not.toBeInTheDocument();
  });

  test("locks PDU switches while an outlet mapping run is active", () => {
    hosting.adapter = { setPowerFeedState: vi.fn() } as unknown as MinerAdapter;
    addFeeds(["ENABLED", "ENABLED"]);
    render(
      <FeedMappingContext.Provider value={{ run: { status: "running" } } as FeedMappingState}>
        <ContainerDiagnosticView />
      </FeedMappingContext.Provider>,
    );
    fireEvent.click(screen.getByRole("button", { name: "Power" }));
    expect(screen.getByText(/Outlet mapping is running/)).toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: "PDU 1 power" })).toBeDisabled();
    expect(screen.getByRole("checkbox", { name: "All PDUs power" })).toBeDisabled();
    fireEvent.click(screen.getByRole("button", { name: "PDU 1 outlets" }));
    expect(screen.getByRole("checkbox", { name: "PDU 1-outlet-01 power" })).toBeDisabled();
  });

  test("locks an open outlet confirmation when a mapping run starts", () => {
    const setPowerFeedState = vi.fn();
    hosting.adapter = { setPowerFeedState } as unknown as MinerAdapter;
    addFeeds(["ENABLED", "ENABLED"]);
    const view = (mapping: FeedMappingState) => (
      <FeedMappingContext.Provider value={mapping}>
        <ContainerDiagnosticView />
      </FeedMappingContext.Provider>
    );
    const { rerender } = render(view({} as FeedMappingState));
    fireEvent.click(screen.getByRole("button", { name: "Power" }));
    fireEvent.click(screen.getByRole("checkbox", { name: "PDU 1 power" }));
    const dialog = screen.getByRole("dialog", { name: "Power off PDU 1?" });
    const powerOff = within(dialog).getByRole("button", { name: "Power off" });
    expect(powerOff).toBeEnabled();

    rerender(view({ run: { status: "running" } } as FeedMappingState));
    expect(powerOff).toBeDisabled();
    fireEvent.click(powerOff);
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(dialog).not.toBeInTheDocument();
    expect(setPowerFeedState).not.toHaveBeenCalled();
  });

  test("sends nothing while the controller is power-cycling outlets", async () => {
    const setPowerFeedState = vi.fn();
    hosting.adapter = {
      setPowerFeedState,
      getActivePowerRecoveryCycle: vi.fn().mockResolvedValue({ phase: "off", outletIds: [], lastError: "" }),
    } as unknown as MinerAdapter;
    addFeeds(["ENABLED", "ENABLED"]);
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Power" }));
    fireEvent.click(screen.getByRole("checkbox", { name: "PDU 1 power" }));
    fireEvent.click(screen.getByRole("button", { name: "Power off" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("power-cycling outlets");
    expect(setPowerFeedState).not.toHaveBeenCalled();
  });

  test("sends nothing when the recovery state cannot be read", async () => {
    const setPowerFeedState = vi.fn();
    hosting.adapter = {
      setPowerFeedState,
      getActivePowerRecoveryCycle: vi.fn().mockRejectedValue(new Error("timeout")),
    } as unknown as MinerAdapter;
    addFeeds(["ENABLED", "ENABLED"]);
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Power" }));
    fireEvent.click(screen.getByRole("checkbox", { name: "PDU 1 power" }));
    fireEvent.click(screen.getByRole("button", { name: "Power off" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("No outlets were switched");
    expect(setPowerFeedState).not.toHaveBeenCalled();
  });

  test("keeps the switches locked when the panel is left and opened again during a batch", async () => {
    let finish: () => void = () => {};
    const setPowerFeedState = vi.fn(() => new Promise<void>((resolve) => (finish = resolve)));
    hosting.adapter = {
      setPowerFeedState,
      getCurrentTelemetry: vi.fn().mockResolvedValue(createEmptyTelemetryState()),
    } as unknown as MinerAdapter;
    addFeeds(["ENABLED"]);
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Power" }));
    fireEvent.click(screen.getByRole("checkbox", { name: "PDU 1 power" }));
    fireEvent.click(screen.getByRole("button", { name: "Power off" }));
    await waitFor(() => expect(setPowerFeedState).toHaveBeenCalledOnce());

    fireEvent.click(screen.getByRole("button", { name: "Cooling" }));
    expect(screen.queryByRole("checkbox", { name: "PDU 1 power" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Power" }));
    expect(screen.getByRole("checkbox", { name: "PDU 1 power" })).toBeDisabled();

    await act(async () => finish());
    await waitFor(() => expect(screen.getByRole("checkbox", { name: "PDU 1 power" })).toBeEnabled());
  });

  test("reports rejected outlets and still switches the rest", async () => {
    const setPowerFeedState = vi.fn().mockRejectedValueOnce(new Error("rejected")).mockResolvedValue(undefined);
    hosting.adapter = {
      setPowerFeedState,
      getCurrentTelemetry: vi.fn().mockResolvedValue(createEmptyTelemetryState()),
    } as unknown as MinerAdapter;
    addFeeds(["ENABLED", "ENABLED"]);
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Power" }));
    fireEvent.click(screen.getByRole("checkbox", { name: "PDU 1 power" }));
    fireEvent.click(screen.getByRole("button", { name: "Power off" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not switch 1 of 2 outlets.");
    expect(setPowerFeedState).toHaveBeenCalledTimes(2);
  });

  test.each([
    ["no outlets are reported", [], true],
    ["an outlet state is unknown", ["ENABLED", "UNSPECIFIED"], true],
    ["the adapter cannot switch outlets", ["ENABLED"], false],
  ] as const)("disables PDU switches when %s", (_, states, supported) => {
    hosting.adapter = (supported ? { setPowerFeedState: vi.fn() } : {}) as unknown as MinerAdapter;
    addFeeds([...states]);
    render(<ContainerDiagnosticView />);
    fireEvent.click(screen.getByRole("button", { name: "Power" }));
    expect(screen.getByRole("checkbox", { name: "PDU 1 power" })).toBeDisabled();
    expect(screen.getByRole("checkbox", { name: "All PDUs power" })).toBeDisabled();
  });
});
