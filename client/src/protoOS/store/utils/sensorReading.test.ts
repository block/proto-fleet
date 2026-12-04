import { describe, expect, test } from "vitest";
import { temperatureReading } from "./sensorReading";
import { isPlausibleTemperature, PLAUSIBLE_TEMPERATURE_C } from "@/shared/utils/temperaturePlausibility";

describe("temperature plausibility", () => {
  test.each(["ambient", "coolant", "component"] as const)("keeps %s readings on the bounds and inside them", (kind) => {
    const { min, max } = PLAUSIBLE_TEMPERATURE_C[kind];
    for (const value of [min, -40, -0.5, 0, 25, max]) {
      expect(temperatureReading(value, kind)).toEqual({ latest: { value, units: "°C" } });
    }
  });

  test.each(["ambient", "coolant", "component"] as const)("reads an out-of-range %s value as absent", (kind) => {
    const { min, max } = PLAUSIBLE_TEMPERATURE_C[kind];
    for (const value of [-69, min - 0.1, max + 0.1, NaN, Infinity, -Infinity, undefined, null, "55"]) {
      expect(isPlausibleTemperature(value, kind)).toBe(false);
      expect(temperatureReading(value, kind)).toEqual({ latest: { value: null, units: "°C" } });
    }
  });

  test("allows hotter readings on components than in coolant, and in coolant than in air", () => {
    expect(isPlausibleTemperature(100, "ambient")).toBe(false);
    expect(isPlausibleTemperature(100, "coolant")).toBe(true);
    expect(isPlausibleTemperature(140, "coolant")).toBe(false);
    expect(isPlausibleTemperature(140, "component")).toBe(true);
  });
});
