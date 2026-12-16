import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import userEvent from "@testing-library/user-event";

import Popover, { PopoverProvider, usePopover } from ".";
import Dialog from "@/shared/components/Dialog";
import RowActionsMenu from "@/shared/components/RowActionsMenu";

const setViewport = (width: number) => {
  document.body.style.setProperty("--phone-max-width", "631");
  document.body.style.setProperty("--tablet-max-width", "959");
  document.body.style.setProperty("--laptop-max-width", "1279");
  Object.defineProperty(window, "innerWidth", { configurable: true, writable: true, value: width });
  Object.defineProperty(window, "innerHeight", { configurable: true, writable: true, value: 800 });
  window.dispatchEvent(new Event("resize"));
};

const PopoverFixture = ({ onClose = vi.fn() }: { onClose?: () => void }) => {
  const { triggerRef } = usePopover();

  return (
    <div ref={triggerRef}>
      <button type="button">Trigger</button>
      <Popover testId="example-popover" closePopover={onClose}>
        Popover content
      </Popover>
    </div>
  );
};

const OwnerManagedPopoverFixture = () => {
  const { triggerRef } = usePopover();

  return (
    <div ref={triggerRef}>
      <button type="button">Trigger</button>
      <Popover testId="example-popover">Popover content</Popover>
    </div>
  );
};

describe("Popover", () => {
  describe("keyboard navigation in a portal menu", () => {
    beforeEach(() => {
      setViewport(1280);
      // jsdom does not lay out the trigger or the controls in the Tab order.
      const rect = new DOMRect(20, 20, 100, 40);
      vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(rect);
      vi.spyOn(HTMLElement.prototype, "getClientRects").mockReturnValue(Object.assign([rect], { item: () => null }));
    });

    afterEach(() => vi.restoreAllMocks());

    it.each(["page", "dialog"])("closes the menu at both ends and follows the %s Tab order", async (context) => {
      const user = userEvent.setup();
      const controls = (
        <>
          <RowActionsMenu
            actions={[
              { label: "Edit", onClick: vi.fn() },
              { label: "Delete", onClick: vi.fn() },
            ]}
          />
          <button type="button">Next</button>
        </>
      );
      render(
        context === "dialog" ? (
          <Dialog open manageFocus title="Module history">
            {controls}
          </Dialog>
        ) : (
          controls
        ),
      );

      const trigger = screen.getByRole("button", { name: "Row actions" });
      trigger.focus();
      await user.keyboard("{Enter}");
      expect(screen.getByRole("button", { name: "Edit" })).toHaveFocus();
      await user.tab({ shift: true });
      expect(trigger).toHaveFocus();
      expect(screen.queryByText("Edit")).not.toBeInTheDocument();

      await user.keyboard("{Enter}");
      await user.tab();
      const last = screen.getByRole("button", { name: "Delete" });
      expect(last).toHaveFocus();
      await user.tab();
      expect(last).not.toBeInTheDocument();
      const next = context === "dialog" ? screen.getByRole("button", { name: "Next" }) : trigger;
      expect(next).toHaveFocus();
    });
  });

  it("places a dialog's portal menu above its overlay", () => {
    setViewport(1280);
    const action = vi.fn();
    render(
      <Dialog open title="Module history">
        <RowActionsMenu testIdPrefix="history" actions={[{ label: "Start mining", onClick: action }]} />
      </Dialog>,
    );
    fireEvent.click(screen.getByTestId("history-trigger"));
    expect(screen.getByTestId("history-popover")).toHaveStyle({ zIndex: 70 });
    fireEvent.click(screen.getByText("Start mining"));
    expect(action).toHaveBeenCalledOnce();
  });

  it("renders as a bottom sheet on phone viewports", () => {
    setViewport(390);

    render(
      <PopoverProvider>
        <PopoverFixture />
      </PopoverProvider>,
    );

    expect(screen.getByTestId("example-popover-sheet")).toBeInTheDocument();
    expect(screen.getByText("Popover content")).toBeInTheDocument();
  });

  it("keeps phone sheet pointer-down events from reaching parent dismiss handlers", () => {
    setViewport(390);
    const onClose = vi.fn();
    const parentDismiss = vi.fn();
    document.addEventListener("mousedown", parentDismiss);
    document.addEventListener("touchstart", parentDismiss);

    try {
      render(
        <PopoverProvider>
          <PopoverFixture onClose={onClose} />
        </PopoverProvider>,
      );

      const sheet = screen.getByTestId("example-popover-sheet");
      fireEvent.mouseDown(sheet);
      fireEvent.touchStart(sheet);

      expect(parentDismiss).not.toHaveBeenCalled();

      fireEvent.click(sheet);

      expect(onClose).toHaveBeenCalledTimes(1);
    } finally {
      document.removeEventListener("mousedown", parentDismiss);
      document.removeEventListener("touchstart", parentDismiss);
    }
  });

  it("lets owner-managed phone sheet backdrops fall back to outside-click dismissal", () => {
    setViewport(390);
    const ownerDismiss = vi.fn();
    document.addEventListener("mousedown", ownerDismiss);
    document.addEventListener("touchstart", ownerDismiss);

    try {
      render(
        <PopoverProvider>
          <OwnerManagedPopoverFixture />
        </PopoverProvider>,
      );

      const sheet = screen.getByTestId("example-popover-sheet");
      fireEvent.mouseDown(sheet);
      fireEvent.touchStart(sheet);

      expect(ownerDismiss).toHaveBeenCalledTimes(2);

      ownerDismiss.mockClear();
      fireEvent.mouseDown(screen.getByTestId("example-popover"));
      fireEvent.touchStart(screen.getByTestId("example-popover"));

      expect(ownerDismiss).not.toHaveBeenCalled();
    } finally {
      document.removeEventListener("mousedown", ownerDismiss);
      document.removeEventListener("touchstart", ownerDismiss);
    }
  });
});
