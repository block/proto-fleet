import type { MetricTimeSeries } from "@/protoOS/store/contract";

export type BoardHistoryMetric = "hashrate" | "power" | "temperature";

type ContainerWideMetric =
  | "plantPower"
  | "facilityPower"
  | "heatRejectionPower"
  | "insideTemperature"
  | "outsideTemperature"
  | "inletTemperature"
  | "outletTemperature"
  | "outletATemperature"
  | "outletBTemperature";

export type ContainerHistorySelection =
  | { metric: BoardHistoryMetric; identifier?: string }
  | { metric: "distributionPower" | "fanPower"; identifier: string }
  | { metric: ContainerWideMetric; identifier?: never };

export type ContainerHistoryMetric = ContainerHistorySelection["metric"];

export interface ContainerHistoryRequest {
  startTime: string;
  endTime: string;
  intervalMs: number;
  selections: ContainerHistorySelection[];
}

export interface ContainerHistoryResult {
  series: Partial<Record<string, MetricTimeSeries>>;
  /** A failed metric must not hide successful siblings or become a zero series. */
  unavailable: string[];
  /** Board metrics whose whole window predates retained history. */
  outOfRetention?: string[];
}

export const containerHistoryKey = (selection: ContainerHistorySelection) =>
  `${selection.metric}:${selection.identifier ?? ""}`;
