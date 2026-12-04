import type { MetricUnit } from "../contract";
import { isPlausibleTemperature, type TemperatureSensorKind } from "@/shared/utils/temperaturePlausibility";

/** An absent or invalid reading clears the previous value. Zero is a valid reading. */
export const sensorReading = (value: unknown, units: MetricUnit) => ({
  latest: { value: typeof value === "number" && Number.isFinite(value) ? value : null, units },
});

/** A temperature outside the plausible range for its sensor kind reads as absent. */
export const temperatureReading = (value: unknown, kind: TemperatureSensorKind) =>
  sensorReading(isPlausibleTemperature(value, kind) ? value : null, "°C");
