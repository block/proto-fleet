import { useKpiViewSelection } from "@/protoOS/features/kpis/kpiViewSelection";
import { type KpiMetricName, useChartDataForMetric, useMiner } from "@/protoOS/store";

export const useKpiMetricData = (metricName: KpiMetricName) => {
  const selection = useKpiViewSelection();
  const chart = useChartDataForMetric(metricName);
  const miner = useMiner(selection);

  return { ...chart, aggregates: miner?.[metricName]?.timeSeries?.aggregates };
};
