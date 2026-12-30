import Dialog, { ConfirmDialog } from "@/shared/components/Dialog";

export interface PowerDialogProps {
  open?: boolean;
}

export interface PowerWarningProps extends PowerDialogProps {
  onClose: () => void;
  onSubmit: () => void;
}

interface PowerMessage {
  title: string;
  subtitle: string;
  testId: string;
}

export const PowerProgress = (props: PowerDialogProps & PowerMessage) => (
  <Dialog {...props} preventScroll subtitleSize="text-300" loading />
);

export const PowerWarning = ({
  onClose,
  onSubmit,
  confirmTestId,
  ...props
}: PowerWarningProps & PowerMessage & { confirmText: string; confirmTestId: string }) => (
  <ConfirmDialog
    {...props}
    preventScroll
    subtitleSize="text-300"
    buttonTestIds={{ cancel: "cancel-button", confirm: confirmTestId }}
    whileBusy="dismissible"
    onDismiss={onClose}
    onConfirm={onSubmit}
  />
);
