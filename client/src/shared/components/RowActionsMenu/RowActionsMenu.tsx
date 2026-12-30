import { Fragment, type ReactNode, useCallback, useEffect, useRef, useState } from "react";
import clsx from "clsx";

import { Ellipsis } from "@/shared/assets/icons";
import { iconSizes } from "@/shared/assets/icons/constants";
import ActionSheet from "@/shared/components/ActionSheet";
import Button, { type ButtonVariant, sizes, variants } from "@/shared/components/Button";
import Divider from "@/shared/components/Divider";
import Popover, { PopoverProvider, popoverSizes, usePopover } from "@/shared/components/Popover";
import Row from "@/shared/components/Row";
import { positions } from "@/shared/constants";
import { useClickOutside } from "@/shared/hooks/useClickOutside";
import { useWindowDimensions } from "@/shared/hooks/useWindowDimensions";
import { filterActionsKeepingDividers } from "@/shared/utils/filterActionsKeepingDividers";

export interface RowAction {
  label: string;
  onClick: () => void;
  icon?: ReactNode;
  // Thick divider rendered below the row; suppressed on the last row.
  showGroupDivider?: boolean;
  hidden?: boolean;
  disabled?: boolean;
  disabledReason?: string;
  danger?: boolean;
  testId?: string;
}

interface RowActionsMenuProps {
  actions: RowAction[];
  hideDisabledActions?: boolean;
  ariaLabel?: string;
  testIdPrefix?: string;
  // Falls back to `${testIdPrefix}-trigger` / `row-actions-menu-trigger`.
  triggerTestId?: string;
  disabled?: boolean;
  triggerLabel?: string;
  triggerClassName?: string;
  triggerVariant?: ButtonVariant;
  triggerSuffixIcon?: ReactNode;
  onOpenChange?: (open: boolean) => void;
  popoverTestId?: string;
}

const RowActionsMenu = ({
  actions,
  hideDisabledActions,
  ariaLabel = "Row actions",
  testIdPrefix,
  triggerTestId,
  disabled,
  triggerLabel,
  triggerClassName,
  triggerVariant,
  triggerSuffixIcon,
  onOpenChange,
  popoverTestId,
}: RowActionsMenuProps) => (
  <PopoverProvider>
    <RowActionsMenuInner
      actions={actions}
      hideDisabledActions={hideDisabledActions}
      ariaLabel={ariaLabel}
      testIdPrefix={testIdPrefix}
      triggerTestId={triggerTestId}
      disabled={disabled}
      triggerLabel={triggerLabel}
      triggerClassName={triggerClassName}
      triggerVariant={triggerVariant}
      triggerSuffixIcon={triggerSuffixIcon}
      onOpenChange={onOpenChange}
      popoverTestId={popoverTestId}
    />
  </PopoverProvider>
);

const RowActionsMenuInner = ({
  actions,
  hideDisabledActions,
  ariaLabel,
  testIdPrefix,
  triggerTestId,
  disabled,
  triggerLabel,
  triggerClassName,
  triggerVariant,
  triggerSuffixIcon,
  onOpenChange,
  popoverTestId: popoverTestIdProp,
}: Required<Pick<RowActionsMenuProps, "actions" | "ariaLabel">> &
  Pick<
    RowActionsMenuProps,
    | "hideDisabledActions"
    | "testIdPrefix"
    | "triggerTestId"
    | "disabled"
    | "triggerLabel"
    | "triggerClassName"
    | "triggerVariant"
    | "triggerSuffixIcon"
    | "onOpenChange"
    | "popoverTestId"
  >) => {
  const { triggerRef, setPopoverRenderMode } = usePopover();
  const { isPhone } = useWindowDimensions();
  const [openedBy, setMenuOpen] = useState<false | "keyboard" | "pointer">(false);
  const isOpen = openedBy !== false;
  const previousOpen = useRef(false);
  const resolvedTriggerTestId =
    triggerTestId ?? (testIdPrefix ? `${testIdPrefix}-trigger` : "row-actions-menu-trigger");
  const popoverTestId = popoverTestIdProp ?? (testIdPrefix ? `${testIdPrefix}-popover` : "row-actions-menu-popover");

  // Portal-fixed keeps the popover above the list's overflow scroll containers.
  useEffect(() => {
    setPopoverRenderMode("portal-fixed");
  }, [setPopoverRenderMode]);

  // Disabled hard-closes; re-enable doesn't resurrect, operator must reopen.
  const open = isOpen && !disabled;

  useEffect(() => {
    if (previousOpen.current !== isOpen) {
      previousOpen.current = isOpen;
      onOpenChange?.(isOpen);
    }
  }, [isOpen, onOpenChange]);

  const onClickOutside = useCallback(() => setMenuOpen(false), [setMenuOpen]);
  useClickOutside({
    enabled: open,
    ref: triggerRef,
    onClickOutside,
    ignoreSelectors: [".popover-content", `[data-testid="${popoverTestId}"]`],
  });

  // Assign duplicate occurrences before filtering, so hiding another row does
  // not change the identity of a surviving action. Prefer explicit test IDs.
  const occurrences = new Map<string, number>();
  const keyedActions = actions.map((action) => {
    const identity = action.testId ?? action.label;
    const occurrence = occurrences.get(identity) ?? 0;
    occurrences.set(identity, occurrence + 1);
    return { ...action, rowKey: JSON.stringify([identity, occurrence]) };
  });
  const visibleActions = filterActionsKeepingDividers(
    keyedActions,
    (action) => !action.hidden && !(hideDisabledActions && action.disabled),
  );

  // Reset this component before committing an empty menu. Notify the parent
  // through the open-state effect, so restored actions require a new click.
  if (isOpen && visibleActions.length === 0) setMenuOpen(false);

  if (!visibleActions.length) return null;

  const selectAction = (action: RowAction) => {
    // A confirmation dialog needs a stable element to return focus to after the menu unmounts.
    triggerRef.current?.querySelector("button")?.focus({ preventScroll: true });
    action.onClick();
  };

  return (
    <div className="relative" ref={triggerRef}>
      <Button
        className={triggerClassName ?? "-my-[10px] !p-[14px]"}
        size={sizes.compact}
        variant={triggerVariant ?? variants.textOnly}
        prefixIcon={triggerLabel ? undefined : <Ellipsis width={iconSizes.small} className="text-text-primary-70" />}
        suffixIcon={triggerSuffixIcon}
        ariaLabel={ariaLabel}
        ariaHasPopup="menu"
        ariaExpanded={open}
        testId={resolvedTriggerTestId}
        disabled={disabled}
        onClick={(event) => {
          if (open) setMenuOpen(false);
          else setMenuOpen(event.detail === 0 ? "keyboard" : "pointer");
        }}
      >
        {triggerLabel}
      </Button>
      {open && isPhone ? (
        <ActionSheet
          focusOnOpen={openedBy === "keyboard"}
          items={visibleActions.map((action) => ({
            disabled: action.disabled,
            disabledReason: action.disabledReason,
            danger: action.danger,
            icon: action.icon,
            label: action.label,
            onClick: () => selectAction(action),
            showGroupDivider: action.showGroupDivider,
            testId: action.testId,
          }))}
          onClose={() => setMenuOpen(false)}
          contentTestId={popoverTestId}
          testId={`${popoverTestId}-sheet`}
        />
      ) : null}
      {open && !isPhone ? (
        <Popover
          // Cap to the visible viewport (8px off top + bottom) and scroll internally
          // so a menu taller than the screen stays fully reachable. `constrainHeightToViewport`
          // caps the popover wrapper, scrolls the inner content surface, and tracks
          // `visualViewport`, so the cap holds under pinch-zoom / browser-chrome collapse
          // where a CSS `100vh` cap would exceed the tappable area. Pairs with the
          // portal-fixed flip/clamp, which pins a capped menu 8px off both edges (#727).
          className="!space-y-0 !rounded-2xl px-0 pt-2 pb-1"
          constrainHeightToViewport
          focusOnOpen={openedBy === "keyboard"}
          closeIgnoreSelectors={[`[data-testid="${resolvedTriggerTestId}"]`]}
          closePopover={() => setMenuOpen(false)}
          position={positions["bottom right"]}
          size={popoverSizes.small}
          offset={8}
          testId={popoverTestId}
        >
          {visibleActions.map((action, index) => (
            <Fragment key={action.rowKey}>
              <div
                className={action.disabled ? "px-4 opacity-50" : "px-4"}
                title={action.disabled ? action.disabledReason : undefined}
              >
                <Row
                  className={clsx("text-emphasis-300", action.danger && "text-intent-critical-fill")}
                  prefixIcon={action.icon}
                  testId={action.testId}
                  onClick={() => {
                    setMenuOpen(false);
                    selectAction(action);
                  }}
                  disabled={action.disabled}
                  compact
                  divider={false}
                >
                  <span>{action.label}</span>
                  {action.disabled && action.disabledReason ? (
                    <span className="mt-1 block text-200 text-text-primary-70">{action.disabledReason}</span>
                  ) : null}
                </Row>
              </div>
              {action.showGroupDivider && index < visibleActions.length - 1 ? <Divider dividerStyle="thick" /> : null}
            </Fragment>
          ))}
        </Popover>
      ) : null}
    </div>
  );
};

export default RowActionsMenu;
