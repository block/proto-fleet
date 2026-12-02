import { useTemperatureUnit } from "@/protoOS/store";
import SharedTemperatureValue from "@/shared/components/TemperatureValue";

interface TemperatureValueProps {
  value: number | undefined | null;
}

/** Shows a Celsius value in the temperature unit of the ProtoOS preferences. */
function TemperatureValue({ value }: TemperatureValueProps) {
  const temperatureUnit = useTemperatureUnit();

  return <SharedTemperatureValue value={value} temperatureUnit={temperatureUnit} />;
}

export default TemperatureValue;
