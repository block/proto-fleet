import { useMemo } from "react";
import KpiMetric from "@/protoOS/features/kpis/components/KpiMetric";
import { getLowestAveragePerformer } from "@/protoOS/features/kpis/metricSeries";
import { useKpiMetricData } from "@/protoOS/features/kpis/useKpiMetricData";

const Hashrate = () => {
  const data = useKpiMetricData("hashrate");
  const lowestPerformer = useMemo(() => getLowestAveragePerformer(data.series), [data.series]);

  return <KpiMetric data={data} units="TH/s" performer={{ label: "Lowest Performer", value: lowestPerformer }} />;
};

export default Hashrate;
