import { useEffect } from "react";

const CONTROL_SELECTOR = "button, input, select, textarea, a[href], [tabindex]";

// The controls of the container that the Tab key can reach, in document order.
const getControls = (container: HTMLElement) =>
  [...container.querySelectorAll<HTMLElement>(CONTROL_SELECTOR)].filter(
    (element) => !element.matches(':disabled, [tabindex="-1"]') && element.getClientRects().length > 0,
  );

interface UseFocusTrapOptions {
  /** When false, the hook does nothing. */
  enabled: boolean;
  /**
   * Returns the element that holds the focus. The element must have
   * `role="dialog"`, and it must be able to get the focus (`tabIndex={-1}`).
   * The hook calls this function when the trap starts. Memoize it: a new
   * function starts the trap again.
   */
  getContainer: () => HTMLElement | null;
  /**
   * The element that gets the focus when the trap starts: the first control
   * of the container, or the container.
   * @default "firstControl"
   */
  initialFocus?: "firstControl" | "container";
  /**
   * What the trap does while the container has no control. When true, the
   * container gets the focus at the start, and the Tab key keeps the focus
   * on it. When false, the trap does not move the focus, and it does not
   * handle the Tab key.
   * @default false
   */
  holdFocusWhenEmpty?: boolean;
  /**
   * When the trap ends, the focus returns to the element that had it before
   * the trap started.
   *
   * - `"ifFocusInside"`: only if the focus is in the container or on the
   *   document body. A layer that opened later can have the focus, and the
   *   focus then stays there.
   * - `"always"`: in each case.
   */
  restoreFocus: "ifFocusInside" | "always";
}

/**
 * Keeps the keyboard focus in a dialog while the dialog is open.
 *
 * - When the trap starts, the focus moves into the container.
 * - The Tab key and Shift+Tab go from the last control to the first one and
 *   back. They do not leave the container.
 * - Only the last dialog in the document handles the Tab key. Thus a dialog
 *   that a later dialog covers does not take the focus back.
 * - When the trap ends, the focus returns to the element that had it before.
 */
export const useFocusTrap = ({
  enabled,
  getContainer,
  initialFocus = "firstControl",
  holdFocusWhenEmpty = false,
  restoreFocus,
}: UseFocusTrapOptions) => {
  useEffect(() => {
    if (!enabled) return;
    const container = getContainer();
    if (!container) return;
    const previous = document.activeElement;

    const fallback = holdFocusWhenEmpty ? container : undefined;
    const first = initialFocus === "container" ? container : (getControls(container)[0] ?? fallback);
    first?.focus({ preventScroll: true });

    const trapFocus = (event: KeyboardEvent) => {
      if (event.key !== "Tab" || [...document.querySelectorAll('[role="dialog"]')].slice(-1)[0] !== container) return;
      const controls = getControls(container);
      if (controls.length === 0) {
        if (holdFocusWhenEmpty) {
          event.preventDefault();
          container.focus({ preventScroll: true });
        }
        return;
      }
      const index = controls.findIndex((element) => element === document.activeElement);
      if (index < 0 || (event.shiftKey && index === 0) || (!event.shiftKey && index === controls.length - 1)) {
        event.preventDefault();
        controls[event.shiftKey ? controls.length - 1 : 0].focus();
      }
    };
    document.addEventListener("keydown", trapFocus);

    return () => {
      document.removeEventListener("keydown", trapFocus);
      if (!(previous instanceof HTMLElement) || !previous.isConnected) return;
      // A replacement dialog may already have focused its first input. Preserve
      // that focus when handing off instead of returning to the original opener.
      const focusIsInside = document.activeElement === document.body || container.contains(document.activeElement);
      if (restoreFocus === "always" || focusIsInside) {
        previous.focus({ preventScroll: true });
      }
    };
  }, [enabled, getContainer, initialFocus, holdFocusWhenEmpty, restoreFocus]);
};
