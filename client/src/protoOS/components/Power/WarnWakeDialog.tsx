import { useDeviceType } from "@/protoOS/store";
import { variants } from "@/shared/components/Button";
import Dialog from "@/shared/components/Dialog";

interface WarnWakeDialogProps {
  onClose: () => void;
  onSubmit: () => void;
  open?: boolean;
}

const minerCopy = {
  title: "Wake up miner?",
  subtitle: "This miner is asleep and not hashing. Waking it up will resume normal hashing activity.",
  submit: "Wake up miner",
};

const containerCopy = {
  title: "Start mining?",
  subtitle: "The container is not hashing. Starting mining will resume hashing.",
  submit: "Start mining",
};

const WarnWakeDialog = ({ onClose, onSubmit, open }: WarnWakeDialogProps) => {
  const copy = useDeviceType() === "container" ? containerCopy : minerCopy;

  return (
    <Dialog
      open={open}
      title={copy.title}
      preventScroll
      subtitle={copy.subtitle}
      subtitleSize="text-300"
      testId="warn-wake-up-dialog"
      onDismiss={onClose}
      buttons={[
        {
          text: "Cancel",
          onClick: onClose,
          variant: variants.secondary,
          testId: "cancel-button",
        },
        {
          text: copy.submit,
          onClick: onSubmit,
          variant: variants.primary,
          testId: "wake-up-button",
        },
      ]}
    />
  );
};

export default WarnWakeDialog;
