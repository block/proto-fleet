import { fireEvent, render, screen } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import { WarnRebootDialog, WarnSleepDialog, WarnWakeDialog } from "./index";

test.each([
  { Warning: WarnRebootDialog, title: "Reboot miner?", id: "reboot-button", label: "Reboot miner" },
  { Warning: WarnSleepDialog, title: "Enter sleep mode?", id: "sleep-button", label: "Enter sleep mode" },
  { Warning: WarnWakeDialog, title: "Wake up miner?", id: "wake-up-button", label: "Wake up miner" },
])("keeps the rig controls and dismissal rules for $title", ({ Warning, title, id, label }) => {
  const onClose = vi.fn();
  const onSubmit = vi.fn();
  render(<Warning open onClose={onClose} onSubmit={onSubmit} />);
  expect(screen.getByRole("dialog", { name: title })).toBeInTheDocument();
  expect(screen.getByTestId(id)).toHaveAccessibleName(label);
  fireEvent.keyDown(document, { key: "Escape" });
  fireEvent.click(screen.getByTestId("cancel-button"));
  expect(onClose).toHaveBeenCalledTimes(2);
  expect(onSubmit).not.toHaveBeenCalled();
  fireEvent.click(screen.getByTestId(id));
  expect(onSubmit).toHaveBeenCalledOnce();
  expect(onClose).toHaveBeenCalledTimes(2);
});
