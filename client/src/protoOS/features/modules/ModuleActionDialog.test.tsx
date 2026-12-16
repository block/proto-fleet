import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import ModuleActionDialog from "./ModuleActionDialog";
import type { useModuleActions } from "./useModuleActions";

const controls = (): ReturnType<typeof useModuleActions> => ({
  actionsFor: vi.fn(),
  available: true,
  request: {
    action: "stop",
    generation: 1,
    target: {
      moduleIds: ["module-1"],
      names: ["T1-P1"],
      identifiers: ["T1-M1-HB1", "T1-M1-HB2", "T1-M1-HB3"],
    },
  },
  pending: false,
  confirm: vi.fn(),
  dismiss: vi.fn(),
});

test("shows the targets before confirmation", () => {
  const actions = controls();
  render(<ModuleActionDialog controls={actions} />);
  const dialog = screen.getByRole("dialog", { name: "Stop mining" });
  expect(dialog).toHaveTextContent("3 hashboards in 1 module");
  expect(dialog).toHaveTextContent("T1-P1");
  fireEvent.click(within(dialog).getAllByRole("button", { name: "Stop mining" })[0]);
  expect(actions.confirm).toHaveBeenCalledTimes(1);
});

test("cancel closes the dialog without sending a command", () => {
  const actions = controls();
  render(<ModuleActionDialog controls={actions} />);
  fireEvent.click(screen.getAllByRole("button", { name: "Cancel" })[0]);
  expect(actions.dismiss).toHaveBeenCalled();
  expect(actions.confirm).not.toHaveBeenCalled();
});
