// @vitest-environment node
import { describe, expect, it } from "vitest";

import {
  formatEfficiency,
  formatEfficiencyOrDash,
  formatHashrate,
  formatHashrateOrDash,
  formatHashrateWithUnit,
  formatPower,
  formatPowerMwOrDash,
  formatPowerUsedCapacity,
  formatTempRange,
} from "./telemetryFormat";

describe("formatHashrate", () => {
  it("returns null for missing measurements", () => {
    expect(formatHashrate(null)).toBeNull();
  });

  it("renders 0 in TH/s rather than scaling into smaller units", () => {
    expect(formatHashrate(0)).toBe("0 TH/s");
  });

  it("scales sub-TH/s values into GH/s", () => {
    // 0.4 TH/s → 400 GH/s (single test miner case)
    expect(formatHashrate(0.4)).toBe("400.0 GH/s");
  });

  it("keeps mid-range values in TH/s", () => {
    expect(formatHashrate(400)).toBe("400.0 TH/s");
  });

  it("scales thousands of TH/s into PH/s", () => {
    // 5500 TH/s → 5.50 PH/s (two decimals below 10)
    expect(formatHashrate(5_500)).toBe("5.50 PH/s");
  });

  it("scales millions of TH/s into EH/s with two decimals under 10", () => {
    expect(formatHashrate(2_500_000)).toBe("2.50 EH/s");
  });

  it("drops to one decimal above 10 EH/s and separates thousands", () => {
    expect(formatHashrate(42_000_000)).toBe("42.0 EH/s");
    expect(formatHashrate(1_234_000_000)).toBe("1,234.0 EH/s");
  });
});

describe("formatPower", () => {
  it("returns null when power is unknown", () => {
    expect(formatPower(null)).toBeNull();
  });

  it("uses kW below 1 MW so a small site does not show 0.0 MW", () => {
    expect(formatPower(0)).toBe("0.0 kW");
    expect(formatPower(42)).toBe("42.0 kW");
    expect(formatPower(412.34)).toBe("412.3 kW");
    expect(formatPower(999.9)).toBe("999.9 kW");
  });

  it("uses MW from 1 MW and separates thousands", () => {
    expect(formatPower(1_000)).toBe("1.0 MW");
    expect(formatPower(12_345)).toBe("12.3 MW");
    expect(formatPower(1_039_100)).toBe("1,039.1 MW");
  });

  it("chooses the unit from the rounded value", () => {
    expect(formatPower(999.94)).toBe("999.9 kW");
    expect(formatPower(999.96)).toBe("1.0 MW");
  });
});

describe("formatPowerUsedCapacity", () => {
  it("shows the unit once when used and capacity have the same unit", () => {
    expect(formatPowerUsedCapacity(12_345, 20)).toBe("12.3 / 20.0 MW");
    expect(formatPowerUsedCapacity(412.3, 0.5)).toBe("412.3 / 500.0 kW");
  });

  it("keeps each unit when used is in kW and capacity is in MW", () => {
    expect(formatPowerUsedCapacity(412.3, 20)).toBe("412.3 kW / 20.0 MW");
  });

  it("shows only the used power when capacity is unset", () => {
    expect(formatPowerUsedCapacity(5_000, 0)).toBe("5.0 MW");
    expect(formatPowerUsedCapacity(412.3, 0)).toBe("412.3 kW");
  });

  it("shows an em dash for the used side when usage is unknown", () => {
    expect(formatPowerUsedCapacity(null, 20)).toBe("— / 20.0 MW");
  });

  it("returns null when both sides are missing", () => {
    expect(formatPowerUsedCapacity(null, 0)).toBeNull();
  });
});

describe("formatEfficiency", () => {
  it("returns null when efficiency is unknown", () => {
    expect(formatEfficiency(null)).toBeNull();
  });

  it("renders J/TH with one decimal", () => {
    expect(formatEfficiency(28.456)).toBe("28.5 J/TH");
  });
});

describe("OrDash variants", () => {
  it("returns em dash on null input", () => {
    expect(formatHashrateOrDash(null)).toBe("—");
    expect(formatEfficiencyOrDash(null)).toBe("—");
    expect(formatPowerMwOrDash(null)).toBe("—");
  });

  it("delegates formatting to the null-returning helpers when a value is present", () => {
    expect(formatHashrateOrDash(500)).toBe("500.0 TH/s");
    expect(formatEfficiencyOrDash(28.5)).toBe("28.5 J/TH");
    expect(formatPowerMwOrDash(12_345)).toBe("12.3 MW");
  });
});

describe("formatHashrateWithUnit", () => {
  it("returns TH/S for values <= 1000", () => {
    expect(formatHashrateWithUnit(0)).toEqual({ value: 0, unit: "TH/S" });
    expect(formatHashrateWithUnit(500)).toEqual({ value: 500, unit: "TH/S" });
    expect(formatHashrateWithUnit(1000)).toEqual({ value: 1000, unit: "TH/S" });
  });

  it("returns PH/S for values > 1000", () => {
    expect(formatHashrateWithUnit(1001)).toEqual({ value: 1.001, unit: "PH/S" });
    expect(formatHashrateWithUnit(2000)).toEqual({ value: 2, unit: "PH/S" });
    expect(formatHashrateWithUnit(5500)).toEqual({ value: 5.5, unit: "PH/S" });
  });

  it("handles undefined/null values", () => {
    expect(formatHashrateWithUnit()).toEqual({ value: 0, unit: "TH/S" });
  });

  it("scales sub-TH/s into GH/S", () => {
    expect(formatHashrateWithUnit(0.5)).toEqual({ value: 500, unit: "GH/S" });
    expect(formatHashrateWithUnit(0.001)).toEqual({ value: 1, unit: "GH/S" });
  });

  it("scales > 1,000,000 TH/s into EH/S", () => {
    expect(formatHashrateWithUnit(2_500_000)).toEqual({ value: 2.5, unit: "EH/S" });
    // Strict `>` keeps 1,000,000 TH/s in PH/s rather than tipping into EH/s.
    expect(formatHashrateWithUnit(1_000_000)).toEqual({ value: 1000, unit: "PH/S" });
  });
});

describe("formatTempRange", () => {
  it("formats Celsius range with one decimal", () => {
    expect(formatTempRange(20.1, 65.5, "C")).toBe("20.1 °C – 65.5 °C");
  });

  it("formats Fahrenheit range by converting from Celsius", () => {
    expect(formatTempRange(0, 100, "F")).toBe("32.0 °F – 212.0 °F");
  });

  it("uses correct degree sign (U+00B0) and en dash", () => {
    const result = formatTempRange(30, 40, "C");
    expect(result).toContain("°"); // U+00B0 degree sign
    expect(result).toContain("–"); // en dash
    expect(result).not.toContain("º"); // not U+00BA ordinal indicator
  });
});
