import { type Metric } from "@/protoFleet/api/generated/telemetry/v1/telemetry_pb";

// The server sets `derived` on an efficiency average that it calculated from
// the total power and total hashrate of a bucket, because none was stored.
// A stored value with incomplete coverage is not derived.
export const hasDerivedEfficiency = (metrics: Metric[] | undefined): boolean =>
  metrics?.some((metric) => metric.derived && metric.aggregatedValues.length > 0) ?? false;
