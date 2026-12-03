import type { ReactElement } from "react";

import { Power, Stop } from "@/shared/assets/icons";
import { type ButtonVariant, variants } from "@/shared/components/Button";
import { ConfirmDialog, DialogIcon } from "@/shared/components/Dialog";

export type CurtailmentStopConfirmationAction = "restore" | "stopCurtailment";

interface CurtailmentStopConfirmationDialogProps {
  open: boolean;
  action: CurtailmentStopConfirmationAction;
  isSubmitting?: boolean;
  onCancel: () => void;
  onConfirm: () => void;
}

interface StopDialogCopy {
  title: string;
  body: string;
  confirmText: string;
  confirmVariant: ButtonVariant;
  icon: ReactElement;
  iconIntent: "critical" | "success";
}

function getStopDialogCopy(action: CurtailmentStopConfirmationAction): StopDialogCopy {
  if (action === "restore") {
    return {
      title: "Restore power?",
      body: "Restore miners in configured batches. Schedules stay suppressed until every miner is restored.",
      confirmText: "Restore power",
      confirmVariant: variants.primary,
      icon: <Power />,
      iconIntent: "success",
    };
  }

  return {
    title: "Stop curtailment?",
    body: "Stop this curtailment and start restoring miners in configured batches. Schedules stay suppressed until the event leaves restoring.",
    confirmText: "Confirm stop",
    confirmVariant: variants.danger,
    icon: <Stop />,
    iconIntent: "critical",
  };
}

function CurtailmentStopConfirmationDialog({
  open,
  action,
  isSubmitting = false,
  onCancel,
  onConfirm,
}: CurtailmentStopConfirmationDialogProps): ReactElement {
  const copy = getStopDialogCopy(action);
  return (
    <ConfirmDialog
      open={open}
      title={copy.title}
      icon={<DialogIcon intent={copy.iconIntent}>{copy.icon}</DialogIcon>}
      confirmText={copy.confirmText}
      confirmVariant={copy.confirmVariant}
      busy={isSubmitting}
      whileBusy="locked"
      onConfirm={onConfirm}
      onDismiss={onCancel}
    >
      <div className="text-300 text-text-primary-70">{copy.body}</div>
    </ConfirmDialog>
  );
}

export default CurtailmentStopConfirmationDialog;
