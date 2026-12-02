import { type ButtonVariant, variants } from "@/shared/components/Button";
import { type ButtonProps } from "@/shared/components/ButtonGroup/types";

/**
 * What the user can do while the request of a confirm flow is in progress.
 *
 * - `"dismissible"`: the cancel button and the Escape key close the dialog.
 * - `"escapeOnly"`: the cancel button is disabled, and the Escape key closes
 *   the dialog.
 * - `"locked"`: the cancel button is disabled, and the Escape key does
 *   nothing.
 *
 * The confirm button shows a spinner and is disabled in each case.
 */
export type ConfirmBusyRule = "dismissible" | "escapeOnly" | "locked";

export interface ConfirmActionsOptions {
  confirmText: string;
  /** @default "primary" */
  confirmVariant?: ButtonVariant;
  /** Disables the confirm button, for example while the form is not valid. */
  confirmDisabled?: boolean;
  /** @default "Cancel" */
  cancelText?: string;
  /** True while the request that the confirm button started is in progress. */
  busy?: boolean;
  /** The caller selects the rule. It has no default. */
  whileBusy: ConfirmBusyRule;
  onConfirm: () => void;
  /** Called from the cancel button and from the Escape key. */
  onDismiss: () => void;
}

interface ConfirmActions {
  /** The cancel button, then the confirm button. */
  buttons: ButtonProps[];
  /** The `onDismiss` value for the dialog or the modal. It is `undefined` while the dismissal is locked. */
  onDismiss: (() => void) | undefined;
}

/**
 * The two buttons and the dismiss handler of a confirm flow: "confirm, then
 * run the request with a loading button". This function is the one place for
 * the rules that apply while the request is in progress.
 */
export const getConfirmActions = ({
  confirmText,
  confirmVariant = variants.primary,
  confirmDisabled = false,
  cancelText = "Cancel",
  busy = false,
  whileBusy,
  onConfirm,
  onDismiss,
}: ConfirmActionsOptions): ConfirmActions => {
  const cancelLocked = busy && whileBusy !== "dismissible";
  const dismissLocked = busy && whileBusy === "locked";

  return {
    buttons: [
      {
        text: cancelText,
        variant: variants.secondary,
        onClick: () => onDismiss(),
        disabled: cancelLocked,
      },
      {
        text: confirmText,
        variant: confirmVariant,
        onClick: () => onConfirm(),
        loading: busy,
        disabled: confirmDisabled,
      },
    ],
    onDismiss: dismissLocked ? undefined : onDismiss,
  };
};
