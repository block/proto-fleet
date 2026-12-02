import { fireEvent, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { useClickOutside } from "./useClickOutside";

const makeElement = (className?: string) => {
  const element = document.createElement("div");
  if (className) element.classList.add(className);
  document.body.appendChild(element);
  return element;
};

const pressOn = (target: Element) => fireEvent.mouseDown(target);

afterEach(() => {
  vi.restoreAllMocks();
  document.body.innerHTML = "";
});

describe.each(["independent", "layered"] as const)("useClickOutside in the %s mode", (mode) => {
  let inside: HTMLElement;
  let outside: HTMLElement;

  beforeEach(() => {
    inside = makeElement();
    outside = makeElement();
  });

  it("calls the callback for a press outside the element", () => {
    const onClickOutside = vi.fn();
    renderHook(() => useClickOutside({ ref: { current: inside }, onClickOutside, mode }));

    pressOn(outside);

    expect(onClickOutside).toHaveBeenCalledTimes(1);
  });

  it("calls the callback for a touch outside the element", () => {
    const onClickOutside = vi.fn();
    renderHook(() => useClickOutside({ ref: { current: inside }, onClickOutside, mode }));

    fireEvent.touchStart(outside);

    expect(onClickOutside).toHaveBeenCalledTimes(1);
  });

  it("does not call the callback for a press inside the element", () => {
    const onClickOutside = vi.fn();
    const child = inside.appendChild(document.createElement("span"));
    renderHook(() => useClickOutside({ ref: { current: inside }, onClickOutside, mode }));

    pressOn(inside);
    pressOn(child);

    expect(onClickOutside).not.toHaveBeenCalled();
  });

  it("does not call the callback for a press on an ignored element or inside it", () => {
    const onClickOutside = vi.fn();
    const ignored = makeElement("popover-content");
    const ignoredChild = ignored.appendChild(document.createElement("span"));
    renderHook(() =>
      useClickOutside({ ref: { current: inside }, onClickOutside, ignoreSelectors: [".popover-content"], mode }),
    );

    pressOn(ignored);
    pressOn(ignoredChild);

    expect(onClickOutside).not.toHaveBeenCalled();
  });

  it("does not call the callback for a press that shouldIgnore accepts", () => {
    const onClickOutside = vi.fn();
    renderHook(() =>
      useClickOutside({
        ref: { current: inside },
        onClickOutside,
        shouldIgnore: (event) => event.target === outside,
        mode,
      }),
    );

    pressOn(outside);

    expect(onClickOutside).not.toHaveBeenCalled();
  });

  it("does not listen while it is not enabled", () => {
    const onClickOutside = vi.fn();
    const { rerender } = renderHook(
      ({ enabled }) => useClickOutside({ ref: { current: inside }, onClickOutside, enabled, mode }),
      { initialProps: { enabled: false } },
    );

    pressOn(outside);
    expect(onClickOutside).not.toHaveBeenCalled();

    rerender({ enabled: true });
    pressOn(outside);
    expect(onClickOutside).toHaveBeenCalledTimes(1);

    rerender({ enabled: false });
    pressOn(outside);
    expect(onClickOutside).toHaveBeenCalledTimes(1);
  });

  it("does not listen while it has no callback", () => {
    const onClickOutside = vi.fn();
    const { rerender } = renderHook(
      ({ callback }: { callback: (() => void) | undefined }) =>
        useClickOutside({ ref: { current: inside }, onClickOutside: callback, mode }),
      { initialProps: { callback: undefined as (() => void) | undefined } },
    );

    pressOn(outside);
    expect(onClickOutside).not.toHaveBeenCalled();

    rerender({ callback: onClickOutside });
    pressOn(outside);
    expect(onClickOutside).toHaveBeenCalledTimes(1);
  });

  it("calls the callback of the last render", () => {
    const first = vi.fn();
    const second = vi.fn();
    const { rerender } = renderHook(
      ({ callback }) => useClickOutside({ ref: { current: inside }, onClickOutside: callback, mode }),
      { initialProps: { callback: first } },
    );

    rerender({ callback: second });
    pressOn(outside);

    expect(first).not.toHaveBeenCalled();
    expect(second).toHaveBeenCalledTimes(1);
  });

  it("does not call the callback after the component unmounts", () => {
    const onClickOutside = vi.fn();
    const { unmount } = renderHook(() => useClickOutside({ ref: { current: inside }, onClickOutside, mode }));

    unmount();
    pressOn(outside);

    expect(onClickOutside).not.toHaveBeenCalled();
  });
});

describe("useClickOutside in the independent mode", () => {
  it("only registers outside-click listeners while enabled", () => {
    const inside = makeElement();
    const outside = makeElement();
    const onClickOutside = vi.fn();
    const addEventListener = vi.spyOn(document, "addEventListener");
    const removeEventListener = vi.spyOn(document, "removeEventListener");
    const { rerender } = renderHook(
      ({ enabled }) => useClickOutside({ ref: { current: inside }, onClickOutside, enabled }),
      { initialProps: { enabled: false } },
    );

    expect(addEventListener).not.toHaveBeenCalledWith("mousedown", expect.any(Function));
    expect(addEventListener).not.toHaveBeenCalledWith("touchstart", expect.any(Function));
    fireEvent.mouseDown(outside);
    expect(onClickOutside).not.toHaveBeenCalled();

    rerender({ enabled: true });
    expect(addEventListener).toHaveBeenCalledWith("mousedown", expect.any(Function));
    expect(addEventListener).toHaveBeenCalledWith("touchstart", expect.any(Function));
    fireEvent.mouseDown(outside);
    expect(onClickOutside).toHaveBeenCalledTimes(1);

    rerender({ enabled: false });
    expect(removeEventListener).toHaveBeenCalledWith("mousedown", expect.any(Function));
    expect(removeEventListener).toHaveBeenCalledWith("touchstart", expect.any(Function));
    fireEvent.mouseDown(outside);
    expect(onClickOutside).toHaveBeenCalledTimes(1);
  });

  it("is the default mode, and each instance examines each press", () => {
    const outside = makeElement();
    const parent = makeElement();
    const child = makeElement();
    const parentCallback = vi.fn();
    const childCallback = vi.fn();
    renderHook(() => useClickOutside({ ref: { current: parent }, onClickOutside: parentCallback }));
    renderHook(() => useClickOutside({ ref: { current: child }, onClickOutside: childCallback }));

    pressOn(outside);
    expect(parentCallback).toHaveBeenCalledTimes(1);
    expect(childCallback).toHaveBeenCalledTimes(1);

    pressOn(child);
    expect(parentCallback).toHaveBeenCalledTimes(2);
    expect(childCallback).toHaveBeenCalledTimes(1);
  });
});

describe("useClickOutside in the layered mode", () => {
  let outsideEl: HTMLElement;
  let parentEl: HTMLElement;
  let childEl: HTMLElement;
  const layer = (element: HTMLElement, onClickOutside: (() => void) | undefined) =>
    renderHook(() => useClickOutside({ ref: { current: element }, onClickOutside, mode: "layered" }));

  beforeEach(() => {
    outsideEl = makeElement();
    parentEl = makeElement();
    childEl = makeElement();
  });

  it("parent does not dismiss when the click is inside a child layer", () => {
    const parentDismiss = vi.fn();
    const childDismiss = vi.fn();
    layer(parentEl, parentDismiss);
    layer(childEl, childDismiss);

    pressOn(childEl);

    expect(parentDismiss).not.toHaveBeenCalled();
    expect(childDismiss).not.toHaveBeenCalled();
  });

  it("click outside child but inside parent dismisses only the child", () => {
    const parentDismiss = vi.fn();
    const childDismiss = vi.fn();
    layer(parentEl, parentDismiss);
    layer(childEl, childDismiss);

    pressOn(parentEl);

    expect(childDismiss).toHaveBeenCalledTimes(1);
    expect(parentDismiss).not.toHaveBeenCalled();
  });

  it("click outside both layers dismisses only the topmost", () => {
    const parentDismiss = vi.fn();
    const childDismiss = vi.fn();
    layer(parentEl, parentDismiss);
    layer(childEl, childDismiss);

    pressOn(outsideEl);

    expect(childDismiss).toHaveBeenCalledTimes(1);
    expect(parentDismiss).not.toHaveBeenCalled();
  });

  it("does not register when the callback is undefined", () => {
    const parentDismiss = vi.fn();
    layer(parentEl, parentDismiss);
    layer(childEl, undefined);

    pressOn(childEl);

    expect(parentDismiss).toHaveBeenCalledTimes(1);
  });

  it("gives a press that the top layer ignores to the layer below it", () => {
    const parentDismiss = vi.fn();
    const childDismiss = vi.fn();
    layer(parentEl, parentDismiss);
    renderHook(() =>
      useClickOutside({
        ref: { current: childEl },
        onClickOutside: childDismiss,
        shouldIgnore: () => true,
        mode: "layered",
      }),
    );

    pressOn(outsideEl);

    expect(childDismiss).not.toHaveBeenCalled();
    expect(parentDismiss).toHaveBeenCalledTimes(1);
  });

  it("makes the layer below the top layer again after the top layer unmounts", () => {
    const parentDismiss = vi.fn();
    const childDismiss = vi.fn();
    layer(parentEl, parentDismiss);
    const { unmount } = layer(childEl, childDismiss);

    unmount();
    pressOn(outsideEl);

    expect(childDismiss).not.toHaveBeenCalled();
    expect(parentDismiss).toHaveBeenCalledTimes(1);
  });

  it("does not put an instance of the independent mode in the stack", () => {
    const layerDismiss = vi.fn();
    const independent = vi.fn();
    layer(parentEl, layerDismiss);
    renderHook(() => useClickOutside({ ref: { current: childEl }, onClickOutside: independent }));

    pressOn(outsideEl);

    expect(layerDismiss).toHaveBeenCalledTimes(1);
    expect(independent).toHaveBeenCalledTimes(1);
  });
});
