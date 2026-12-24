import { PowerWarning, type PowerWarningProps } from "./PowerDialog";
import { useDeviceType } from "@/protoOS/store";

const minerCopy = {
  title: "Enter sleep mode?",
  subtitle:
    "Your miner will stop hashing when in sleep mode but will still be powered on. Do not repair a miner when it's in sleep mode.",
  confirmText: "Enter sleep mode",
};

const containerCopy = {
  title: "Stop mining?",
  subtitle: "The container will stop hashing until you start mining again.",
  confirmText: "Stop mining",
};

const WarnSleepDialog = (props: PowerWarningProps) => {
  const copy = useDeviceType() === "container" ? containerCopy : minerCopy;

  return <PowerWarning {...props} {...copy} testId="warn-sleep-dialog" confirmTestId="sleep-button" />;
};

export default WarnSleepDialog;
