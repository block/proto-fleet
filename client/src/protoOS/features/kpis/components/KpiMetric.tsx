import KpiLineChart from "./KpiLineChart/KpiLineChart";
import type { useKpiMetricData } from "@/protoOS/features/kpis/useKpiMetricData";
import { convertAndFormatMeasurement, type DisplayMetricUnit, type Measurement } from "@/protoOS/store";
import ErrorBoundary from "@/shared/components/ErrorBoundary";
import ProgressCircular from "@/shared/components/ProgressCircular";
import type { StatProps } from "@/shared/components/Stat";
import Stats from "@/shared/components/Stats";

interface KpiMetricProps {
  data: ReturnType<typeof useKpiMetricData>;
  units: DisplayMetricUnit;
  chartUnits?: DisplayMetricUnit;
  performer?: Pick<StatProps, "label" | "value">;
}

const KpiMetric = ({ data, units, chartUnits = units, performer }: KpiMetricProps) => {
  const { aggregates, xAxisDomain, ...chart } = data;
  if (!aggregates || !chart.chartData.length) {
    return (
      <div className="flex h-full w-full items-center justify-center">
        <ProgressCircular indeterminate />
      </div>
    );
  }

  const stat = (label: string, measurement?: Measurement): StatProps => ({
    label,
    value: convertAndFormatMeasurement(measurement, units, false),
    units,
    size: "small",
  });
  const stats = [stat("Average", aggregates.avg), stat("Highest", aggregates.max), stat("Lowest", aggregates.min)];
  if (performer) stats.push({ ...performer, size: "small" });

  return (
    <ErrorBoundary>
      <Stats stats={stats} />
      <KpiLineChart {...chart} units={chartUnits} xAxisDomainOverride={xAxisDomain} />
    </ErrorBoundary>
  );
};

export default KpiMetric;
