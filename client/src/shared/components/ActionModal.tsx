import { type ReactNode } from "react";

import { Alert } from "@/shared/assets/icons";
import { type ButtonProps } from "@/shared/components/ButtonGroup";
import Callout from "@/shared/components/Callout";
import Dialog, { getConfirmActions } from "@/shared/components/Dialog";
import Modal from "@/shared/components/Modal";

export const ActionModal = ({
  title,
  busy = false,
  error,
  readOnly = false,
  confirm = "Save",
  allowDismissWhileBusy = false,
  confirmVariant = "primary",
  cancel = "Cancel",
  valid = true,
  presentation = "modal",
  initialFocus,
  children,
  onSubmit,
  onDismiss,
}: {
  title: string;
  busy?: boolean;
  error?: string;
  readOnly?: boolean;
  confirm?: string;
  allowDismissWhileBusy?: boolean;
  confirmVariant?: ButtonProps["variant"];
  cancel?: string;
  valid?: boolean;
  presentation?: "modal" | "dialog";
  initialFocus?: "firstControl" | "dialog";
  children: ReactNode;
  onSubmit: () => void;
  onDismiss: () => void;
}) => {
  const { buttons, onDismiss: dismiss } = getConfirmActions({
    confirmText: confirm,
    confirmVariant,
    confirmDisabled: !valid || readOnly,
    cancelText: cancel,
    busy,
    whileBusy: allowDismissWhileBusy ? "dismissible" : "locked",
    onConfirm: () => {
      if (valid && !busy && !readOnly) onSubmit();
    },
    onDismiss,
  });
  const content = (
    <div className="flex flex-col gap-4">
      <fieldset className="flex flex-col gap-4" disabled={busy || readOnly}>
        {children}
      </fieldset>
      {error ? <Callout title={error} intent="danger" prefixIcon={<Alert />} /> : null}
    </div>
  );
  if (presentation === "dialog") {
    return (
      <Dialog open title={title} onDismiss={dismiss} manageFocus buttons={buttons}>
        {content}
      </Dialog>
    );
  }
  return (
    <Modal
      open
      title={title}
      dialogLabel={title}
      onDismiss={dismiss}
      manageFocus
      initialFocus={initialFocus}
      buttons={buttons.map((button) => ({ ...button, dismissModalOnClick: false }))}
    >
      {content}
    </Modal>
  );
};
