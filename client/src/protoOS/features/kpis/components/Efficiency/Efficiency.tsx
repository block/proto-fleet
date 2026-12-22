import { useMemo } from "react";
import KpiMetric from "@/protoOS/features/kpis/components/KpiMetric";
import { getHighestAveragePerformer } from "@/protoOS/features/kpis/metricSeries";
import { useKpiMetricData } from "@/protoOS/features/kpis/useKpiMetricData";

const Efficiency = () => {
  const data = useKpiMetricData("efficiency");

  // Higher J/TH means less efficient, so the highest average is the lowest performer.
  const lowestPerformer = useMemo(() => getHighestAveragePerformer(data.series), [data.series]);

  return <KpiMetric data={data} units="J/TH" performer={{ label: "Lowest Performer", value: lowestPerformer }} />;
};

export default Efficiency;
