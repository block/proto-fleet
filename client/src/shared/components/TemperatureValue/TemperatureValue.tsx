import SkeletonBar from "@/shared/components/SkeletonBar";
import type { TemperatureUnit } from "@/shared/features/preferences/types";
import { convertCtoF } from "@/shared/utils/telemetryFormat";

interface TemperatureValueProps {
  value: number | undefined | null;
  temperatureUnit: TemperatureUnit;
}

function TemperatureValue({ value, temperatureUnit }: TemperatureValueProps) {
  if (value === null) {
    return <>N/A</>;
  }

  if (value === undefined) {
    return <SkeletonBar />;
  }

  const displayValue = temperatureUnit === "F" ? convertCtoF(value) : value;

  return (
    <>
      {displayValue.toFixed(1)} °{temperatureUnit}
    </>
  );
}

export default TemperatureValue;
