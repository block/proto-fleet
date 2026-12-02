import PreferenceModal, { type PreferenceOption } from "./PreferenceModal";
import { type TemperatureUnit } from "./types";

const options: PreferenceOption<TemperatureUnit>[] = [
  { value: "C", text: "Celsius (ºC)", testId: "celsius-option" },
  { value: "F", text: "Fahrenheit (ºF)", testId: "fahrenheit-option" },
];

interface TemperatureUnitsSwitcherProps {
  onClickDone: () => void;
  temperatureUnit: TemperatureUnit;
  setTemperatureUnit: (unit: TemperatureUnit) => void;
}

const TemperatureUnitsSwitcher = ({
  onClickDone,
  temperatureUnit,
  setTemperatureUnit,
}: TemperatureUnitsSwitcherProps) => (
  <PreferenceModal
    title="Temperature"
    options={options}
    value={temperatureUnit}
    onChange={setTemperatureUnit}
    onClickDone={onClickDone}
  />
);

export default TemperatureUnitsSwitcher;
