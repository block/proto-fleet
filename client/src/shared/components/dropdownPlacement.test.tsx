import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import DropdownFilter from "@/shared/components/List/Filters/DropdownFilter";
import FilterChip from "@/shared/components/List/Filters/FilterChip";
import NestedDropdownFilter from "@/shared/components/List/Filters/NestedDropdownFilter";
import Select from "@/shared/components/Select";

// The dropdowns of the shared components open on the side of their trigger
// that has more space, and they limit their height to that space. These tests
// pin the side and the height for each component.

const VIEWPORT_HEIGHT = 800;
// The padding between a dropdown and the edge of the viewport.
const PADDING = 16;
// The height of the parts of a filter popover that do not scroll.
const CHROME = 56;
const CHROME_WITH_BUTTONS = 120;

const NEAR_BOTTOM = new DOMRect(20, 700, 240, 40);
const NEAR_TOP = new DOMRect(20, 20, 240, 40);
const spaceAbove = (rect: DOMRect) => rect.top - PADDING;
const spaceBelow = (rect: DOMRect, viewportHeight = VIEWPORT_HEIGHT) => viewportHeight - rect.bottom - PADDING;

const setTriggerRect = (rect: DOMRect) =>
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(rect);

const setViewportHeight = (height: number) =>
  Object.defineProperty(window, "innerHeight", { configurable: true, writable: true, value: height });

const resizeViewport = (height: number) =>
  act(() => {
    setViewportHeight(height);
    fireEvent(window, new Event("resize"));
  });

const filterOptions = [
  { id: "name", label: "Name" },
  { id: "status", label: "Status" },
];

interface Dropdown {
  name: string;
  /** The height that the dropdown subtracts from the space, and if it floors the result. */
  chrome: number;
  open: () => void;
  /** The element that has the height limit. */
  limited: () => HTMLElement;
}

const scrollArea = (testId: string) => screen.getByTestId(testId).querySelector<HTMLElement>(".overflow-y-auto")!;

const dropdowns: Dropdown[] = [
  {
    name: "Select",
    chrome: 0,
    open: () => {
      render(
        <Select id="board" label="Board" value="" options={[{ value: "a", label: "Board A" }]} onChange={vi.fn()} />,
      );
      fireEvent.click(screen.getByRole("button", { name: "Board" }));
    },
    limited: () => document.getElementById("board-options")!.parentElement!,
  },
  {
    name: "DropdownFilter",
    chrome: CHROME,
    open: () => {
      render(<DropdownFilter title="Sort" options={filterOptions} selectedOptions={[]} onSelect={vi.fn()} />);
      fireEvent.click(screen.getByTestId("filter-dropdown-Sort"));
    },
    limited: () => scrollArea("dropdown-filter-popover"),
  },
  {
    name: "DropdownFilter with buttons",
    chrome: CHROME_WITH_BUTTONS,
    open: () => {
      render(
        <DropdownFilter title="Sort" options={filterOptions} selectedOptions={[]} onSelect={vi.fn()} withButtons />,
      );
      fireEvent.click(screen.getByTestId("filter-dropdown-Sort"));
    },
    limited: () => scrollArea("dropdown-filter-popover"),
  },
  {
    name: "FilterChip",
    chrome: CHROME,
    open: () => {
      render(
        <FilterChip
          filterValue="status"
          title="Status"
          options={filterOptions}
          selectedIds={["name"]}
          onChange={vi.fn()}
          onClear={vi.fn()}
        />,
      );
      fireEvent.click(screen.getByTestId("active-filter-status-edit"));
    },
    limited: () => scrollArea("dropdown-filter-popover"),
  },
  {
    name: "NestedDropdownFilter",
    chrome: CHROME_WITH_BUTTONS,
    open: () => {
      render(
        <NestedDropdownFilter
          label="Filters"
          categories={[
            { kind: "checkbox", key: "status", label: "Status", options: filterOptions, selectedValues: [] },
          ]}
          onCheckboxChange={vi.fn()}
          onRequestEdit={vi.fn()}
          onClearAll={vi.fn()}
        />,
      );
      fireEvent.click(screen.getByTestId("nested-dropdown-filter"));
    },
    limited: () => scrollArea("nested-dropdown-filter-popover"),
  },
];

// The popover has a different animation for each side.
const popoverSide = () => {
  if (document.querySelector(".animate-slide-up-popover")) return "opens above";
  if (document.querySelector(".animate-slide-down-popover")) return "opens below";
  return "not positioned";
};

describe.each(dropdowns)("placement of the $name dropdown", ({ chrome, open, limited }) => {
  beforeEach(() => {
    setViewportHeight(VIEWPORT_HEIGHT);
  });
  afterEach(() => {
    vi.restoreAllMocks();
    setViewportHeight(768);
  });

  it("opens above a trigger that has more space above it", () => {
    setTriggerRect(NEAR_BOTTOM);
    open();
    expect(popoverSide()).toBe("opens above");
    expect(limited().style.maxHeight).toBe(`${spaceAbove(NEAR_BOTTOM) - chrome}px`);
  });

  it("opens below a trigger that has more space below it", () => {
    setTriggerRect(NEAR_TOP);
    open();
    expect(popoverSide()).toBe("opens below");
    expect(limited().style.maxHeight).toBe(`${spaceBelow(NEAR_TOP) - chrome}px`);
  });

  it("calculates the height again when the window changes its size", () => {
    setTriggerRect(NEAR_TOP);
    open();
    resizeViewport(600);
    expect(limited().style.maxHeight).toBe(`${spaceBelow(NEAR_TOP, 600) - chrome}px`);
  });

  it("does not give a negative height when the trigger has no space", () => {
    setTriggerRect(new DOMRect(20, 10, 240, 40));
    setViewportHeight(60);
    open();
    expect(limited().style.maxHeight).toBe("0px");
  });
});

describe("placement of the Select dropdown with forceBelow", () => {
  beforeEach(() => {
    setViewportHeight(VIEWPORT_HEIGHT);
  });
  afterEach(() => {
    vi.restoreAllMocks();
    setViewportHeight(768);
  });

  it("opens below a trigger that has more space above it", () => {
    setTriggerRect(NEAR_BOTTOM);
    render(
      <Select
        id="board"
        label="Board"
        value=""
        options={[{ value: "a", label: "Board A" }]}
        onChange={vi.fn()}
        forceBelow
      />,
    );
    fireEvent.click(screen.getByRole("button", { name: "Board" }));
    expect(popoverSide()).toBe("opens below");
    expect(document.getElementById("board-options")!.parentElement!.style.maxHeight).toBe(
      `${spaceBelow(NEAR_BOTTOM)}px`,
    );
  });

  it("has the width of its trigger as the minimum width", () => {
    setTriggerRect(NEAR_TOP);
    render(
      <Select id="board" label="Board" value="" options={[{ value: "a", label: "Board A" }]} onChange={vi.fn()} />,
    );
    fireEvent.click(screen.getByRole("button", { name: "Board" }));
    expect(document.getElementById("board-options")!.parentElement!.style.minWidth).toBe("240px");
  });
});
