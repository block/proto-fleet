import { useMemo } from "react";
import KpiMetric from "@/protoOS/features/kpis/components/KpiMetric";
import { getHighestMaximumPerformer } from "@/protoOS/features/kpis/metricSeries";
import { useKpiMetricData } from "@/protoOS/features/kpis/useKpiMetricData";
import { temperatureDisplayUnit, useTemperatureUnit } from "@/protoOS/store";

const singularTitleCase = (segmentsLabel: string) => {
  const singular = segmentsLabel.endsWith("s") ? segmentsLabel.slice(0, -1) : segmentsLabel;
  return singular.charAt(0).toUpperCase() + singular.slice(1);
};

const Temperature = () => {
  const data = useKpiMetricData("temperature");
  const temperatureUnit = useTemperatureUnit();
  const hottest = useMemo(() => getHighestMaximumPerformer(data.series), [data.series]);
  const performer = hottest ? { label: `Hottest ${singularTitleCase(data.segmentsLabel)}`, value: hottest } : undefined;

  return <KpiMetric data={data} units={temperatureDisplayUnit(temperatureUnit)} performer={performer} />;
};

export default Temperature;
