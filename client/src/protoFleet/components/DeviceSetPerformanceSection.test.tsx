import { render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { DeviceSetPerformanceSection } from "./DeviceSetPerformanceSection";
import { AggregationType, MeasurementType, MetricSchema } from "@/protoFleet/api/generated/telemetry/v1/telemetry_pb";
import type { ChartData } from "@/shared/components/LineChart/types";
vi.mock("@/protoFleet/store", () => ({ useTemperatureUnit: () => "C" }));
vi.mock("@/protoFleet/components/LineChart", () => ({
  default: ({ chartData, units }: { chartData: ChartData[]; units: string }) => (
    <pre data-testid={`chart-${units}`}>{JSON.stringify(chartData)}</pre>
  ),
}));
it("preserves explicit tank units and min/average/max ordering with mixed coverage", () => {
  const metric = create(MetricSchema, {
    measurementType: MeasurementType.POWER,
    deviceCount: 1,
    openTime: { seconds: BigInt(Math.floor(Date.now() / 90000) * 90) },
    aggregatedValues: [
      { aggregationType: AggregationType.MIN, value: 18 },
      { aggregationType: AggregationType.AVERAGE, value: 153 },
      { aggregationType: AggregationType.MAX, value: 288 },
    ],
  });
  render(<DeviceSetPerformanceSection duration="1h" metrics={[metric]} inputUnits="display" />);
  const points = JSON.parse(screen.getByTestId("chart-kW").textContent!) as ChartData[];
  const point = points.find((p) => p.avg !== null)!;
  expect(point).toMatchObject({ min: 18, avg: 153, max: 288 });
  expect(point.min).toBeLessThanOrEqual(point.avg!);
  expect(point.avg).toBeLessThanOrEqual(point.max!);
});

const efficiencyMetric = (
  flags: { derived?: boolean; coverageComplete?: boolean },
  values: { aggregationType: AggregationType; value: number }[],
) =>
  create(MetricSchema, {
    measurementType: MeasurementType.EFFICIENCY,
    deviceCount: 1,
    openTime: { seconds: BigInt(Math.floor(Date.now() / 90000) * 90) },
    ...flags,
    aggregatedValues: values,
  });

it("charts a derived efficiency that has only an average and explains it", () => {
  const metric = efficiencyMetric({ derived: true, coverageComplete: false }, [
    { aggregationType: AggregationType.AVERAGE, value: 24.5 },
  ]);
  render(<DeviceSetPerformanceSection duration="1h" metrics={[metric]} inputUnits="display" />);

  const points = JSON.parse(screen.getByTestId("chart-J/TH").textContent!) as ChartData[];
  expect(points.find((p) => p.avg !== null)).toMatchObject({ avg: 24.5, min: null, max: null });
  expect(screen.getByTestId("efficiency-estimate-note")).toHaveTextContent("Their values are estimates");
});

it("shows no estimate note for a stored efficiency with incomplete coverage", () => {
  const stored = efficiencyMetric({ coverageComplete: false }, [
    { aggregationType: AggregationType.AVERAGE, value: 24.5 },
  ]);
  const empty = efficiencyMetric({ coverageComplete: false }, []);
  render(<DeviceSetPerformanceSection duration="1h" metrics={[stored, empty]} inputUnits="display" />);

  expect(screen.queryByTestId("efficiency-estimate-note")).not.toBeInTheDocument();
});
