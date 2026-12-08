import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import WeekdaySelect from "./WeekdaySelect";
import { DayOfWeek } from "@/protoFleet/api/generated/schedule/v1/schedule_pb";

const VIEWPORT_HEIGHT = 800;
// The padding between the dropdown and the edge of the viewport.
const PADDING = 16;

const setTriggerRect = (rect: DOMRect) =>
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(rect);
const setViewportHeight = (height: number) =>
  Object.defineProperty(window, "innerHeight", { configurable: true, writable: true, value: height });

const open = (value: DayOfWeek[] = [], onChange = vi.fn()) => {
  render(<WeekdaySelect id="days" value={value} onChange={onChange} />);
  fireEvent.click(screen.getByRole("button", { name: "Days" }));
  return { listbox: screen.getByRole("listbox", { name: "Days options" }), onChange };
};

// The popover has a different animation for each side.
const popoverSide = () => {
  if (document.querySelector(".animate-slide-up-popover")) return "opens above";
  if (document.querySelector(".animate-slide-down-popover")) return "opens below";
  return "not positioned";
};

describe("WeekdaySelect", () => {
  beforeEach(() => {
    setViewportHeight(VIEWPORT_HEIGHT);
  });
  afterEach(() => {
    vi.restoreAllMocks();
    setViewportHeight(768);
  });

  it("opens above a trigger that has more space above it", () => {
    setTriggerRect(new DOMRect(20, 700, 240, 40));
    const { listbox } = open();

    expect(popoverSide()).toBe("opens above");
    expect(listbox.style.maxHeight).toBe(`${700 - PADDING}px`);
    expect(listbox.style.minWidth).toBe("240px");
  });

  it("opens below a trigger that has more space below it", () => {
    setTriggerRect(new DOMRect(20, 20, 240, 40));
    const { listbox } = open();

    expect(popoverSide()).toBe("opens below");
    expect(listbox.style.maxHeight).toBe(`${VIEWPORT_HEIGHT - 60 - PADDING}px`);
  });

  it("calculates the height again when the window changes its size", () => {
    setTriggerRect(new DOMRect(20, 20, 240, 40));
    const { listbox } = open();

    act(() => {
      setViewportHeight(600);
      fireEvent(window, new Event("resize"));
    });

    expect(listbox.style.maxHeight).toBe(`${600 - 60 - PADDING}px`);
  });

  it("adds a day in the order of the week, and removes a selected day", () => {
    setTriggerRect(new DOMRect(20, 20, 240, 40));
    const { onChange } = open([DayOfWeek.WEDNESDAY]);

    fireEvent.click(screen.getByRole("option", { name: "Monday" }));
    expect(onChange).toHaveBeenLastCalledWith([DayOfWeek.MONDAY, DayOfWeek.WEDNESDAY]);

    fireEvent.click(screen.getByRole("option", { name: "Wednesday" }));
    expect(onChange).toHaveBeenLastCalledWith([]);
  });
});
