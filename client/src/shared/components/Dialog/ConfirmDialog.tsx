import { type ConfirmActionsOptions, getConfirmActions } from "./confirmActions";
import Dialog, { type DialogProps } from "./Dialog";

type ConfirmDialogProps = Omit<DialogProps, "buttons" | "onDismiss"> & ConfirmActionsOptions;

/**
 * A dialog that asks the user to confirm an action. It has a cancel button
 * and a confirm button. While `busy` is true, the confirm button shows a
 * spinner, and `whileBusy` selects if the user can close the dialog.
 *
 * The caller holds the state of the request: it sets `busy`, and it closes
 * the dialog when the request is complete.
 */
const ConfirmDialog = ({
  confirmText,
  confirmVariant,
  confirmDisabled,
  cancelText,
  buttonTestIds,
  busy,
  whileBusy,
  onConfirm,
  onDismiss,
  ...dialogProps
}: ConfirmDialogProps) => {
  const actions = getConfirmActions({
    confirmText,
    confirmVariant,
    confirmDisabled,
    cancelText,
    buttonTestIds,
    busy,
    whileBusy,
    onConfirm,
    onDismiss,
  });

  return <Dialog {...dialogProps} buttons={actions.buttons} onDismiss={actions.onDismiss} />;
};

export default ConfirmDialog;
