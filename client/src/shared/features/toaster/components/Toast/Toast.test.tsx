import { AnimatePresence, usePresence } from "motion/react";
import { StrictMode } from "react";
import { act, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import userEvent from "@testing-library/user-event";
import { pushToast, updateToast } from "../../ToastsObserver";
import Toaster from "../Toaster";
import Toast from "./Toast";

it.each([
  ["success", "status"],
  ["error", "alert"],
] as const)("announces %s once without reading the toast controls", (status, role) => {
  render(
    <StrictMode>
      <Toaster />
    </StrictMode>,
  );
  let id: number;
  act(() => {
    id = pushToast({ message: "Result received.", status, ttl: false });
  });
  const announcement = screen.getByRole(role);
  expect(announcement.textContent).toBe("Result received.");
  expect(announcement.querySelector("button")).toBeNull();
  const message = announcement.firstChild;
  act(() => {
    updateToast(id, { actions: [{ label: "Details", onClick: vi.fn() }] });
  });
  expect(screen.getByRole(role)).toBe(announcement);
  expect(announcement.firstChild).toBe(message);
  expect(screen.getAllByTestId("toast")).toHaveLength(1);
});

it("renders and invokes a completion toast action", async () => {
  const onClick = vi.fn();
  const close = vi.fn();
  render(
    <Toast
      message="Pool configuration update failed."
      status="error"
      ttl={false}
      onClose={close}
      actions={[{ label: "View details", onClick }]}
    />,
  );
  await userEvent.setup().click(screen.getByRole("button", { name: "View details" }));
  expect(onClick).toHaveBeenCalledOnce();
  expect(close).toHaveBeenCalledOnce();
});

it("preserves actions through the toast container", async () => {
  const onClick = vi.fn();
  render(<Toaster />);
  act(() => {
    pushToast({
      message: "Pool configuration update failed.",
      status: "error",
      ttl: false,
      actions: [{ label: "View details", onClick }],
    });
  });
  await userEvent.setup().click(screen.getByRole("button", { name: "View details" }));
  expect(onClick).toHaveBeenCalledOnce();
});

it("makes dismissed toasts non-interactive while their exit remains mounted", () => {
  function RetainedToast() {
    // Hold exit completion to test the real retained AnimatePresence state.
    usePresence();
    return <Toast message="Completed" status="success" ttl={false} onClose={vi.fn()} />;
  }
  const { rerender } = render(
    <AnimatePresence>
      <RetainedToast key="toast" />
    </AnimatePresence>,
  );
  expect(screen.getByRole("button", { name: "Dismiss notification" })).toBeInTheDocument();
  rerender(<AnimatePresence>{null}</AnimatePresence>);
  const retainedToast = screen.getByTestId("toast");
  expect(retainedToast.parentElement).toHaveAttribute("aria-hidden", "true");
  expect(retainedToast.parentElement).toHaveAttribute("inert");
  expect(retainedToast.parentElement).toHaveStyle({ pointerEvents: "none" });
  expect(screen.queryByRole("button", { name: "Dismiss notification" })).not.toBeInTheDocument();
});
