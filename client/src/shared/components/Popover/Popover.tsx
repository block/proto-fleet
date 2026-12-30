import { useContext } from "react";
import clsx from "clsx";
import { createPortal } from "react-dom";

import "./style.css";

import { minimalMargin, popoverSizes } from "./constants";
import { PopoverLayerContext } from "./PopoverLayerContext";
import { usePopover } from "./usePopover";
import { groupVariants } from "@/shared/components/ButtonGroup";
import PopoverContent from "@/shared/components/Popover/PopoverContent";
import { PopoverContentProps } from "@/shared/components/Popover/types";
import usePopoverPosition from "@/shared/components/Popover/usePopoverPosition";
import { Position } from "@/shared/constants";
import { useWindowDimensions } from "@/shared/hooks/useWindowDimensions";

type PopoverProps = PopoverContentProps & {
  position?: Position;
  offset?: number;
  xOffset?: number;
  yOffset?: number;
  /**
   * Anchor the popover to the trigger's position at the moment of mount and stop
   * tracking it afterwards. Renders portal-fixed so layout shifts (e.g. chips inserted
   * before the trigger button) don't drag the popover sideways while it's open.
   */
  freezePosition?: boolean;
  /**
   * Suppress the viewport-overflow-driven position flip. Use when the caller
   * is responsible for choosing the popover's position (e.g. Select picking
   * bottom/top based on forceBelow + available space) and a flip would
   * override that decision.
   */
  disableAutoFlip?: boolean;
  /**
   * Cap the popover's height to the visible viewport (either portal mode) so a
   * menu taller than the screen scrolls internally instead of overflowing the
   * tappable area. Tracks `visualViewport`, so it holds under pinch-zoom and
   * mobile browser-chrome collapse where a CSS `100vh` cap would not. The inner
   * content surface scrolls its own overflow, so callers don't add `overflow-y-auto`.
   */
  constrainHeightToViewport?: boolean;
};

/**
 * Popover component to display a popover with optional title, subtitle, and buttons.
 * The popover is positioned relative to a trigger element and will adjust its position to avoid overflow.
 * To supply a trigger element, use the `usePopover` hook together with `PopoverProvider`.
 *
 * The render mode of the provider sets where the popover renders. `inline` (the default) renders
 * the popover in place, so the caller puts it inside the trigger element. `portal-fixed` and
 * `portal-scrolling` render it into `document.body`. `portal-scrolling` follows the trigger with
 * scroll listeners. `freezePosition` forces `portal-fixed`. On phones, the popover renders as a
 * bottom sheet in `document.body`.
 *
 * @param {Object} props - The properties object.
 * @param {keyof typeof groupVariants} [props.buttonGroupVariant=groupVariants.fill] - The variant of the button group.
 * @param {ButtonProps[]} [props.buttons] - The buttons to display in the popover.
 * @param {ReactNode} [props.children] - The content to display inside the popover.
 * @param {string} [props.className] - Additional class names to apply to the popover.
 * @param {Position} [props.position] - The position of the popover relative to the trigger element.
 * @param {number} [props.offset=minimalMargin] - The offset of the popover from the trigger element.
 * @param {number} [props.xOffset=0] - Additional horizontal offset in pixels (positive moves right, negative moves left).
 * @param {number} [props.yOffset=0] - Additional vertical offset in pixels (positive moves down, negative moves up).
 * @param {keyof typeof popoverSizes} [props.size=popoverSizes.normal] - The size of the popover.
 * @param {string} [props.subtitle] - The subtitle of the popover.
 * @param {string} [props.testId] - The test ID for the popover.
 * @param {string} [props.title] - The title of the popover.
 * @param {string} [props.titleSize="text-heading-200"] - The size of the title text.
 * @returns {JSX.Element} The rendered popover component.
 */
const Popover = ({
  buttonGroupVariant = groupVariants.fill,
  buttons,
  children,
  className,
  position,
  offset = minimalMargin,
  xOffset = 0,
  yOffset = 0,
  size = popoverSizes.normal,
  subtitle,
  testId,
  title,
  titleSize = "text-heading-200",
  closePopover,
  focusOnOpen,
  closeIgnoreSelectors = [],
  closeShouldIgnore,
  freezePosition = false,
  disableAutoFlip = false,
  constrainHeightToViewport = false,
}: PopoverProps) => {
  const { triggerRef, renderMode: contextRenderMode } = usePopover();
  const { isPhone } = useWindowDimensions();
  const zIndex = useContext(PopoverLayerContext);
  const canDismissPopover = typeof closePopover === "function";
  // Frozen popovers must be portal'd to body so they're positioned relative to the
  // viewport rather than the trigger element's absolute container (which moves with it).
  const renderMode = freezePosition ? "portal-fixed" : contextRenderMode;
  const { popoverAnimation, popoverStyle, popoverRef } = usePopoverPosition(
    triggerRef,
    offset ?? minimalMargin,
    xOffset,
    yOffset,
    renderMode,
    position,
    freezePosition,
    disableAutoFlip,
    constrainHeightToViewport,
  );

  const content = (contentClassName?: string, contentTestId?: string) => (
    <PopoverContent
      buttonGroupVariant={buttonGroupVariant}
      buttons={buttons}
      children={children}
      className={clsx(className, contentClassName)}
      size={size}
      subtitle={subtitle}
      title={title}
      titleSize={titleSize}
      closePopover={closePopover}
      focusOnOpen={focusOnOpen}
      closeIgnoreSelectors={closeIgnoreSelectors}
      closeShouldIgnore={closeShouldIgnore}
      isPositioned={isPhone || popoverStyle.visibility === "visible"}
      testId={contentTestId}
    />
  );

  if (isPhone) {
    return createPortal(
      <div
        className="fixed inset-0 z-60 flex items-end bg-grayscale-gray-20 dark:bg-black/60"
        data-testid={testId ? `${testId}-sheet` : "popover-sheet"}
        onMouseDown={canDismissPopover ? (event) => event.stopPropagation() : undefined}
        onTouchStart={canDismissPopover ? (event) => event.stopPropagation() : undefined}
        onClick={closePopover}
      >
        <div
          className="w-full rounded-t-2xl bg-surface-elevated-base px-0 pt-2 pb-[max(env(safe-area-inset-bottom),16px)]"
          onMouseDown={(event) => event.stopPropagation()}
          onTouchStart={(event) => event.stopPropagation()}
          onClick={(event) => event.stopPropagation()}
        >
          {content(
            "!max-h-[calc(100dvh-theme(spacing.10))] !w-full overflow-y-auto overscroll-contain !rounded-t-2xl !rounded-b-none !bg-surface-elevated-base !p-6 !shadow-none !backdrop-blur-none",
            testId,
          )}
        </div>
      </div>,
      document.body,
    );
  }

  const popoverElement = (
    <div
      ref={popoverRef}
      className={clsx(
        "rounded-3xl backdrop-blur-[7px]",
        renderMode === "portal-fixed" ? "fixed" : "absolute",
        popoverAnimation,
      )}
      style={{ ...popoverStyle, zIndex }}
      data-testid={testId}
    >
      {/*
       * When capping height to the viewport, scroll on the inner PopoverContent — the
       * element that already carries the surface (bg, radius, shadow-200) — exactly like
       * BulkActionsPopover does. Scrolling the outer wrapper instead put the scrollbar in
       * the gap between two stacked surfaces and clipped the inner shadow. `max-h-[inherit]`
       * picks up the JS-computed viewport cap that `usePopoverPosition` writes to the
       * wrapper's `maxHeight`, so the surface itself scrolls and its shadow stays intact.
       */}
      {content(constrainHeightToViewport ? "max-h-[inherit] overflow-y-auto overscroll-contain" : undefined)}
    </div>
  );

  if (renderMode === "inline") {
    return popoverElement;
  }
  return createPortal(popoverElement, document.body);
};

export default Popover;
