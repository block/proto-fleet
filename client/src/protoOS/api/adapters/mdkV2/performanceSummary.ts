import initSqlJs from "sql.js";
import wasmUrl from "sql.js/dist/sql-wasm-browser.wasm?url";
import type { PerformanceReading } from "../performanceTests";

async function decompressDatabase(bytes: Uint8Array<ArrayBuffer>, size: number, signal: AbortSignal) {
  signal.throwIfAborted();
  const reader = new Blob([bytes]).stream().pipeThrough(new DecompressionStream("gzip"), { signal }).getReader();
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
  signal: AbortSignal,
): Promise<PerformanceReading> {
  const buffer = await decompressDatabase(bytes, size, signal);
  const SQL = await initSqlJs({ locateFile: () => wasmUrl });
  signal.throwIfAborted();
  const db = new SQL.Database(buffer);
  try {
    db.run("PRAGMA trusted_schema=OFF; PRAGMA query_only=ON");
    const [result] = db.exec(
      "SELECT key, value FROM summary WHERE key IN ('system_samples', 'hashrate_avg', 'power_avg') LIMIT 3",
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
