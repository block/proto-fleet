export type TemperatureSensorKind = "ambient" | "coolant" | "component";

// Nothing in a container can be colder than the outdoor air around it, and the
// lowest air temperature recorded in any city is about -64 °C.
const MIN_PLAUSIBLE_TEMPERATURE_C = -65;

/**
 * Inclusive bounds in °C. A reading outside them cannot be a measurement, so it
 * is treated as absent. The bounds are deliberately wide: they reject decode
 * errors and disconnected-sensor values, and never a reading the hardware can produce.
 */
export const PLAUSIBLE_TEMPERATURE_C: Record<TemperatureSensorKind, { min: number; max: number }> = {
  // Air inside or outside the container. 85 °C is the top of the usual air-sensor range.
  ambient: { min: MIN_PLAUSIBLE_TEMPERATURE_C, max: 85 },
  // Dielectric coolant in tanks and plant piping, which runs far below its boiling point.
  coolant: { min: MIN_PLAUSIBLE_TEMPERATURE_C, max: 120 },
  // Hashboard sensors, ASIC junctions and PSU heatsinks. Silicon sensors read up to 150 °C.
  component: { min: MIN_PLAUSIBLE_TEMPERATURE_C, max: 150 },
};

export const isPlausibleTemperature = (value: unknown, kind: TemperatureSensorKind): value is number => {
  const { min, max } = PLAUSIBLE_TEMPERATURE_C[kind];
  return typeof value === "number" && value >= min && value <= max;
};
