import { motion } from "motion/react";
import { ReactNode, useCallback, useEffect, useRef } from "react";
import clsx from "clsx";

import { variants } from "@/shared/components/Button";
import ButtonGroup from "@/shared/components/ButtonGroup";
import { groupVariants } from "@/shared/components/ButtonGroup/constants";
import { ButtonProps } from "@/shared/components/ButtonGroup/types";
import Header from "@/shared/components/Header";
import PageOverlay from "@/shared/components/PageOverlay";
import { PopoverLayerContext } from "@/shared/components/Popover/PopoverLayerContext";
import ProgressCircular from "@/shared/components/ProgressCircular";
import { useEscapeDismiss } from "@/shared/hooks/useEscapeDismiss";
import useSlideUpAnimation from "@/shared/hooks/useSlideUpAnimation";

export interface DialogProps {
  className?: string;
  children?: ReactNode;
  icon?: ReactNode;
  loading?: boolean;
  inert?: boolean;
  preventScroll?: boolean;
  open?: boolean;
  subtitle?: string;
  subtitleClassName?: string;
  subtitleSize?: string;
  testId?: string;
  title: string;
  titleSize?: string;
  headerClassName?: string;
  buttonGroupVariant?: keyof typeof groupVariants;
  buttons?: ButtonProps[];
  onDismiss?: () => void;
  manageFocus?: boolean;
}

const Dialog = ({
  className,
  children,
  icon,
  loading,
  inert,
  preventScroll,
  open,
  subtitle,
  subtitleClassName,
  subtitleSize = "text-heading-100",
  testId,
  title,
  titleSize = "text-heading-300",
  headerClassName,
  buttonGroupVariant = groupVariants.justifyBetween,
  buttons,
  onDismiss,
  manageFocus = false,
}: DialogProps) => {
  const dialogRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!manageFocus || open === false) return;
    const dialog = dialogRef.current;
    if (!dialog) return;
    const previous = document.activeElement;
    const focusableElements = () =>
      [...dialog.querySelectorAll<HTMLElement>("button, input, select, textarea, a[href], [tabindex]")].filter(
        (element) => !element.matches(':disabled, [tabindex="-1"]') && element.getClientRects().length > 0,
      );
    (focusableElements()[0] ?? dialog).focus({ preventScroll: true });
    const trapFocus = (event: KeyboardEvent) => {
      if (event.key !== "Tab" || [...document.querySelectorAll('[role="dialog"]')].slice(-1)[0] !== dialog) return;
      const targets = focusableElements();
      if (targets.length === 0) {
        event.preventDefault();
        dialog.focus({ preventScroll: true });
        return;
      }
      const index = targets.findIndex((element) => element === document.activeElement);
      if (index < 0 || (event.shiftKey && index === 0) || (!event.shiftKey && index === targets.length - 1)) {
        event.preventDefault();
        targets[event.shiftKey ? targets.length - 1 : 0].focus();
      }
    };
    document.addEventListener("keydown", trapFocus);
    return () => {
      document.removeEventListener("keydown", trapFocus);
      if (previous instanceof HTMLElement && previous.isConnected) previous.focus({ preventScroll: true });
    };
  }, [manageFocus, open]);
  const slideUpAnimation = useSlideUpAnimation();
  const footerConfig = getDialogFooterConfig(buttons, buttonGroupVariant);
  const footerButtons = footerConfig.stacked
    ? footerConfig.buttons.map(addDialogMobileStackOrderClass)
    : footerConfig.buttons;

  const dismissDialog = useCallback(() => {
    onDismiss?.();
  }, [onDismiss]);

  useEscapeDismiss(open === false ? undefined : dismissDialog);

  return (
    <PopoverLayerContext.Provider value={70}>
      <PageOverlay open={open} zIndex="z-60" shouldPreventScroll={preventScroll} position="top">
        <motion.div
          {...slideUpAnimation}
          ref={dialogRef}
          role="dialog"
          tabIndex={manageFocus ? -1 : undefined}
          aria-modal="true"
          aria-label={title}
          className={clsx(
            "mt-16 h-fit max-h-[calc(100dvh-(--spacing(32)))] w-108 max-w-[calc(100vw-theme(spacing.4))] overflow-x-hidden overflow-y-auto rounded-3xl bg-surface-elevated-base shadow-200 phone:mt-10 phone:max-h-[calc(100dvh-theme(spacing.10))] phone:w-screen phone:max-w-none phone:min-w-[100vw] phone:rounded-[16px]",
            className,
          )}
          data-testid={testId}
          inert={inert}
        >
          <div className="p-6">
            <div className="flex flex-col gap-3">
              {loading ? (
                <div className="flex w-10 items-center justify-center rounded-lg bg-surface-5 py-2.5">
                  <ProgressCircular indeterminate />
                </div>
              ) : null}
              {!loading ? icon : null}
              <Header
                className={headerClassName}
                subtitleClassName={subtitleClassName}
                title={title}
                subtitle={subtitle}
                titleSize={titleSize}
                subtitleSize={subtitleSize}
              />
            </div>
            {children ? <div className="mt-4">{children}</div> : null}
          </div>
          {footerConfig.buttons.length > 0 ? (
            <ButtonGroup
              buttons={footerButtons}
              variant={footerConfig.variant}
              sortButtons={footerConfig.sortButtons}
              fillButtonsOnMobile={!footerConfig.stacked}
              fullWidthButtons={footerConfig.stacked}
              fullWidthOnMobile={footerConfig.stacked}
              className="rounded-b-3xl bg-surface-5 p-6"
            />
          ) : null}
        </motion.div>
      </PageOverlay>
    </PopoverLayerContext.Provider>
  );
};

const LONG_DIALOG_BUTTON_TEXT_LENGTH = 16;
const closingActionText = new Set(["cancel", "close", "dismiss", "done"]);

function getDialogFooterConfig(buttons: ButtonProps[] | undefined, requestedVariant: keyof typeof groupVariants) {
  if (!buttons || buttons.length === 0) {
    return {
      buttons: [],
      sortButtons: true,
      stacked: false,
      variant: requestedVariant,
    };
  }

  const shouldStack =
    requestedVariant === groupVariants.stack ||
    buttons.length >= 3 ||
    (buttons.length === 2 && buttons.some((button) => (button.text?.length ?? 0) > LONG_DIALOG_BUTTON_TEXT_LENGTH));

  if (!shouldStack) {
    return {
      buttons,
      sortButtons: true,
      stacked: false,
      variant: requestedVariant,
    };
  }

  return {
    buttons: orderStackedDialogButtons(buttons),
    sortButtons: false,
    stacked: true,
    variant: groupVariants.stack,
  };
}

function orderStackedDialogButtons(buttons: ButtonProps[]): ButtonProps[] {
  const primaryActions = buttons.filter(isPrimaryDialogAction);
  const closingActions = buttons.filter((button) => !isPrimaryDialogAction(button) && isClosingDialogAction(button));
  const secondaryActions = buttons.filter((button) => !isPrimaryDialogAction(button) && !isClosingDialogAction(button));
  return [...primaryActions, ...secondaryActions, ...closingActions];
}

function addDialogMobileStackOrderClass(button: ButtonProps): ButtonProps {
  const mobileOrderClassName = isPrimaryDialogAction(button)
    ? "phone:order-1"
    : isClosingDialogAction(button)
      ? "phone:order-3"
      : "phone:order-2";

  return {
    ...button,
    className: clsx(mobileOrderClassName, button.className),
  };
}

function isPrimaryDialogAction(button: ButtonProps): boolean {
  return (
    button.variant === variants.primary || button.variant === variants.danger || button.variant === variants.accent
  );
}

function isClosingDialogAction(button: ButtonProps): boolean {
  return closingActionText.has(button.text?.trim().toLowerCase() ?? "");
}

export default Dialog;
