import { fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const { mockUseWindowDimensions } = vi.hoisted(() => ({
  mockUseWindowDimensions: vi.fn(() => ({ isPhone: false })),
}));

vi.mock("@/shared/hooks/useWindowDimensions", () => ({
  useWindowDimensions: mockUseWindowDimensions,
}));

// eslint-disable-next-line import-x/order -- mocked hook must be registered before importing the component
import RowActionsMenu from "./RowActionsMenu";

describe("RowActionsMenu", () => {
  beforeEach(() => {
    mockUseWindowDimensions.mockReturnValue({ isPhone: false });
  });

  it.each([false, true])("moves focus into the menu only for a keyboard open (isPhone=%s)", (isPhone) => {
    const viewport = { isPhone, width: isPhone ? 390 : 1280, height: 800 };
    mockUseWindowDimensions.mockReturnValue(viewport);
    const rect = new DOMRect(20, 20, 100, 40);
    vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(rect);
    vi.spyOn(HTMLElement.prototype, "getClientRects").mockReturnValue(Object.assign([rect], { item: () => null }));
    try {
      render(<RowActionsMenu actions={[{ label: "Edit", onClick: vi.fn() }]} />);
      const trigger = screen.getByRole("button", { name: "Row actions" });
      trigger.focus();
      fireEvent.click(trigger, { detail: 1 });
      expect(screen.getByRole("button", { name: "Edit" })).toBeVisible();
      expect(trigger).toHaveFocus();
      fireEvent.keyDown(trigger, { key: "Escape" });

      fireEvent.click(trigger, { detail: 0 });
      const edit = screen.getByRole("button", { name: "Edit" });
      expect(edit).toHaveFocus();
      fireEvent.keyDown(edit, { key: "Escape" });
      expect(edit).not.toBeInTheDocument();
      expect(trigger).toHaveFocus();
    } finally {
      vi.restoreAllMocks();
    }
  });

  it("opens on trigger click and renders all visible actions", () => {
    render(
      <RowActionsMenu
        actions={[
          { label: "Edit", onClick: vi.fn() },
          { label: "Delete", onClick: vi.fn() },
        ]}
      />,
    );
    expect(screen.queryByText("Edit")).not.toBeInTheDocument();
    fireEvent.click(screen.getByTestId("row-actions-menu-trigger"));
    expect(screen.getByText("Edit")).toBeInTheDocument();
    expect(screen.getByText("Delete")).toBeInTheDocument();
  });

  it("only handles outside clicks while the menu is open", () => {
    const onOpenChange = vi.fn();
    render(<RowActionsMenu actions={[{ label: "Edit", onClick: vi.fn() }]} onOpenChange={onOpenChange} />);
    fireEvent.mouseDown(document.body);
    expect(onOpenChange).not.toHaveBeenCalled();

    fireEvent.click(screen.getByTestId("row-actions-menu-trigger"));
    expect(screen.getByText("Edit")).toBeInTheDocument();
    onOpenChange.mockClear();
    fireEvent.mouseDown(document.body);
    expect(onOpenChange).toHaveBeenCalledWith(false);
    expect(screen.queryByText("Edit")).not.toBeInTheDocument();

    onOpenChange.mockClear();
    fireEvent.mouseDown(document.body);
    expect(onOpenChange).not.toHaveBeenCalled();
  });

  it("caps the desktop popover to the viewport and scrolls on the content surface", () => {
    render(<RowActionsMenu actions={[{ label: "Edit", onClick: vi.fn() }]} />);
    fireEvent.click(screen.getByTestId("row-actions-menu-trigger"));
    // The viewport cap lands on the positioned wrapper, but scrolling happens on the
    // inner content surface (which carries the bg/radius/shadow) so the shadow and
    // rounded corners aren't split across a scrollbar gap (#727 / PR #751).
    const scroller = screen.getByTestId("row-actions-menu-popover").querySelector(".popover-content");
    expect(scroller).not.toBeNull();
    expect(scroller).toHaveClass("overflow-y-auto", "overscroll-contain");
  });

  it("fires the action handler and closes the popover", () => {
    const onEdit = vi.fn();
    render(
      <RowActionsMenu
        actions={[
          { label: "Edit", onClick: onEdit },
          { label: "Delete", onClick: vi.fn() },
        ]}
      />,
    );
    fireEvent.click(screen.getByTestId("row-actions-menu-trigger"));
    fireEvent.click(screen.getByText("Edit"));
    expect(onEdit).toHaveBeenCalledTimes(1);
    expect(screen.queryByText("Edit")).not.toBeInTheDocument();
  });

  it("omits hidden actions from the popover", () => {
    render(
      <RowActionsMenu
        actions={[
          { label: "Edit", onClick: vi.fn() },
          { label: "Delete", onClick: vi.fn(), hidden: true },
        ]}
      />,
    );
    fireEvent.click(screen.getByTestId("row-actions-menu-trigger"));
    expect(screen.getByText("Edit")).toBeInTheDocument();
    expect(screen.queryByText("Delete")).not.toBeInTheDocument();
  });

  it("renders nothing when every action is hidden", () => {
    render(
      <RowActionsMenu
        actions={[
          { label: "Edit", onClick: vi.fn(), hidden: true },
          { label: "Delete", onClick: vi.fn(), hidden: true },
        ]}
      />,
    );
    expect(screen.queryByTestId("row-actions-menu-trigger")).not.toBeInTheDocument();
  });

  it.each([false, true])("explains disabled actions on mobile=%s without invoking them", (isPhone) => {
    mockUseWindowDimensions.mockReturnValue({ isPhone });
    const onAllocate = vi.fn();
    render(
      <RowActionsMenu
        actions={[
          {
            label: "Allocate",
            disabled: true,
            disabledReason: "Select specific assets first.",
            onClick: onAllocate,
          },
          { label: "Edit", disabledReason: "Hidden while enabled.", onClick: vi.fn() },
        ]}
      />,
    );
    fireEvent.click(screen.getByTestId("row-actions-menu-trigger"));
    const action = screen.getByText("Allocate").closest("button")!;
    expect(action).toBeDisabled();
    expect(screen.getByText("Select specific assets first.")).toBeInTheDocument();
    expect(screen.queryByText("Hidden while enabled.")).not.toBeInTheDocument();
    fireEvent.click(action);
    expect(onAllocate).not.toHaveBeenCalled();
  });

  it("honors a custom testIdPrefix on the trigger and popover", () => {
    render(<RowActionsMenu actions={[{ label: "Edit", onClick: vi.fn() }]} testIdPrefix="my-row-actions" />);
    expect(screen.getByTestId("my-row-actions-trigger")).toBeInTheDocument();
  });

  it("renders mobile menus through the shared action sheet without the desktop popover padding", () => {
    mockUseWindowDimensions.mockReturnValue({ isPhone: true });

    render(
      <RowActionsMenu
        actions={[
          {
            label: "View racks",
            icon: <span data-testid="view-racks-icon" />,
            onClick: vi.fn(),
            showGroupDivider: true,
            testId: "view-racks-action",
          },
          { label: "Edit site", onClick: vi.fn(), testId: "edit-site-action" },
        ]}
      />,
    );

    fireEvent.click(screen.getByTestId("row-actions-menu-trigger"));

    expect(screen.getByTestId("row-actions-menu-popover-sheet")).toBeInTheDocument();
    expect(screen.getByTestId("row-actions-menu-popover-sheet").parentElement).toBe(document.body);
    expect(screen.getByTestId("row-actions-menu-popover")).toHaveClass("rounded-t-2xl", "px-6");
    expect(screen.getByTestId("row-actions-menu-popover")).not.toHaveClass("p-6");
    expect(screen.getByTestId("view-racks-icon")).toBeInTheDocument();
    expect(screen.getByTestId("view-racks-action")).toHaveTextContent("View racks");
  });

  it("keeps mobile action sheet rows mounted through pointer down so clicks can run", () => {
    mockUseWindowDimensions.mockReturnValue({ isPhone: true });
    const onEdit = vi.fn();

    render(<RowActionsMenu actions={[{ label: "Edit site", onClick: onEdit, testId: "edit-site-action" }]} />);

    fireEvent.click(screen.getByTestId("row-actions-menu-trigger"));
    fireEvent.mouseDown(screen.getByTestId("edit-site-action"));

    expect(screen.getByTestId("edit-site-action")).toBeInTheDocument();

    fireEvent.click(screen.getByTestId("edit-site-action"));

    expect(onEdit).toHaveBeenCalledTimes(1);
    expect(screen.queryByTestId("row-actions-menu-popover-sheet")).not.toBeInTheDocument();
  });
});

it.each([false, true])("hides empty menus on phone=%s until an action is available", (isPhone) => {
  mockUseWindowDimensions.mockReturnValue({ isPhone });
  const onOpenChange = vi.fn();
  const onClick = vi.fn();
  const { rerender } = render(
    <RowActionsMenu
      hideDisabledActions
      onOpenChange={onOpenChange}
      actions={[{ label: "Edit pool configuration", disabled: true, onClick }]}
    />,
  );
  expect(screen.queryByTestId("row-actions-menu-trigger")).not.toBeInTheDocument();
  expect(onOpenChange).not.toHaveBeenCalled();
  expect(screen.queryByText("Edit pool configuration")).not.toBeInTheDocument();
  rerender(
    <RowActionsMenu
      hideDisabledActions
      onOpenChange={onOpenChange}
      actions={[{ label: "Edit pool configuration", onClick }]}
    />,
  );
  fireEvent.click(screen.getByTestId("row-actions-menu-trigger"));
  fireEvent.click(screen.getByText("Edit pool configuration"));
  expect(onClick).toHaveBeenCalledOnce();
});

it.each([false, true])("preserves section dividers and input actions on phone=%s", (isPhone) => {
  mockUseWindowDimensions.mockReturnValue({ isPhone });
  const actions = [
    Object.freeze({ label: "Hidden first section", hidden: true, showGroupDivider: true, onClick: vi.fn() }),
    Object.freeze({ label: "Edit", onClick: vi.fn() }),
    Object.freeze({ label: "Hidden section end", hidden: true, showGroupDivider: true, onClick: vi.fn() }),
    Object.freeze({ label: "Hidden whole section", hidden: true, showGroupDivider: true, onClick: vi.fn() }),
    Object.freeze({ label: "Delete", showGroupDivider: true, onClick: vi.fn() }),
  ];
  render(<RowActionsMenu actions={actions} />);
  fireEvent.click(screen.getByTestId("row-actions-menu-trigger"));
  const menu = screen.getByTestId("row-actions-menu-popover");
  expect(menu.querySelectorAll(".border-border-10")).toHaveLength(1);
  expect(dividerAfter("Edit", isPhone)).toHaveClass("border-border-10");
  expect(actions[1]).not.toHaveProperty("showGroupDivider");
});

it.each([false, true])("transfers a disabled section end only when hidden on phone=%s", (isPhone) => {
  mockUseWindowDimensions.mockReturnValue({ isPhone });
  const onDisabled = vi.fn();
  const actions = [
    { label: "Edit", onClick: vi.fn() },
    { label: "Restricted", disabled: true, showGroupDivider: true, onClick: onDisabled },
    { label: "Delete", onClick: vi.fn() },
  ];
  const { rerender } = render(<RowActionsMenu actions={actions} />);
  fireEvent.click(screen.getByTestId("row-actions-menu-trigger"));
  expect(screen.getByText("Restricted").closest("button")).toBeDisabled();
  expect(dividerAfter("Restricted", isPhone)).toHaveClass("border-border-10");
  rerender(<RowActionsMenu actions={actions} hideDisabledActions />);
  expect(screen.queryByText("Restricted")).not.toBeInTheDocument();
  expect(dividerAfter("Edit", isPhone)).toHaveClass("border-border-10");
  expect(screen.getByTestId("row-actions-menu-popover").querySelectorAll(".border-border-10")).toHaveLength(1);
  expect(onDisabled).not.toHaveBeenCalled();
});

it("keeps duplicate-label rows distinct and preserves surviving desktop row identity", () => {
  mockUseWindowDimensions.mockReturnValue({ isPhone: false });
  const consoleError = vi.spyOn(console, "error").mockImplementation(() => {});
  try {
    const first = { label: "Edit", onClick: vi.fn() };
    const second = { label: "Edit", onClick: vi.fn() };
    const { rerender } = render(<RowActionsMenu actions={[first, second]} />);
    fireEvent.click(screen.getByTestId("row-actions-menu-trigger"));
    const survivor = screen.getAllByText("Edit")[1].closest("button");
    rerender(<RowActionsMenu actions={[{ ...first, hidden: true }, second]} />);
    expect(screen.getByText("Edit").closest("button")).toBe(survivor);
    fireEvent.click(screen.getByText("Edit"));
    expect(first.onClick).not.toHaveBeenCalled();
    expect(second.onClick).toHaveBeenCalledOnce();
    expect(consoleError).not.toHaveBeenCalled();
  } finally {
    consoleError.mockRestore();
  }
});

function dividerAfter(label: string, isPhone: boolean) {
  const row = screen.getByText(label).closest("button")?.parentElement;
  return (isPhone ? row : row?.parentElement)?.nextElementSibling;
}

it.each([false, true])("closes an emptied menu and does not reopen restored actions on phone=%s", (isPhone) => {
  mockUseWindowDimensions.mockReturnValue({ isPhone });
  const onOpenChange = vi.fn();
  const actions = [{ label: "Start mining", onClick: vi.fn() }];
  const { rerender } = render(<RowActionsMenu actions={actions} onOpenChange={onOpenChange} />);
  fireEvent.click(screen.getByTestId("row-actions-menu-trigger"));
  expect(screen.getByText("Start mining")).toBeInTheDocument();
  rerender(<RowActionsMenu actions={[]} onOpenChange={onOpenChange} />);
  expect(onOpenChange).toHaveBeenLastCalledWith(false);
  expect(screen.queryByTestId("row-actions-menu-trigger")).not.toBeInTheDocument();
  rerender(<RowActionsMenu actions={actions} onOpenChange={onOpenChange} />);
  expect(screen.getByTestId("row-actions-menu-trigger")).toHaveAttribute("aria-expanded", "false");
  expect(screen.queryByText("Start mining")).not.toBeInTheDocument();
});
