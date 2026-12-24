import { useTemperatureUnit } from "@/protoOS/store/hooks/useUI";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";
import { convertCtoF } from "@/shared/utils/telemetryFormat";

const ModuleTemperature = ({ value }: { value: number | null }) => {
  const unit = useTemperatureUnit();
  const displayValue = value === null ? null : unit === "F" ? convertCtoF(value) : value;
  return (
    <span className="tabular-nums">
      {displayValue === null ? INACTIVE_PLACEHOLDER : `${displayValue.toFixed(1)} °${unit}`}
    </span>
  );
};

export default ModuleTemperature;
