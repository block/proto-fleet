import { useEffect, useMemo } from "react";

import ContainerDiagnosticView from "./ContainerDiagnosticView";
import { toCanonicalSystemInfo } from "@/protoOS/api/adapters/mdkV2/normalize";
import type { ContainerSettings, MinerAdapter } from "@/protoOS/api/adapters/types";
import MinerHostingContext from "@/protoOS/contexts/MinerHostingContext/MinerHostingContext";
import { tanksFixture } from "@/protoOS/features/tanks/Tanks.fixtures";
import {
  asComponentId,
  asEntityKey,
  type MetricTelemetry,
  type MetricUnit,
  type PlantTelemetry,
} from "@/protoOS/store/contract";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { createEmptyTelemetryState } from "@/protoOS/store/utils/createEmptyTelemetryState";

const reading = (value: number, units: MetricUnit): MetricTelemetry => ({ latest: { value, units } });

/** In-memory controller: settings writes land immediately and re-read back. */
const storyAdapter = (): MinerAdapter => {
  const settings: ContainerSettings = {
    supported: true,
    controls: [
      { name: "coolant_pump", enabled: true },
      { name: "dry_cooler", enabled: true },
      { name: "dry_cooler_auto", enabled: true },
      { name: "air_conditioner_1", enabled: true },
      { name: "air_conditioner_2", enabled: false },
      { name: "tank_led_light", enabled: false },
    ],
    setpoints: [
      { name: "coolant_pump_speed_hz", value: 50, unit: "Hz", min: 20, max: 60 },
      { name: "dry_cooler_auto_temp_c", value: 18, unit: "°C" },
      { name: "air_conditioner_1_temp_c", value: 24, unit: "°C" },
      { name: "air_conditioner_2_temp_c", value: 24, unit: "°C" },
    ],
    mainCircuitBreaker: { closed: true },
    alarmMute: true,
    alarmReset: true,
    dryCoolerFanReversal: { status: { state: "stopped", durationMinutes: 5 } },
  };
  const delay = () => new Promise((resolve) => setTimeout(resolve, 300));
  return {
    getContainerSettings: async () => ({
      ...settings,
      controls: settings.controls.map((item) => ({ ...item })),
      setpoints: settings.setpoints.map((item) => ({ ...item })),
    }),
    setContainerControl: async (name: string, enabled: boolean) => {
      await delay();
      const control = settings.controls.find((item) => item.name === name);
      if (control) control.enabled = enabled;
    },
    setContainerSetpoint: async (name: string, value: number) => {
      await delay();
      const setpoint = settings.setpoints.find((item) => item.name === name);
      if (setpoint) setpoint.value = value;
    },
    setPowerFeedState: delay,
    runDryCoolerFanReversal: delay,
    getCurrentTelemetry: async () => createEmptyTelemetryState(),
  } as unknown as MinerAdapter;
};

const DiagnosticsStory = ({ missingReadings = false }) => {
  const adapter = useMemo(() => storyAdapter(), []);
  useEffect(() => {
    const fixture = tanksFixture(6);
    const { hardware, telemetry, topology } = fixture;
    const containerId = topology.containerId;
    const owner = { kind: "container" as const, id: containerId };
    const plantId = asComponentId(`${containerId}:plant`);
    telemetry.rollupsByEntity.set(asEntityKey(containerId), { miningStatus: "mining" });
    telemetry.plant.set(plantId, {
      componentId: plantId,
      controls: [
        { name: "dry_cooler_auto", enabled: true, stateKnown: true },
        { name: "coolant_pump", enabled: true, stateKnown: true },
        { name: "tank_led_light", enabled: false, stateKnown: true },
      ],
      ...(missingReadings
        ? {}
        : {
            powered: true,
            heatRejectionActive: true,
            alarmActive: false,
            totalPower: reading(124_800, "W"),
            outsideAmbientTemperature: reading(25.5, "°C"),
            inletTemperature: reading(33.3, "°C"),
            outletTemperature: reading(43.3, "°C"),
            outletATemperature: reading(43.3, "°C"),
            outletBTemperature: reading(43.8, "°C"),
            dryCoolerInletTemperature: reading(44.1, "°C"),
            pumpInletPressure: reading(194_430, "Pa"),
            pumpOutletPressure: reading(293_710, "Pa"),
            heatRejectionInletPressure: reading(290_000, "Pa"),
            heatRejectionOutletPressure: reading(201_000, "Pa"),
            coolantPumpSpeed: reading(50, "Hz"),
            flowRate: reading(161.3, "L/min"),
            tankALiquidLevel: reading(860, "mm"),
            tankBLiquidLevel: reading(870, "mm"),
          }),
    });

    for (let index = 1; index <= 10; index += 1) {
      const fanId = asComponentId(`${containerId}:fan:dry-cooler-fan-${index}`);
      hardware.fans.set(fanId, { ref: { id: fanId, kind: "fan", owner }, name: `Fan ${index}` });
      telemetry.fans.set(fanId, {
        componentId: fanId,
        health: missingReadings ? undefined : index === 7 ? "fault" : "ok",
        speedPercent: missingReadings ? undefined : reading(index === 7 ? 0 : 85 - index, "%"),
        power: missingReadings ? undefined : reading(index === 7 ? 0 : 3_480 - index * 40, "W"),
      });
    }

    // Two PDUs feeding alternating modules, with one outlet left off.
    const modules = [...topology.modules.values()].sort(
      (a, b) => (a.location?.moduleSlot ?? 0) - (b.location?.moduleSlot ?? 0),
    );
    const plant = new Map(hardware.plant);
    const pdus = ["PDU 1", "PDU 2"];
    pdus.forEach((name, pduIndex) => {
      const pduId = asComponentId(`${containerId}:distribution:${name}`);
      plant.set(pduId, { ref: { id: pduId, kind: "plant", owner }, kind: "distribution", name });
      const pduReadings: Partial<PlantTelemetry> = missingReadings
        ? {}
        : {
            powered: true,
            health: pduIndex === 1 ? "degraded" : "ok",
            totalPower: reading(61_250 + pduIndex * 1_900, "W"),
            activeEnergy: reading(12_345.6 + pduIndex * 1_000, "kWh"),
            voltageAb: reading(480.1, "V"),
            voltageBc: reading(479.6, "V"),
            voltageCa: reading(481.2, "V"),
            currentA: reading(72.4, "A"),
            currentB: reading(71.9, "A"),
            currentC: reading(73.1, "A"),
          };
      telemetry.plant.set(pduId, { componentId: pduId, activeFeedCount: 6, ...pduReadings });
      modules
        .filter((_, index) => index % 2 === pduIndex)
        .forEach((module, outletIndex) => {
          const outletName = `${name}-outlet-${String(outletIndex + 1).padStart(2, "0")}`;
          const feedId = asComponentId(`${containerId}:power-feed:${outletName}`);
          const off = pduIndex === 1 && outletIndex === 2;
          plant.set(feedId, { ref: { id: feedId, kind: "plant", owner }, kind: "powerFeed", name: outletName });
          telemetry.plant.set(feedId, {
            componentId: feedId,
            operatingState: `POWER_FEED_STATE_${off ? "DISABLED" : "ENABLED"}`,
            phase: (["PHASE_A", "PHASE_B", "PHASE_C"] as const)[outletIndex % 3],
            ...(missingReadings || off
              ? {}
              : {
                  totalPower: reading(10_200 + outletIndex * 35, "W"),
                  current: reading(21.3, "A"),
                  voltage: reading(479.8, "V"),
                }),
          });
          for (const boardId of module.hashboardIds) {
            const board = topology.hashboards.get(boardId);
            if (board) board.powerFeedId = outletName;
          }
        });
    });
    if (!missingReadings) {
      for (const [phase, watts] of [
        ["PHASE_A", 41_200],
        ["PHASE_B", 41_500],
        ["PHASE_C", 42_100],
      ] as const) {
        const id = asComponentId(`${containerId}:phase:${phase}`);
        plant.set(id, { ref: { id, kind: "plant", owner }, kind: "phase", name: phase });
        telemetry.plant.set(id, {
          componentId: id,
          phase,
          totalPower: reading(watts, "W"),
          current: reading(86.2, "A"),
          voltage: reading(277.4, "V"),
        });
      }
    }

    const store = useMinerStore.getState();
    store.resetDeviceData();
    store.systemInfo.setSystemInfo(toCanonicalSystemInfo({ info: { id: "ct1-story", product: "CT1" } }));
    store.hardware.replaceHardware({ ...hardware, plant });
    store.telemetry.mergeTelemetry(telemetry);
    return () => useMinerStore.getState().resetDeviceData();
  }, [missingReadings]);

  return (
    <MinerHostingContext.Provider
      value={{
        adapter,
        resolution: { status: "ready", adapterId: "mdk-v2", adapter },
        minerRoot: "",
        closeButton: null,
        mode: "direct",
        metadata: {},
      }}
    >
      <div className="min-h-screen bg-surface-base p-6 text-text-primary laptop:p-10">
        <div className="mx-auto max-w-[1100px]">
          <ContainerDiagnosticView />
        </div>
      </div>
    </MinerHostingContext.Provider>
  );
};

export const Default = () => <DiagnosticsStory />;
export const MissingReadings = () => <DiagnosticsStory missingReadings />;

export default { title: "Proto OS/Containers/Systems", component: ContainerDiagnosticView };
