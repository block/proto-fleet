import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import ModuleActionDialog from "./ModuleActionDialog";
import { moduleActions } from "./moduleActions";
import type { useModuleActions } from "./useModuleActions";

const controls = (): ReturnType<typeof useModuleActions> => ({
  actionsFor: vi.fn(),
  available: true,
  request: {
    action: moduleActions.find((item) => item.id === "stop")!,
    fromTable: true,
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
  const dialog = screen.getByRole("dialog", { name: "Stop mining on 1 module?" });
  expect(dialog).toHaveTextContent("T1-P1");
  fireEvent.click(within(dialog).getByRole("button", { name: "Stop mining" }));
  expect(actions.confirm).toHaveBeenCalledTimes(1);
});

test("cancel closes the dialog without sending a command", () => {
  const actions = controls();
  render(<ModuleActionDialog controls={actions} />);
  fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
  expect(actions.dismiss).toHaveBeenCalled();
  expect(actions.confirm).not.toHaveBeenCalled();
});

test("module details omit the list and allow dismissal while another command is pending", () => {
  const actions = controls();
  actions.request!.fromTable = false;
  actions.pending = true;
  render(<ModuleActionDialog controls={actions} />);
  const dialog = screen.getByRole("dialog", { name: "Stop mining" });
  expect(dialog).not.toHaveTextContent("T1-P1");
  expect(within(dialog).getByRole("button", { name: "Stop mining" })).toBeDisabled();
  expect(within(dialog).getByRole("button", { name: "Cancel" })).toBeEnabled();
  fireEvent.keyDown(document, { key: "Escape" });
  expect(actions.dismiss).toHaveBeenCalledOnce();
  expect(actions.confirm).not.toHaveBeenCalled();
});
