import type { PerformanceReading } from "../performanceTests";
import { readPerformanceSummary } from "./performanceSummary";

export type SummaryResponse = { reading: PerformanceReading } | { error: string };
export interface SummaryRequest {
  bytes: Uint8Array<ArrayBuffer>;
  size: number;
}

self.onmessage = async ({ data }: MessageEvent<SummaryRequest>) => {
  let response: SummaryResponse;
  try {
    response = { reading: await readPerformanceSummary(data.bytes, data.size) };
  } catch (error) {
    response = { error: error instanceof Error ? error.message : "Could not read the measurements." };
  }
  self.postMessage(response);
};
