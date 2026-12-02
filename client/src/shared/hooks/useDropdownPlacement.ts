import { type RefObject, useLayoutEffect, useState } from "react";

import { minimalMargin } from "@/shared/components/Popover/constants";
import { type Position, positions } from "@/shared/constants";

/** The space between a dropdown and the edge of the viewport, in pixels. */
export const DROPDOWN_VIEWPORT_PADDING = minimalMargin * 2;

interface DropdownPlacement {
  /** The popover position on the side of the trigger where the dropdown opens. */
  position: Position;
  /**
   * The height between the trigger and the edge of the viewport on that side,
   * less the padding, in pixels. It is less than zero when the trigger is
   * nearer to the edge than the padding.
   */
  availableHeight: number;
  /** The width of the trigger, in pixels. */
  triggerWidth: number;
}

/**
 * Selects the side of its trigger on which a dropdown opens. The dropdown
 * opens above the trigger if the trigger has more space above it than below
 * it. If not, or with `forceBelow`, the dropdown opens below the trigger.
 */
export const computeDropdownPlacement = (
  triggerRect: DOMRect,
  viewportHeight: number,
  forceBelow = false,
): DropdownPlacement => {
  const spaceAbove = triggerRect.top - DROPDOWN_VIEWPORT_PADDING;
  const spaceBelow = viewportHeight - triggerRect.bottom - DROPDOWN_VIEWPORT_PADDING;
  const opensAbove = !forceBelow && spaceAbove > spaceBelow;

  return {
    position: opensAbove ? positions["top right"] : positions["bottom right"],
    availableHeight: opensAbove ? spaceAbove : spaceBelow,
    triggerWidth: triggerRect.width,
  };
};

interface UseDropdownPlacementOptions {
  /** The hook measures only while the dropdown is open. */
  open: boolean;
  triggerRef: RefObject<HTMLElement | null>;
  /** Opens the dropdown below its trigger, also when it has more space above. */
  forceBelow?: boolean;
}

/**
 * The placement of an open dropdown in relation to its trigger. It is
 * `undefined` while the dropdown is closed.
 *
 * The hook measures before the first paint of the open dropdown. Thus the
 * popover does not show at its natural height for one frame. The hook
 * measures again when the window or the visual viewport changes its size.
 */
export const useDropdownPlacement = ({
  open,
  triggerRef,
  forceBelow = false,
}: UseDropdownPlacementOptions): DropdownPlacement | undefined => {
  const [placement, setPlacement] = useState<DropdownPlacement>();

  useLayoutEffect(() => {
    if (!open || !triggerRef.current) {
      // The next open must not start with the measurement of this open.
      setPlacement(undefined);
      return;
    }

    const updatePlacement = () => {
      if (!triggerRef.current) return;
      const next = computeDropdownPlacement(
        triggerRef.current.getBoundingClientRect(),
        window.visualViewport?.height ?? window.innerHeight,
        forceBelow,
      );
      setPlacement((previous) =>
        previous?.position === next.position &&
        previous.availableHeight === next.availableHeight &&
        previous.triggerWidth === next.triggerWidth
          ? previous
          : next,
      );
    };

    updatePlacement();

    window.addEventListener("resize", updatePlacement);
    window.visualViewport?.addEventListener("resize", updatePlacement);

    return () => {
      window.removeEventListener("resize", updatePlacement);
      window.visualViewport?.removeEventListener("resize", updatePlacement);
    };
  }, [open, triggerRef, forceBelow]);

  return placement;
};
