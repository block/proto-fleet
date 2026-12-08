import PreferenceModal, { type PreferenceOption } from "./PreferenceModal";
import type { FlowUnit } from "./types";

const options: PreferenceOption<FlowUnit>[] = [
  { value: "GPM", text: "US gallons per minute (GPM)" },
  { value: "L/min", text: "Liters per minute (L/min)" },
];

const FlowUnitsSwitcher = ({
  onClickDone,
  flowUnit,
  setFlowUnit,
}: {
  onClickDone: () => void;
  flowUnit: FlowUnit;
  setFlowUnit: (unit: FlowUnit) => void;
}) => (
  <PreferenceModal title="Flow" options={options} value={flowUnit} onChange={setFlowUnit} onClickDone={onClickDone} />
);

export default FlowUnitsSwitcher;
