import KpiMetric from "@/protoOS/features/kpis/components/KpiMetric";
import { useKpiMetricData } from "@/protoOS/features/kpis/useKpiMetricData";

const PowerUsage = () => {
  const data = useKpiMetricData("power");

  return <KpiMetric data={data} units="kW" chartUnits="W" />;
};

export default PowerUsage;
