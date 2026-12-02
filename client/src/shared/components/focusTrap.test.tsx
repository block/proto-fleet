import { type ReactNode } from "react";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import Dialog from "@/shared/components/Dialog";
import Modal from "@/shared/components/Modal";

// `Modal` and `Dialog` have an optional focus trap (`manageFocus`). These
// tests pin the rules of the trap for the two components.

const layers = [
  {
    name: "Modal",
    render: (props: { children?: ReactNode; manageFocus?: boolean; open?: boolean; label?: string } = {}) => {
      const { children, manageFocus = true, open = true, label = "Layer" } = props;
      return (
        <Modal open={open} manageFocus={manageFocus} title={label} dialogLabel={label} icon={null}>
          {children}
        </Modal>
      );
    },
  },
  {
    name: "Dialog",
    render: (props: { children?: ReactNode; manageFocus?: boolean; open?: boolean; label?: string } = {}) => {
      const { children, manageFocus = true, open = true, label = "Layer" } = props;
      return (
        <Dialog open={open} manageFocus={manageFocus} title={label}>
          {children}
        </Dialog>
      );
    },
  },
] as const;

const pressTab = (shiftKey = false) =>
  fireEvent.keyDown(document.activeElement ?? document.body, { key: "Tab", shiftKey });

let opener: HTMLButtonElement;

beforeEach(() => {
  // jsdom does no layout. The trap skips an element that has no client rects.
  vi.spyOn(HTMLElement.prototype, "getClientRects").mockReturnValue(
    Object.assign([new DOMRect()], { item: () => null }) as unknown as DOMRectList,
  );
  opener = document.createElement("button");
  opener.textContent = "Open";
  document.body.append(opener);
  opener.focus();
});

afterEach(() => {
  vi.restoreAllMocks();
  opener.remove();
});

describe.each(layers)("focus trap of $name", ({ render: layer }) => {
  it("moves focus to the first control when it opens", () => {
    render(
      layer({
        children: (
          <>
            <input aria-label="First" />
            <input aria-label="Second" />
          </>
        ),
      }),
    );

    expect(screen.getByLabelText("First")).toHaveFocus();
  });

  it("keeps Tab and Shift+Tab inside the layer", () => {
    render(
      layer({
        children: (
          <>
            <input aria-label="First" />
            <input aria-label="Second" />
          </>
        ),
      }),
    );
    const first = screen.getByLabelText("First");
    const second = screen.getByLabelText("Second");

    act(() => second.focus());
    expect(pressTab()).toBe(false);
    expect(first).toHaveFocus();

    expect(pressTab(true)).toBe(false);
    expect(second).toHaveFocus();
  });

  it("does not handle Tab between two controls that are not at an end", () => {
    render(
      layer({
        children: (
          <>
            <input aria-label="First" />
            <input aria-label="Second" />
            <input aria-label="Third" />
          </>
        ),
      }),
    );

    act(() => screen.getByLabelText("Second").focus());

    expect(pressTab()).toBe(true);
    expect(pressTab(true)).toBe(true);
  });

  it("moves focus into the layer on Tab when focus is outside it", () => {
    render(layer({ children: <input aria-label="First" /> }));

    act(() => opener.focus());
    expect(pressTab()).toBe(false);

    expect(screen.getByLabelText("First")).toHaveFocus();
  });

  it("skips a control that is disabled or has a negative tab index", () => {
    render(
      layer({
        children: (
          <>
            <button disabled>Disabled</button>
            <button tabIndex={-1}>Not in the tab order</button>
            <input aria-label="First" />
          </>
        ),
      }),
    );

    expect(screen.getByLabelText("First")).toHaveFocus();
  });

  it("returns focus to the opener when it closes with focus inside it", () => {
    const { unmount } = render(layer({ children: <input aria-label="First" /> }));
    expect(screen.getByLabelText("First")).toHaveFocus();

    unmount();

    expect(opener).toHaveFocus();
  });

  it("returns focus to the opener when the open property changes to false, and takes it again at the next open", () => {
    const { rerender } = render(layer({ children: <input aria-label="First" /> }));
    expect(screen.getByLabelText("First")).toHaveFocus();

    rerender(layer({ children: <input aria-label="First" />, open: false }));
    expect(opener).toHaveFocus();

    rerender(layer({ children: <input aria-label="First" /> }));
    expect(screen.getByLabelText("First")).toHaveFocus();
  });

  it("does not return focus to an opener that is not in the document", () => {
    const { unmount } = render(layer({ children: <input aria-label="First" /> }));
    opener.remove();

    unmount();

    expect(opener).not.toHaveFocus();
  });

  it("does not handle Tab while a later dialog is in the document", () => {
    render(layer({ children: <input aria-label="First" />, label: "Covered" }));
    const first = screen.getByLabelText("First");
    const later = document.createElement("div");
    later.setAttribute("role", "dialog");
    document.body.append(later);
    try {
      act(() => first.focus());
      expect(pressTab()).toBe(true);
      expect(first).toHaveFocus();
    } finally {
      later.remove();
    }
  });

  it("does not move focus and does not handle Tab without manageFocus", () => {
    render(layer({ children: <input aria-label="First" />, manageFocus: false }));

    expect(opener).toHaveFocus();
    act(() => screen.getByLabelText("First").focus());
    expect(pressTab()).toBe(true);
  });

  it("does not move focus while it is not open", () => {
    render(layer({ children: <input aria-label="First" />, open: false }));

    expect(opener).toHaveFocus();
    expect(pressTab()).toBe(true);
  });
});

describe("focus trap of Modal: rules that Dialog does not have", () => {
  it("can move focus to the dialog element and not to the first control", () => {
    render(
      <Modal open manageFocus initialFocus="dialog" title="Layer" dialogLabel="Layer" icon={null}>
        <input aria-label="First" />
      </Modal>,
    );

    expect(screen.getByRole("dialog", { name: "Layer" })).toHaveFocus();
  });

  it("does not move focus and does not handle Tab when it has no control", () => {
    render(
      <Modal open manageFocus title="Layer" dialogLabel="Layer" icon={null}>
        <p>No control</p>
      </Modal>,
    );

    expect(opener).toHaveFocus();
    expect(pressTab()).toBe(true);
    expect(opener).toHaveFocus();
  });

  it("has no trap without a dialog label", () => {
    render(
      <Modal open manageFocus title="Layer" icon={null}>
        <input aria-label="First" />
      </Modal>,
    );

    expect(opener).toHaveFocus();
  });
});

describe("focus trap of Dialog: rules that Modal does not have", () => {
  it("moves focus to the dialog element and keeps it there when it has no control", () => {
    render(
      <Dialog open manageFocus title="Layer">
        <p>No control</p>
      </Dialog>,
    );
    const dialog = screen.getByRole("dialog", { name: "Layer" });

    expect(dialog).toHaveFocus();
    expect(pressTab()).toBe(false);
    expect(dialog).toHaveFocus();
  });
});

describe("focus after a layer closes while focus is outside it", () => {
  // A second layer can take the focus before the first layer closes. The
  // first layer must then not move the focus.
  const closeWithFocusOutside = (layer: (typeof layers)[number]) => {
    const other = document.createElement("input");
    document.body.append(other);
    const { unmount } = render(layer.render({ children: <input aria-label="First" /> }));
    act(() => other.focus());
    unmount();
    const hasFocus = document.activeElement === other;
    other.remove();
    return hasFocus;
  };

  it("Modal leaves the focus where it is", () => {
    expect(closeWithFocusOutside(layers[0])).toBe(true);
    expect(opener).not.toHaveFocus();
  });

  it("Dialog returns the focus to the opener", () => {
    expect(closeWithFocusOutside(layers[1])).toBe(false);
    expect(opener).toHaveFocus();
  });
});
