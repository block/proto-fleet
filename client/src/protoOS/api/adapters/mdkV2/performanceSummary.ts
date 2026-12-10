import initSqlJs from "sql.js";
import wasmUrl from "sql.js/dist/sql-wasm-browser.wasm?url";
import type { PerformanceReading } from "../performanceTests";

async function decompressDatabase(bytes: Uint8Array<ArrayBuffer>, size: number) {
  const reader = new Blob([bytes]).stream().pipeThrough(new DecompressionStream("gzip")).getReader();
  const buffer = new Uint8Array(size);
  let offset = 0;
  try {
    for (;;) {
      const { value, done } = await reader.read();
      if (done) break;
      if (offset + value.length > size) throw new Error("The result file exceeds its reported size.");
      buffer.set(value, offset);
      offset += value.length;
    }
  } finally {
    await reader.cancel();
  }
  if (offset !== size) throw new Error("The result file is incomplete.");
  return buffer;
}

export async function readPerformanceSummary(
  bytes: Uint8Array<ArrayBuffer>,
  size: number,
): Promise<PerformanceReading> {
  const buffer = await decompressDatabase(bytes, size);
  const SQL = await initSqlJs({ locateFile: () => wasmUrl });
  const db = new SQL.Database(buffer);
  try {
    db.run("PRAGMA trusted_schema=OFF; PRAGMA query_only=ON");
    const [tables] = db.exec("PRAGMA main.table_list('summary')");
    if (tables?.values[0]?.[2] !== "table") throw new Error("The result file has no measurement table.");
    const [columns] = db.exec("PRAGMA main.table_xinfo('summary')");
    if (!["key", "value"].every((name) => columns?.values.some((row) => row[1] === name && row[6] === 0)))
      throw new Error("The measurement table has an unsupported format.");
    const [result] = db.exec(
      "SELECT key, CASE WHEN length(value) <= 64 THEN value END FROM main.summary WHERE key IN ('system_samples', 'hashrate_avg', 'power_avg') LIMIT 3",
    );
    const fields = new Map(result?.values.map(([key, value]) => [key, value]));
    const measurement = (key: string) => {
      const raw = fields.get(key);
      if (typeof raw !== "number" && (typeof raw !== "string" || !raw.trim())) return undefined;
      const n = Number(raw);
      return Number.isFinite(n) && n >= 0 ? n : undefined;
    };
    const sampleCount = measurement("system_samples");
    if (sampleCount === 0) return { note: "The controller recorded no samples." };
    if (sampleCount === undefined) return { note: "The result file does not report the sample count." };
    const hashrate = measurement("hashrate_avg");
    const power = measurement("power_avg");
    if (hashrate === undefined && power === undefined) return { note: "The result file has no valid measurements." };
    const efficiency = hashrate && power ? power / hashrate : undefined;
    return {
      hashrate,
      power,
      efficiency: Number.isFinite(efficiency) ? efficiency : undefined,
    };
  } finally {
    db.close();
  }
}
