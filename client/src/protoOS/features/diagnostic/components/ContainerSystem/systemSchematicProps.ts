import type { ContainerSystemSchematicProps, SystemFanReading } from "./ContainerSystemSchematic";
import { formatReading, latest, temperatureValue } from "@/protoOS/features/containerHome/utils/buildContainerHome";
import { PLANT_OBSERVATION_STALE_MS } from "@/protoOS/features/containerHome/utils/plantAlarms";
import { tankSide } from "@/protoOS/features/tanks/tankSide";
import type {
  ComponentId,
  FanHardware,
  FanTelemetry,
  HealthState,
  PlantTelemetry,
  TankNode,
} from "@/protoOS/store/contract";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";
import type { FlowUnit } from "@/shared/features/preferences/types";
import { formatFlowRate } from "@/shared/utils/flowRate";

const PASCALS_PER_PSI = 6_894.757;
const pressure = (value: number | null) => formatReading(value === null ? null : value / PASCALS_PER_PSI, "psi");

const healthLabels: Record<HealthState, string> = {
  ok: "Healthy",
  degraded: "Needs attention",
  fault: "Fault",
  offline: "Offline",
  unknown: "Unknown",
};

/** Fan PWM and power share the plant snapshot, so they go stale together on its window. */
export const isFanStale = (telemetry: FanTelemetry | undefined, nowMs: number) =>
  telemetry?.observedAtMs !== undefined && nowMs - telemetry.observedAtMs > PLANT_OBSERVATION_STALE_MS;

/** Measured fan draw only; PWM is never converted into an estimate. */
export const formatFanPower = (watts: number | null | undefined) => {
  if (watts === null || watts === undefined || !Number.isFinite(watts)) return undefined;
  // Below 1 kW the kW scale would round a slow fan's draw to a misleading "0.0 kW". Compare the
  // rounded value so 999.5 W reads "1.0 kW" rather than "1,000 W".
  return Math.round(Math.abs(watts)) < 1_000
    ? `${watts.toLocaleString(undefined, { maximumFractionDigits: 0 })} W`
    : `${(watts / 1_000).toLocaleString(undefined, { maximumFractionDigits: 1, minimumFractionDigits: 1 })} kW`;
};

export const fanReading = (fan: FanHardware, reading: FanTelemetry | undefined, nowMs: number): SystemFanReading => {
  const stale = isFanStale(reading, nowMs);
  const health = reading?.health;
  return {
    id: fan.ref.id,
    label: fan.name?.match(/\d+$/)?.[0] ?? fan.name ?? "Fan",
    speedPercent: stale ? null : latest(reading?.speedPercent),
    status: health === "fault" ? "critical" : health === "degraded" ? "warning" : "normal",
    power: stale ? "Stale" : formatFanPower(latest(reading?.power)),
    health: health ? healthLabels[health] : undefined,
  };
};

export interface SystemSchematicSource {
  plant?: PlantTelemetry;
  fans: FanHardware[];
  fanTelemetry: Map<ComponentId, FanTelemetry>;
  tanks: TankNode[];
  temperatureUnit: "C" | "F";
  flowUnit: FlowUnit;
  /** Clock used to age fan readings; defaults to now. */
  nowMs?: number;
}

/** Maps live plant and fan readings onto the cooling schematic. */
export function buildSystemSchematicProps({
  plant,
  fans,
  fanTelemetry,
  tanks,
  temperatureUnit,
  flowUnit,
  nowMs = Date.now(),
}: SystemSchematicSource): Omit<ContainerSystemSchematicProps, "className" | "actions"> {
  const temperature = (value: number | null) =>
    formatReading(temperatureValue(value, temperatureUnit), `°${temperatureUnit}`);
  const bank = (side: "Left" | "Right") => ({
    id: `${side} tanks`,
    tanks: tanks
      .filter((tank) => tankSide(tank.slot) === side)
      .sort((a, b) => b.slot! - a.slot!)
      .map((tank) => ({
        id: tank.id,
        label: String(tank.slot),
        // MDKv2 reports two fluid-volume levels in mm, not six calibrated fill percentages.
        levelPercent: null,
      })),
    temperature: temperature(latest(side === "Left" ? plant?.outletATemperature : plant?.outletBTemperature)),
    fluidLevel: formatReading(latest(side === "Left" ? plant?.tankALiquidLevel : plant?.tankBLiquidLevel), "mm"),
  });
  return {
    tankBanks: [bank("Left"), bank("Right")],
    fans: fans.map((fan) => fanReading(fan, fanTelemetry.get(fan.ref.id), nowMs)),
    flowRate: formatFlowRate(latest(plant?.flowRate), flowUnit),
    pumpSpeed: formatReading(latest(plant?.coolantPumpSpeed), "Hz"),
    dryCoolerInletTemperature: temperature(latest(plant?.dryCoolerInletTemperature)),
    dryCoolerOutletPressure: pressure(latest(plant?.heatRejectionOutletPressure)),
    pumpOutletPressure: pressure(latest(plant?.pumpOutletPressure)),
  };
}

export interface CoolingFlowReading {
  label: string;
  value: string;
}

/** The loop's readings in the order the coolant meets them: tanks → pump → dry cooler → tanks. */
export function buildCoolingFlowReadings(source: SystemSchematicSource): CoolingFlowReading[] {
  const props = buildSystemSchematicProps(source);
  const [left, right] = props.tankBanks;
  const plant = source.plant;
  return [
    { label: "Left tank outlet temperature", value: left.temperature },
    { label: "Right tank outlet temperature", value: right.temperature },
    { label: "Left tank fluid level", value: left.fluidLevel ?? INACTIVE_PLACEHOLDER },
    { label: "Right tank fluid level", value: right.fluidLevel ?? INACTIVE_PLACEHOLDER },
    { label: "Pump inlet pressure", value: pressure(latest(plant?.pumpInletPressure)) },
    { label: "Pump speed", value: props.pumpSpeed },
    { label: "Pump outlet pressure", value: props.pumpOutletPressure },
    { label: "Flow rate", value: props.flowRate },
    { label: "Dry cooler inlet pressure", value: pressure(latest(plant?.heatRejectionInletPressure)) },
    { label: "Dry cooler inlet temperature", value: props.dryCoolerInletTemperature },
    { label: "Dry cooler outlet pressure", value: props.dryCoolerOutletPressure },
  ];
}
