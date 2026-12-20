import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import { Code, ConnectError } from "@connectrpc/connect";
import GroupMiningDialog from "./GroupMiningDialog";

const api = vi.hoisted(() => ({ reviewMining: vi.fn(), setMining: vi.fn(), getState: vi.fn() }));
vi.mock("@/protoFleet/api/clients", () => ({ miningGroupsClient: api }));
beforeEach(() => {
  vi.clearAllMocks();
  api.reviewMining.mockResolvedValue({
    groups: [
      {
        deviceIdentifier: "north",
        groupId: "g",
        reviewToken: "review",
        mining: false,
        boards: [
          { hashboardId: 1n, name: "Board selected" },
          { hashboardId: 2n, name: "Board outside selection" },
        ],
      },
    ],
  });
  api.setMining.mockResolvedValue({ operationId: "op" });
  api.getState.mockResolvedValue({ operationId: "op", status: "complete", message: "Start requested" });
});
it("shows boards outside the selection before requesting group mining", async () => {
  render(<GroupMiningDialog moduleIds={[11n]} mining onClose={vi.fn()} />);
  expect(await screen.findByText("Board outside selection")).toBeVisible();
  expect(api.setMining).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "Start mining group" }));
  await waitFor(() =>
    expect(api.setMining).toHaveBeenCalledWith(
      expect.objectContaining({
        deviceIdentifier: "north",
        groupId: "g",
        hashboardIds: [1n, 2n],
        reviewToken: "review",
        mining: true,
      }),
      expect.anything(),
    ),
  );
  expect(await screen.findByText("Start requested for all affected hashboards.")).toBeVisible();
});
it("does not submit after cancellation", async () => {
  const close = vi.fn();
  render(<GroupMiningDialog hashboardIds={[1n]} mining={false} onClose={close} />);
  await screen.findByText("Board outside selection");
  fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
  expect(close).toHaveBeenCalledOnce();
  expect(api.setMining).not.toHaveBeenCalled();
});

it("retains the reviewed request ID after a lost response", async () => {
  api.setMining.mockRejectedValueOnce(new Error("Response lost"));
  render(<GroupMiningDialog hashboardIds={[1n]} mining onClose={vi.fn()} />);
  await screen.findByText("Board outside selection");
  fireEvent.click(screen.getByRole("button", { name: "Start mining group" }));
  await screen.findByRole("alert");
  const original = api.setMining.mock.calls[0][0];
  fireEvent.click(screen.getByRole("button", { name: "Check again" }));
  await screen.findByText("Start requested for all affected hashboards.");
  expect(api.setMining.mock.calls[1][0]).toEqual(original);
});
it("requires a new review after membership changes", async () => {
  api.setMining.mockRejectedValueOnce(new ConnectError("Membership changed", Code.FailedPrecondition));
  render(<GroupMiningDialog hashboardIds={[1n]} mining onClose={vi.fn()} />);
  await screen.findByText("Board outside selection");
  fireEvent.click(screen.getByRole("button", { name: "Start mining group" }));
  await screen.findByRole("alert");
  fireEvent.click(screen.getByRole("button", { name: "Review again" }));
  await waitFor(() => expect(api.reviewMining).toHaveBeenCalledTimes(2));
  expect(api.setMining).toHaveBeenCalledTimes(1);
});
it("sends multiple groups in order after one confirmation", async () => {
  const first = {
    deviceIdentifier: "north",
    groupId: "a",
    reviewToken: "a",
    mining: false,
    boards: [{ hashboardId: 1n, name: "First board" }],
  };
  const second = {
    ...first,
    deviceIdentifier: "south",
    groupId: "b",
    reviewToken: "b",
    boards: [{ hashboardId: 2n, name: "Second board" }],
  };
  api.reviewMining.mockResolvedValue({ groups: [first, second] });
  render(<GroupMiningDialog moduleIds={[11n, 12n]} mining onClose={vi.fn()} />);
  await screen.findByText("Second board");
  fireEvent.click(screen.getByRole("button", { name: "Start mining group" }));
  await screen.findByText("Start requested for all affected hashboards.");
  expect(api.setMining.mock.calls.map((call) => call[0].groupId)).toEqual(["a", "b"]);
});
