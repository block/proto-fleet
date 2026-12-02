import { type RefObject, useEffect, useRef } from "react";

type PressEvent = MouseEvent | TouchEvent;

/**
 * How the hook instances that are mounted at the same time examine a press.
 *
 * - `"independent"`: each instance examines each press. Thus one press can
 *   call the callback of more than one instance.
 * - `"layered"`: the instances are a stack in mount order, and only the top
 *   instance can call its callback. Use this mode for overlays that can nest.
 *   One press then closes only the top overlay, also when a portal renders
 *   the overlays apart from each other.
 */
type ClickOutsideMode = "independent" | "layered";

interface ClickOutsideProps {
  ref: RefObject<HTMLElement | null>;
  /** Called for a press outside `ref`. With `undefined`, the hook does not listen. */
  onClickOutside: (() => void) | undefined;
  /** A press on an element that matches one of these selectors, or inside it, is not outside. */
  ignoreSelectors?: string[];
  /**
   * Returns true for a press that this instance does not examine. In the
   * `"layered"` mode, the instance below it in the stack then examines the
   * press.
   */
  shouldIgnore?: (event: PressEvent) => boolean;
  /**
   * Closed layers can opt out instead of keeping document listeners mounted.
   * @default true
   */
  enabled?: boolean;
  /** @default "independent" */
  mode?: ClickOutsideMode;
}

const targetMatchesSelectors = (target: EventTarget | null, selectors: string[]): boolean => {
  if (!(target instanceof Element)) return false;
  return selectors.some((selector) => target.matches(selector) || target.closest(selector) !== null);
};

type IndependentProps = Omit<ClickOutsideProps, "mode">;

const useIndependentClickOutside = ({
  ref,
  onClickOutside,
  ignoreSelectors = [],
  shouldIgnore,
  enabled = true,
}: IndependentProps) => {
  useEffect(() => {
    if (!enabled || !onClickOutside) return;

    function handleClickOutside(event: PressEvent) {
      if (shouldIgnore && shouldIgnore(event)) {
        return;
      }

      const isInside = event.target instanceof Node && ref.current && ref.current.contains(event.target);
      const isInsideIgnored = targetMatchesSelectors(event.target, ignoreSelectors);

      // Only call onClickOutside if the click is outside all monitored elements
      if (!isInside && !isInsideIgnored) {
        onClickOutside?.();
      }
    }

    document.addEventListener("mousedown", handleClickOutside);
    document.addEventListener("touchstart", handleClickOutside);
    return () => {
      document.removeEventListener("mousedown", handleClickOutside);
      document.removeEventListener("touchstart", handleClickOutside);
    };
  }, [enabled, onClickOutside, ref, ignoreSelectors, shouldIgnore]);
};

interface Frame {
  ref: RefObject<HTMLElement | null>;
  onClickOutside: () => void;
  ignoreSelectors: string[];
  shouldIgnore?: (event: PressEvent) => boolean;
}

type FrameRef = RefObject<Frame | undefined>;

const stack: FrameRef[] = [];
let stackListenerInstalled = false;

const handleStackPress = (event: PressEvent) => {
  const target = event.target;
  const targetNode = target instanceof Node ? target : null;

  for (let i = stack.length - 1; i >= 0; i--) {
    const frame = stack[i].current;
    if (!frame) continue;
    if (frame.shouldIgnore?.(event)) continue;

    const el = frame.ref.current;
    if (el && targetNode && el.contains(targetNode)) return;

    if (targetMatchesSelectors(target, frame.ignoreSelectors)) return;

    frame.onClickOutside();
    return;
  }
};

const ensureStackListener = () => {
  if (stackListenerInstalled) return;
  document.addEventListener("mousedown", handleStackPress);
  document.addEventListener("touchstart", handleStackPress);
  stackListenerInstalled = true;
};

type LayeredProps = Omit<ClickOutsideProps, "mode" | "enabled">;

// Active layers push a frame onto a shared stack, and one press examines the
// frames from the top. This mirrors the Escape stack of `useEscapeDismiss`.
const useLayeredClickOutside = ({ ref, onClickOutside, ignoreSelectors = [], shouldIgnore }: LayeredProps) => {
  const frameRef = useRef<Frame | undefined>(undefined);
  useEffect(() => {
    frameRef.current = onClickOutside ? { ref, onClickOutside, ignoreSelectors, shouldIgnore } : undefined;
  });

  const registered = onClickOutside !== undefined;

  useEffect(() => {
    if (!registered) return;
    ensureStackListener();
    stack.push(frameRef);
    return () => {
      const idx = stack.lastIndexOf(frameRef);
      if (idx !== -1) stack.splice(idx, 1);
    };
  }, [registered]);
};

/**
 * Calls `onClickOutside` when the user presses a mouse button or touches the
 * screen outside `ref`. `mode` selects how the instances that are mounted at
 * the same time work together.
 */
const useClickOutside = ({ enabled = true, mode = "independent", onClickOutside, ...options }: ClickOutsideProps) => {
  useIndependentClickOutside({ ...options, onClickOutside, enabled: enabled && mode === "independent" });
  useLayeredClickOutside({ ...options, onClickOutside: enabled && mode === "layered" ? onClickOutside : undefined });
};

export { useClickOutside };
