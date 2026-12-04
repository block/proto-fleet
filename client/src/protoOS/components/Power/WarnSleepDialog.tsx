import { useDeviceType } from "@/protoOS/store";
import { variants } from "@/shared/components/Button";
import Dialog from "@/shared/components/Dialog";

interface WarnSleepDialogProps {
  onClose: () => void;
  onSubmit: () => void;
  open?: boolean;
}

const minerCopy = {
  title: "Enter sleep mode?",
  subtitle:
    "Your miner will stop hashing when in sleep mode but will still be powered on. Do not repair a miner when it's in sleep mode.",
  submit: "Enter sleep mode",
};

const containerCopy = {
  title: "Stop mining?",
  subtitle: "The container will stop hashing until you start mining again.",
  submit: "Stop mining",
};

const WarnSleepDialog = ({ onClose, onSubmit, open }: WarnSleepDialogProps) => {
  const copy = useDeviceType() === "container" ? containerCopy : minerCopy;

  return (
    <Dialog
      open={open}
      title={copy.title}
      preventScroll
      subtitle={copy.subtitle}
      subtitleSize="text-300"
      testId="warn-sleep-dialog"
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
          testId: "sleep-button",
        },
      ]}
    />
  );
};

export default WarnSleepDialog;
