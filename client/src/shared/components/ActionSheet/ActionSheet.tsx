import { Fragment, type ReactNode, useCallback, useRef } from "react";
import clsx from "clsx";
import { createPortal } from "react-dom";

import Divider from "@/shared/components/Divider";
import Row from "@/shared/components/Row";
import { useClickOutside } from "@/shared/hooks/useClickOutside";
import { useEscapeDismiss } from "@/shared/hooks/useEscapeDismiss";
import { useFocusTrap } from "@/shared/hooks/useFocusTrap";

export interface ActionSheetItem {
  danger?: boolean;
  disabled?: boolean;
  disabledReason?: string;
  icon?: ReactNode;
  label?: string;
  loading?: boolean;
  onClick?: () => void;
  showGroupDivider?: boolean;
  testId?: string;
}

interface ActionSheetProps {
  contentTestId?: string;
  focusOnOpen?: boolean;
  items: ActionSheetItem[];
  onClose: () => void;
  testId?: string;
}

const ActionSheet = ({
  contentTestId = "action-sheet-content",
  focusOnOpen = false,
  items,
  onClose,
  testId = "action-sheet",
}: ActionSheetProps) => {
  const contentRef = useRef<HTMLDivElement>(null);
  const getContainer = useCallback(() => contentRef.current, []);

  useFocusTrap({ enabled: focusOnOpen, getContainer, holdFocusWhenEmpty: true });
  useEscapeDismiss(onClose);
  useClickOutside({ ref: contentRef, onClickOutside: onClose, mode: "layered" });

  const visibleItems = items.filter((item) => item.label);
  const nonDangerItems = visibleItems.filter((item) => !item.danger);
  const dangerItems = visibleItems.filter((item) => item.danger);

  const renderItem = (item: ActionSheetItem, index: number, items: ActionSheetItem[], danger = false) => {
    const disabled = item.disabled || item.loading;

    return (
      <Fragment key={`${danger ? "danger-" : ""}${item.label}-${index}`}>
        <Row
          testId={item.testId}
          className={clsx(
            "text-emphasis-300",
            danger ? "text-intent-critical-fill" : "text-text-primary",
            disabled && "pointer-events-none opacity-40",
          )}
          disabled={disabled}
          prefixIcon={item.icon}
          onClick={
            disabled
              ? undefined
              : () => {
                  item.onClick?.();
                  onClose();
                }
          }
          divider={false}
        >
          <span>{item.label}</span>
          {item.disabled && item.disabledReason ? (
            <span className="mt-1 block text-200 text-text-primary-70">{item.disabledReason}</span>
          ) : null}
        </Row>
        {item.showGroupDivider && index < items.length - 1 ? <Divider dividerStyle="thick" /> : null}
      </Fragment>
    );
  };

  return createPortal(
    <div
      className="fixed inset-0 z-60 flex items-end bg-grayscale-gray-20 dark:bg-black/60"
      data-testid={testId}
      role="presentation"
      onClick={(event) => {
        event.stopPropagation();
        onClose();
      }}
    >
      <div
        ref={contentRef}
        data-testid={contentTestId}
        className="max-h-[calc(100dvh-theme(spacing.10))] w-full overflow-y-auto overscroll-contain rounded-t-2xl bg-surface-elevated-base px-6 pt-2 pb-[max(env(safe-area-inset-bottom),16px)]"
        role="dialog"
        aria-modal="true"
        tabIndex={focusOnOpen ? -1 : undefined}
        onClick={(event) => event.stopPropagation()}
      >
        {nonDangerItems.map((item, index) => renderItem(item, index, nonDangerItems))}

        {dangerItems.length > 0 && nonDangerItems.length > 0 ? <Divider /> : null}

        {dangerItems.map((item, index) => renderItem(item, index, dangerItems, true))}
      </div>
    </div>,
    document.body,
  );
};

export default ActionSheet;
