import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { ActionModal } from "./ActionModal";

type Props = Partial<Parameters<typeof ActionModal>[0]>;

const setup = (props: Props = {}) => {
  const onSubmit = vi.fn();
  const onDismiss = vi.fn();
  render(
    <ActionModal title="Rename account" onSubmit={onSubmit} onDismiss={onDismiss} {...props}>
      <input aria-label="Name" />
    </ActionModal>,
  );
  return { onSubmit, onDismiss };
};

const pressEscape = () => fireEvent.keyDown(document, { key: "Escape" });

describe.each(["modal", "dialog"] as const)("ActionModal with the %s presentation", (presentation) => {
  it("submits from the confirm button and dismisses from the cancel button and the Escape key", () => {
    const { onSubmit, onDismiss } = setup({ presentation, confirm: "Rename" });

    fireEvent.click(screen.getByRole("button", { name: "Rename" }));
    expect(onSubmit).toHaveBeenCalledTimes(1);
    expect(onDismiss).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(onDismiss).toHaveBeenCalledTimes(1);

    pressEscape();
    expect(onDismiss).toHaveBeenCalledTimes(2);
  });

  it("locks the dismissal while the request is in progress", () => {
    const { onSubmit, onDismiss } = setup({ presentation, busy: true });

    expect(screen.getByRole("button", { name: "Cancel" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
    expect(screen.getByLabelText("Name")).toBeDisabled();
    pressEscape();

    expect(onDismiss).not.toHaveBeenCalled();
    expect(onSubmit).not.toHaveBeenCalled();
  });

  it("permits the dismissal during the request when the caller selects it", () => {
    const { onDismiss } = setup({ presentation, busy: true, allowDismissWhileBusy: true });

    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(onDismiss).toHaveBeenCalledTimes(1);

    pressEscape();
    expect(onDismiss).toHaveBeenCalledTimes(2);
  });

  it.each([{ valid: false }, { readOnly: true }])("does not submit with %o", (props) => {
    const { onSubmit, onDismiss } = setup({ presentation, ...props });

    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(onSubmit).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(onDismiss).toHaveBeenCalledTimes(1);
  });

  it("shows the error and the texts of the caller", () => {
    setup({ presentation, error: "The name is in use", confirm: "Rename", cancel: "Back", confirmVariant: "danger" });

    expect(screen.getByText("The name is in use")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Rename" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "Back" })).toBeEnabled();
    expect(screen.getByRole("dialog", { name: "Rename account" })).toBeInTheDocument();
  });
});
