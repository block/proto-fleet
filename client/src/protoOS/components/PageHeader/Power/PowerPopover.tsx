import { useDeviceType, useIsAwake } from "@/protoOS/store";
import { variants } from "@/shared/components/Button";
import { groupVariants } from "@/shared/components/ButtonGroup";
import Popover, { popoverSizes } from "@/shared/components/Popover";
import { positions } from "@/shared/constants";

interface PowerPopoverProps {
  /** Each action is omitted when the miner does not support its command. */
  onReboot?: () => void;
  onSleep?: () => void;
  onWake?: () => void;
}

const minerCopy = (isAwake: boolean) =>
  isAwake
    ? { subtitle: "Reboot or put your miner into sleep mode.", startStop: "Sleep" }
    : { subtitle: "Reboot or wake up your miner.", startStop: "Wake up" };

// The container offers one action, so a subtitle would only repeat its label.
const containerCopy = (isAwake: boolean) => ({
  subtitle: undefined,
  startStop: isAwake ? "Stop mining" : "Start mining",
});

const PowerPopover = ({ onReboot, onSleep, onWake }: PowerPopoverProps) => {
  const isAwake = useIsAwake();
  const copy = useDeviceType() === "container" ? containerCopy(isAwake) : minerCopy(isAwake);
  const onStartStop = isAwake ? onSleep : onWake;
  const rebootButton = onReboot
    ? { text: "Reboot", onClick: onReboot, variant: variants.secondary, testId: "popover-reboot-button" }
    : undefined;
  const startStopButton = onStartStop
    ? {
        text: copy.startStop,
        onClick: onStartStop,
        variant: variants.secondary,
        testId: isAwake ? "popover-sleep-button" : "popover-wake-up-button",
      }
    : undefined;

  return (
    <Popover
      title="Power"
      subtitle={copy.subtitle}
      size={popoverSizes.small}
      buttons={[rebootButton, startStopButton].filter((button) => button !== undefined)}
      buttonGroupVariant={groupVariants.stack}
      position={positions["bottom left"]}
      testId="power-popover"
    />
  );
};

export default PowerPopover;
