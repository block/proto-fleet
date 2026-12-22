// @vitest-environment node
import { describe, expect, it } from "vitest";
import initSqlJs from "sql.js";
import { gzipSync } from "node:zlib";
import { readPerformanceSummary } from "./performanceSummary";

async function readSummary(summary: Record<string, string | number>) {
  const SQL = await initSqlJs();
  const db = new SQL.Database();
  try {
    db.run("CREATE TABLE summary (key TEXT PRIMARY KEY, value NOT NULL)");
    for (const field of Object.entries(summary)) {
      db.run("INSERT INTO summary VALUES (?, ?)", field);
    }
    const raw = db.export();
    return readPerformanceSummary(new Uint8Array(gzipSync(raw)), raw.length);
  } finally {
    db.close();
  }
}

describe("retained controller measurements", () => {
  it("requires a stored measurement table", async () => {
    const SQL = await initSqlJs();
    const db = new SQL.Database();
    try {
      db.run("CREATE VIEW summary AS SELECT 'system_samples' AS key, 1 AS value");
      const bytes = db.export();
      await expect(readPerformanceSummary(new Uint8Array(gzipSync(bytes)), bytes.length)).rejects.toThrow(
        "no measurement table",
      );
    } finally {
      db.close();
    }
  });

  it("reports hash rate in TH/s, power in watts, and efficiency in J/TH", async () => {
    const result = await readSummary({ system_samples: "5", hashrate_avg: "40.000000", power_avg: "900.000000" });
    expect(result).toEqual({ hashrate: 40, power: 900, efficiency: 22.5 });
  });

  it("shows recorded zero power without computing efficiency", async () => {
    const result = await readSummary({ system_samples: "5", hashrate_avg: "40.000000", power_avg: "0.000000" });
    expect(result).toEqual({ hashrate: 40, power: 0 });
  });

  it("reads SQLite integer and real values", async () => {
    const result = await readSummary({ system_samples: 5, hashrate_avg: 40.5, power_avg: 810 });
    expect(result).toEqual({ hashrate: 40.5, power: 810, efficiency: 20 });
  });

  it("leaves missing and invalid measurements unavailable", async () => {
    const result = await readSummary({ system_samples: "5", power_avg: "NaN" });
    expect(result).toEqual({ note: "The result file has no valid measurements." });
  });

  it("ignores averages when the recorder did not see any system samples", async () => {
    const result = await readSummary({ system_samples: "0", hashrate_avg: "0.000000", power_avg: "0.000000" });
    expect(result).toEqual({ note: "The controller recorded no samples." });
  });
});
