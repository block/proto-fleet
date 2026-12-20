import type { PerformanceReading } from "../performanceTests";
import type { SummaryRequest, SummaryResponse } from "./performanceSummary.worker";

const READ_TIMEOUT_MS = 15000;

export async function readSummaryInWorker(bytes: Uint8Array<ArrayBuffer>, size: number, signal: AbortSignal) {
  signal.throwIfAborted();
  const worker = new Worker(new URL("./performanceSummary.worker.ts", import.meta.url), { type: "module" });
  const deadline = AbortSignal.timeout(READ_TIMEOUT_MS);
  const stop = AbortSignal.any([signal, deadline]);
  let onAbort: (() => void) | undefined;
  try {
    return await new Promise<PerformanceReading>((resolve, reject) => {
      onAbort = () => reject(signal.aborted ? signal.reason : new Error("The result file took too long to read."));
      stop.addEventListener("abort", onAbort, { once: true });
      worker.onerror = () => reject(new Error("Could not read the measurements."));
      worker.onmessage = ({ data }: MessageEvent<SummaryResponse>) => {
        if ("error" in data) reject(new Error(data.error));
        else resolve(data.reading);
      };
      worker.postMessage({ bytes, size } satisfies SummaryRequest, [bytes.buffer]);
    });
  } finally {
    worker.terminate();
    if (onAbort) stop.removeEventListener("abort", onAbort);
  }
}
