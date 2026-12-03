import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { computeDropdownPlacement, DROPDOWN_VIEWPORT_PADDING, useDropdownPlacement } from "./useDropdownPlacement";
import { positions } from "@/shared/constants";

const VIEWPORT_HEIGHT = 800;
const rectAt = (top: number, height = 40, width = 240) => new DOMRect(20, top, width, height);

describe("computeDropdownPlacement", () => {
  it("opens above a trigger that has more space above it", () => {
    expect(computeDropdownPlacement(rectAt(700), VIEWPORT_HEIGHT)).toEqual({
      position: positions["top right"],
      availableHeight: 700 - DROPDOWN_VIEWPORT_PADDING,
      triggerWidth: 240,
    });
  });

  it("opens below a trigger that has more space below it", () => {
    expect(computeDropdownPlacement(rectAt(20), VIEWPORT_HEIGHT)).toEqual({
      position: positions["bottom right"],
      availableHeight: VIEWPORT_HEIGHT - 60 - DROPDOWN_VIEWPORT_PADDING,
      triggerWidth: 240,
    });
  });

  it("opens below a trigger that has the same space on the two sides", () => {
    expect(computeDropdownPlacement(rectAt(380), VIEWPORT_HEIGHT).position).toBe(positions["bottom right"]);
  });

  it("opens below with forceBelow, and gives the space below", () => {
    expect(computeDropdownPlacement(rectAt(700), VIEWPORT_HEIGHT, true)).toMatchObject({
      position: positions["bottom right"],
      availableHeight: VIEWPORT_HEIGHT - 740 - DROPDOWN_VIEWPORT_PADDING,
    });
  });

  it("gives a height below zero for a trigger that is nearer to the edge than the padding", () => {
    expect(computeDropdownPlacement(rectAt(10), 60).availableHeight).toBeLessThan(0);
  });
});

describe("useDropdownPlacement", () => {
  const trigger = document.createElement("button");
  const triggerRef = { current: trigger as HTMLElement | null };
  const setTriggerTop = (top: number) => vi.spyOn(trigger, "getBoundingClientRect").mockReturnValue(rectAt(top));
  const setViewportHeight = (height: number) =>
    Object.defineProperty(window, "innerHeight", { configurable: true, writable: true, value: height });

  beforeEach(() => {
    setViewportHeight(VIEWPORT_HEIGHT);
    setTriggerTop(20);
  });
  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    setViewportHeight(768);
  });

  it("returns no placement while the dropdown is closed", () => {
    const { result } = renderHook(() => useDropdownPlacement({ open: false, triggerRef }));
    expect(result.current).toBeUndefined();
  });

  it("measures the trigger when the dropdown opens", () => {
    const { result } = renderHook(() => useDropdownPlacement({ open: true, triggerRef }));
    expect(result.current).toEqual(computeDropdownPlacement(rectAt(20), VIEWPORT_HEIGHT));
  });

  it("removes the placement when the dropdown closes, and measures again at the next open", () => {
    const { result, rerender } = renderHook(({ open }) => useDropdownPlacement({ open, triggerRef }), {
      initialProps: { open: true },
    });
    rerender({ open: false });
    expect(result.current).toBeUndefined();

    setTriggerTop(700);
    rerender({ open: true });
    expect(result.current?.position).toBe(positions["top right"]);
  });

  it("measures again when the window changes its size", () => {
    const { result } = renderHook(() => useDropdownPlacement({ open: true, triggerRef }));
    act(() => {
      setViewportHeight(600);
      window.dispatchEvent(new Event("resize"));
    });
    expect(result.current?.availableHeight).toBe(600 - 60 - DROPDOWN_VIEWPORT_PADDING);
  });

  it("uses the height of the visual viewport, and measures again when it changes its size", () => {
    const visualViewport = Object.assign(new EventTarget(), { height: 500 });
    vi.stubGlobal("visualViewport", visualViewport);
    const { result } = renderHook(() => useDropdownPlacement({ open: true, triggerRef }));
    expect(result.current?.availableHeight).toBe(500 - 60 - DROPDOWN_VIEWPORT_PADDING);

    act(() => {
      visualViewport.height = 400;
      visualViewport.dispatchEvent(new Event("resize"));
    });
    expect(result.current?.availableHeight).toBe(400 - 60 - DROPDOWN_VIEWPORT_PADDING);
  });

  it("keeps the same placement object when a new measurement has the same values", () => {
    const { result } = renderHook(() => useDropdownPlacement({ open: true, triggerRef }));
    const first = result.current;
    act(() => {
      window.dispatchEvent(new Event("resize"));
    });
    expect(result.current).toBe(first);
  });

  it("opens below with forceBelow", () => {
    setTriggerTop(700);
    const { result } = renderHook(() => useDropdownPlacement({ open: true, triggerRef, forceBelow: true }));
    expect(result.current?.position).toBe(positions["bottom right"]);
  });

  it("does not measure after the dropdown closes or the component unmounts", () => {
    const measure = setTriggerTop(20);
    const { rerender, unmount } = renderHook(({ open }) => useDropdownPlacement({ open, triggerRef }), {
      initialProps: { open: true },
    });
    rerender({ open: false });
    measure.mockClear();
    act(() => {
      window.dispatchEvent(new Event("resize"));
    });
    expect(measure).not.toHaveBeenCalled();

    rerender({ open: true });
    unmount();
    measure.mockClear();
    window.dispatchEvent(new Event("resize"));
    expect(measure).not.toHaveBeenCalled();
  });
});
