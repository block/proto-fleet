import { PowerWarning, type PowerWarningProps } from "./PowerDialog";
import { useDeviceType } from "@/protoOS/store";

const minerCopy = {
  title: "Wake up miner?",
  subtitle: "This miner is asleep and not hashing. Waking it up will resume normal hashing activity.",
  confirmText: "Wake up miner",
};

const containerCopy = {
  title: "Start mining?",
  subtitle: "The container is not hashing. Starting mining will resume hashing.",
  confirmText: "Start mining",
};

const WarnWakeDialog = (props: PowerWarningProps) => {
  const copy = useDeviceType() === "container" ? containerCopy : minerCopy;

  return <PowerWarning {...props} {...copy} testId="warn-wake-up-dialog" confirmTestId="wake-up-button" />;
};

export default WarnWakeDialog;
