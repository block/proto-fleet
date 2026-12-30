import { expect, test } from "vitest";
import { toFleetHashboardStatus } from "./asicReadings";

test("maps Fleet ASIC readings to the existing board identity and layout in canonical units", () => {
  const result = toFleetHashboardStatus("aa:bb:cc:dd:ee:ff", {
    observedAt: "2026-12-15T12:00:00Z",
    asicsPerStack: 52,
    asics: [
      {
        index: 27,
        temperatureC: 62.5,
        hashrateGhs: 123.4,
        voltageV: 0.3,
        frequencyMhz: 500,
        passRatePercent: 99.5,
        position: { stackId: 1, stackIndex: 27, x: 27, y: 1 },
      },
    ],
  });
  const id = "mac:aa:bb:cc:dd:ee:ff:asic:27";
  expect(result.asicIds).toEqual([id]);
  expect(result.asics).toEqual([{ id, hashboardSerial: "aa:bb:cc:dd:ee:ff", index: 27, row: 3, column: 1 }]);
  expect(result.asicTelemetry[0]).toEqual({
    asicId: id,
    temperature: { value: 62.5, units: "°C" },
    hashrate: { value: 123.4, units: "GH/s" },
    voltage: { value: 0.3, units: "V" },
    frequency: { value: 500, units: "MHz" },
    passRate: { value: 99.5, units: "%" },
  });
  expect(result.observedAt).toBe("2026-12-15T12:00:00Z");
});
