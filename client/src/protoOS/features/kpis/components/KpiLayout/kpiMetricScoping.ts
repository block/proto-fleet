import type { TimeSeriesLevel } from "@/protoOS/api/adapters/types";
import type { KpiMetricName } from "@/protoOS/store";

export type KpiTimeSeriesField = Extract<TimeSeriesLevel, { type: "miner" }>["fields"][number];

// Rigs can batch all KPI histories in a single request.
export const kpiFields = (): KpiTimeSeriesField[] => ["hashrate", "power", "efficiency", "temperature"];

// Containers without getContainerHistory use the active tab's metric for each board.
// Request efficiency directly. The chart reads telemetry.efficiency, even if the
// adapter calculates it from hashrate and power.
export const perBoardFieldsForMetric = (metric: KpiMetricName): KpiTimeSeriesField[] => {
  switch (metric) {
    case "power":
      return ["power"];
    case "temperature":
      return ["temperature"];
    case "efficiency":
      return ["efficiency"];
    case "hashrate":
      return ["hashrate"];
    default:
      // Exhaustiveness guard: a new KpiMetricName must add a case above.
      metric satisfies never;
      return ["hashrate"];
  }
};

// Maps a KPI tab's route segment (the `:metric` param) to its metric name.
// Home's index route carries no segment, so `undefined` (and any unknown value)
// falls back to hashrate. Deriving from the matched route param instead of
// scanning the full pathname avoids matching a metric word that appears earlier
// in the path (e.g. a miner whose id is "temperature" sitting at Home root).
export const metricFromRouteParam = (param: string | undefined): KpiMetricName => {
  switch (param) {
    case "power-usage":
      return "power";
    case "efficiency":
      return "efficiency";
    case "temperature":
      return "temperature";
    case "hashrate":
      return "hashrate";
    default:
      return "hashrate";
  }
};
