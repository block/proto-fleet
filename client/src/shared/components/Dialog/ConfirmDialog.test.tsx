import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { type ConfirmBusyRule, getConfirmActions } from "./confirmActions";
import ConfirmDialog from "./ConfirmDialog";
import { variants } from "@/shared/components/Button";
import Modal from "@/shared/components/Modal";
import { useEscapeDismiss } from "@/shared/hooks/useEscapeDismiss";

const pressEscape = () => fireEvent.keyDown(document, { key: "Escape" });

const setup = (props: Partial<Parameters<typeof ConfirmDialog>[0]> = {}) => {
  const onConfirm = vi.fn();
  const onDismiss = vi.fn();
  render(
    <ConfirmDialog
      open
      title="Delete role?"
      confirmText="Delete role"
      confirmVariant={variants.danger}
      whileBusy="locked"
      onConfirm={onConfirm}
      onDismiss={onDismiss}
      {...props}
    >
      This action cannot be undone.
    </ConfirmDialog>,
  );
  return {
    onConfirm,
    onDismiss,
    confirm: screen.getByRole("button", { name: "Delete role" }),
    cancel: screen.getByRole("button", { name: props.cancelText ?? "Cancel" }),
  };
};

describe("ConfirmDialog", () => {
  it("shows the title, the content, and the two buttons", () => {
    const { confirm, cancel } = setup();

    expect(screen.getByRole("dialog", { name: "Delete role?" })).toBeInTheDocument();
    expect(screen.getByText("This action cannot be undone.")).toBeInTheDocument();
    expect(confirm).toBeEnabled();
    expect(cancel).toBeEnabled();
  });

  it("calls onConfirm from the confirm button, and onDismiss from the cancel button and the Escape key", () => {
    const { onConfirm, onDismiss, confirm, cancel } = setup();

    fireEvent.click(confirm);
    expect(onConfirm).toHaveBeenCalledTimes(1);
    expect(onDismiss).not.toHaveBeenCalled();

    fireEvent.click(cancel);
    expect(onDismiss).toHaveBeenCalledTimes(1);

    pressEscape();
    expect(onDismiss).toHaveBeenCalledTimes(2);
    expect(onConfirm).toHaveBeenCalledTimes(1);
  });

  it.each([
    { whileBusy: "dismissible", cancelEnabled: true, escapeDismisses: true },
    { whileBusy: "escapeOnly", cancelEnabled: false, escapeDismisses: true },
    { whileBusy: "locked", cancelEnabled: false, escapeDismisses: false },
  ] as const)(
    "applies the $whileBusy rule while the request is in progress",
    ({ whileBusy, cancelEnabled, escapeDismisses }) => {
      const { onConfirm, onDismiss, confirm, cancel } = setup({ busy: true, whileBusy });

      expect(confirm).toBeDisabled();
      fireEvent.click(confirm);
      expect(onConfirm).not.toHaveBeenCalled();

      expect(cancel.hasAttribute("disabled")).toBe(!cancelEnabled);
      fireEvent.click(cancel);
      expect(onDismiss).toHaveBeenCalledTimes(cancelEnabled ? 1 : 0);

      pressEscape();
      expect(onDismiss).toHaveBeenCalledTimes((cancelEnabled ? 1 : 0) + (escapeDismisses ? 1 : 0));
    },
  );

  it.each(["dismissible", "escapeOnly", "locked"] as const)(
    "does not apply the %s rule while no request is in progress",
    (whileBusy: ConfirmBusyRule) => {
      const { onDismiss, cancel } = setup({ whileBusy });

      fireEvent.click(cancel);
      pressEscape();

      expect(onDismiss).toHaveBeenCalledTimes(2);
    },
  );

  it("does not let the Escape key reach the layer below a locked dialog", () => {
    const dismissLayerBelow = vi.fn();
    const LayerBelow = () => {
      useEscapeDismiss(dismissLayerBelow);
      return null;
    };
    render(<LayerBelow />);
    const { onDismiss } = setup({ busy: true, whileBusy: "locked" });

    pressEscape();

    expect(onDismiss).not.toHaveBeenCalled();
    expect(dismissLayerBelow).not.toHaveBeenCalled();
  });

  it("disables the confirm button with confirmDisabled", () => {
    const { onConfirm, confirm, cancel } = setup({ confirmDisabled: true });

    expect(confirm).toBeDisabled();
    fireEvent.click(confirm);
    expect(onConfirm).not.toHaveBeenCalled();
    expect(cancel).toBeEnabled();
  });

  it("uses the cancel text and the dialog properties of the caller", () => {
    const { cancel } = setup({ cancelText: "Keep role", subtitle: "The role has no member.", testId: "delete-role" });

    expect(cancel).toHaveTextContent("Keep role");
    expect(screen.getByTestId("delete-role")).toHaveTextContent("The role has no member.");
  });
});

describe("getConfirmActions", () => {
  const options = { confirmText: "Save", whileBusy: "locked", onConfirm: vi.fn(), onDismiss: vi.fn() } as const;

  it("returns the cancel button first, with the default text and variants", () => {
    const { buttons, onDismiss } = getConfirmActions(options);

    expect(buttons).toMatchObject([
      { text: "Cancel", variant: variants.secondary, disabled: false },
      { text: "Save", variant: variants.primary, loading: false, disabled: false },
    ]);
    expect(onDismiss).toBe(options.onDismiss);
  });

  it("returns no dismiss handler only for a locked flow that is busy", () => {
    expect(getConfirmActions({ ...options, busy: true }).onDismiss).toBeUndefined();
    expect(getConfirmActions({ ...options, busy: true, whileBusy: "escapeOnly" }).onDismiss).toBe(options.onDismiss);
    expect(getConfirmActions({ ...options, busy: true, whileBusy: "dismissible" }).onDismiss).toBe(options.onDismiss);
  });

  it("gives buttons that do not close a Modal on a click", () => {
    const onConfirm = vi.fn();
    const onDismiss = vi.fn();
    const modalDismiss = vi.fn();
    const { buttons } = getConfirmActions({ ...options, onConfirm, onDismiss });
    render(
      <Modal title="Save changes?" dialogLabel="Save changes?" onDismiss={modalDismiss} buttons={buttons}>
        Content
      </Modal>,
    );

    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    expect(onConfirm).toHaveBeenCalledTimes(1);
    expect(modalDismiss).not.toHaveBeenCalled();
  });

  it("calls the handlers with no argument", () => {
    const onConfirm = vi.fn();
    const onDismiss = vi.fn();
    const [cancel, confirm] = getConfirmActions({ ...options, onConfirm, onDismiss }).buttons;

    (cancel.onClick as (event: unknown) => void)("event");
    (confirm.onClick as (event: unknown) => void)("event");

    expect(onDismiss).toHaveBeenCalledExactlyOnceWith();
    expect(onConfirm).toHaveBeenCalledExactlyOnceWith();
  });
});
