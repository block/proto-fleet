import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import BlockingOperationsPage from "./BlockingOperationsPage";
import {
  BlockingOperationSchema,
  PreviewClearResponseSchema,
} from "@/protoFleet/api/generated/devicewrite/v1/recovery_pb";

const mocks = vi.hoisted(() => ({
  list: vi.fn(),
  preview: vi.fn(),
  clear: vi.fn(),
  permissions: ["devicewrite:recover"],
}));
vi.mock("@/protoFleet/api/clients", () => ({
  deviceWriteRecoveryClient: {
    listBlockingOperations: mocks.list,
    previewClear: mocks.preview,
    clearBlockingOperation: mocks.clear,
  },
}));
vi.mock("@/protoFleet/store", () => ({
  useHasPermission: (key: string) => mocks.permissions.includes(key),
  useSessionGeneration: () => 0,
  captureSession: () => () => true,
}));
const operation = create(BlockingOperationSchema, {
  attemptId: "11111111-1111-4111-8111-111111111111",
  deviceName: "Container 4",
  deviceIdentifier: "ct1-4",
  description: "Change pool or mining-group configuration",
  lateCompletionRisk: "The old request may still change pools and replace newer settings.",
  status: "running",
  outcome: "No completion receipt",
});
const preview = create(PreviewClearResponseSchema, {
  operation,
  previewToken: "a".repeat(64),
  fenceEpoch: 5n,
  fenceState: "host",
  effects: [{ kind: "workflow", recordId: "workflow-1", priorState: "applying", resultingState: "failed" }],
});
beforeEach(() => {
  vi.clearAllMocks();
  mocks.permissions = ["devicewrite:recover"];
  mocks.list.mockResolvedValue({ operations: [operation], nextAfterAttemptId: "" });
  mocks.preview.mockResolvedValue(preview);
  mocks.clear.mockResolvedValue({ recoveryId: "audit-1" });
});
it("previews exact records, confirms risk without a reason, and refreshes after clearing", async () => {
  render(<BlockingOperationsPage />);
  await screen.findByText("Container 4");
  fireEvent.click(screen.getByRole("button", { name: "Review and clear" }));
  await screen.findByRole("dialog");
  expect(screen.getAllByText(operation.lateCompletionRisk).length).toBeGreaterThan(0);
  expect(screen.getByText(/workflow-1/)).toBeInTheDocument();
  expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
  expect(mocks.clear).not.toHaveBeenCalled();
  mocks.list.mockResolvedValue({ operations: [], nextAfterAttemptId: "" });
  fireEvent.click(screen.getByRole("button", { name: "Clear wait" }));
  await screen.findByText("No blocking operations.");
  expect(mocks.clear).toHaveBeenCalledWith({
    attemptId: operation.attemptId,
    previewToken: preview.previewToken,
    acceptLateCompletionRisk: true,
  });
  expect(screen.getByRole("status")).toHaveTextContent("Wait cleared");
});
it("invalidates a failed clear preview and requires another review", async () => {
  mocks.clear.mockRejectedValue(new Error("Operation changed; inspect it again"));
  render(<BlockingOperationsPage />);
  fireEvent.click(await screen.findByRole("button", { name: "Review and clear" }));
  fireEvent.click(await screen.findByRole("button", { name: "Clear wait" }));
  await screen.findByText("Operation changed; inspect it again");
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  expect(mocks.clear).toHaveBeenCalledTimes(1);
});
it("does not fetch operations without the recovery permission", async () => {
  mocks.permissions = [];
  render(<BlockingOperationsPage />);
  expect(screen.getByText(/permission to inspect or clear/)).toBeInTheDocument();
  await waitFor(() => expect(mocks.list).not.toHaveBeenCalled());
});
it("removes a cleared operation and pagination when the refresh fails", async () => {
  mocks.list.mockResolvedValue({ operations: [operation], nextAfterAttemptId: operation.attemptId });
  render(<BlockingOperationsPage />);
  fireEvent.click(await screen.findByRole("button", { name: "Review and clear" }));
  await screen.findByRole("dialog");
  mocks.list.mockRejectedValue(new Error("Refresh unavailable"));
  fireEvent.click(screen.getByRole("button", { name: "Clear wait" }));
  await screen.findByText("Refresh unavailable");
  expect(screen.getByRole("status")).toHaveTextContent("Wait cleared");
  expect(screen.queryByRole("button", { name: "Review and clear" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Load more" })).not.toBeInTheDocument();
});
it("shows the current preview status and outcome in the confirmation", async () => {
  mocks.preview.mockResolvedValue(
    create(PreviewClearResponseSchema, {
      ...preview,
      operation: create(BlockingOperationSchema, {
        ...operation,
        status: "unknown",
        outcome: "Device accepted the request",
      }),
    }),
  );
  render(<BlockingOperationsPage />);
  fireEvent.click(await screen.findByRole("button", { name: "Review and clear" }));
  await screen.findByRole("dialog");
  expect(screen.getByText("Delivery or completion unknown")).toBeInTheDocument();
  expect(screen.getByText("Last known outcome: Device accepted the request")).toBeInTheDocument();
});
