import { render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";

import ActivityDetailModal from "./ActivityDetailModal";
import { ActivityEntrySchema } from "@/protoFleet/api/generated/activity/v1/activity_pb";
import { GetCommandBatchDeviceResultsResponseSchema } from "@/protoFleet/api/generated/minercommand/v1/command_pb";

const fetchBatchResultsMock = vi.hoisted(() => vi.fn());
const getBatchResultMock = vi.hoisted(() => vi.fn());

vi.mock("@/protoFleet/api/useCommandBatchDeviceResults", () => ({
  useCommandBatchDeviceResults: () => ({
    fetch: fetchBatchResultsMock,
    getResult: getBatchResultMock,
  }),
}));

const scheduleRun = create(ActivityEntrySchema, {
  eventId: "schedule-run",
  eventType: "schedule_window_ended",
  eventCategory: "schedule",
  description: 'Schedule "Night shift" power target window ended',
  actorType: "scheduler",
  result: "success",
  metadata: { results_batch_id: "revert-batch" },
});

describe("ActivityDetailModal", () => {
  beforeEach(() => {
    fetchBatchResultsMock.mockReset();
    getBatchResultMock.mockReset();
  });

  it("renders command device issue rows with visible details", async () => {
    const batchData = create(GetCommandBatchDeviceResultsResponseSchema, {
      batchIdentifier: "batch-1",
      commandType: "set_power_target",
      status: "finished",
      totalCount: 2,
      successCount: 0,
      failureCount: 2,
      deviceResults: [
        {
          deviceIdentifier: "miner-1",
          status: "failed",
          deviceName: "Bitmain Antminer S17",
          macAddress: "02:42:27:15:62:E2",
          ipAddress: "192.168.2.7",
          errorMessage:
            "Internal: error getting miner connection info for deviceID: 19, failed to connect to miner: i/o timeout",
          updatedAt: { seconds: 1_781_000_000n },
        },
        {
          deviceIdentifier: "miner-2",
          status: "failed",
          deviceName: "Proto Rig",
          errorMessage: "context deadline exceeded while connecting to miner",
          updatedAt: { seconds: 1_781_000_001n },
        },
      ],
    });
    getBatchResultMock.mockReturnValue({
      data: batchData,
      isLoading: false,
      error: null,
    });

    const entry = create(ActivityEntrySchema, {
      eventId: "activity-1",
      eventType: "set_power_target.completed",
      eventCategory: "device_command",
      scopeType: "miner",
      scopeCount: 2,
      username: "scheduler",
      result: "failure",
      batchId: "batch-1",
      createdAt: { seconds: 1_781_000_000n },
      metadata: { success_count: 0, failure_count: 2 },
    });

    render(<ActivityDetailModal entry={entry} onDismiss={vi.fn()} />);

    await waitFor(() => {
      expect(fetchBatchResultsMock).toHaveBeenCalledWith("batch-1");
    });

    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    expect(screen.getByText("Issues")).toBeInTheDocument();
    expect(screen.queryByText("Status")).not.toBeInTheDocument();
    expect(screen.queryByText("Message")).not.toBeInTheDocument();
    expect(screen.queryByText("Miner didn't respond.")).not.toBeInTheDocument();
    expect(screen.getByText("0/2 miners completed")).toBeInTheDocument();
    expect(screen.queryByText("Not completed")).not.toBeInTheDocument();
    expect(screen.queryByText("Couldn't complete")).not.toBeInTheDocument();
    expect(screen.queryByText("Batch source")).not.toBeInTheDocument();

    const issueList = screen.getByText("Issues").nextElementSibling;
    if (!issueList) throw new Error("Expected issue list");

    expect(issueList).toHaveClass("divide-y", "border-y");
    expect(screen.getByText("Bitmain Antminer S17")).toBeInTheDocument();
    expect(screen.getByText("02:42:27:15:62:E2, 192.168.2.7")).toHaveClass("text-200", "break-words");
    expect(screen.queryByText("View details")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Bitmain Antminer S17/ })).not.toBeInTheDocument();
    expect(screen.getAllByText("Couldn't connect to miner. Connection timed out.")[0]).toHaveClass(
      "text-200",
      "break-words",
    );
  });

  it("shows In progress instead of completion counts while a batch is still running", async () => {
    const batchData = create(GetCommandBatchDeviceResultsResponseSchema, {
      batchIdentifier: "batch-1",
      commandType: "reboot",
      status: "processing",
      totalCount: 10,
      successCount: 3,
      failureCount: 0,
      deviceResults: [],
    });
    getBatchResultMock.mockReturnValue({
      data: batchData,
      isLoading: false,
      error: null,
    });

    const entry = create(ActivityEntrySchema, {
      eventId: "activity-1",
      eventType: "reboot",
      eventCategory: "device_command",
      scopeType: "miner",
      scopeCount: 10,
      username: "scheduler",
      result: "success",
      batchId: "batch-1",
      createdAt: { seconds: 1_781_000_000n },
    });

    render(<ActivityDetailModal entry={entry} onDismiss={vi.fn()} />);

    await waitFor(() => {
      expect(fetchBatchResultsMock).toHaveBeenCalledWith("batch-1");
    });

    expect(screen.getByText("In progress")).toBeInTheDocument();
    expect(screen.queryByText("3/10 miners completed")).not.toBeInTheDocument();
  });

  it("shows hidden issue and truncation messaging when failures are outside the returned slice", async () => {
    const batchData = create(GetCommandBatchDeviceResultsResponseSchema, {
      batchIdentifier: "batch-1",
      commandType: "set_power_target",
      status: "finished",
      totalCount: 6000,
      successCount: 5999,
      failureCount: 1,
      truncated: true,
      deviceResults: [
        {
          deviceIdentifier: "miner-1",
          status: "success",
          deviceName: "Bitmain Antminer S17",
        },
      ],
    });
    getBatchResultMock.mockReturnValue({
      data: batchData,
      isLoading: false,
      error: null,
    });

    const entry = create(ActivityEntrySchema, {
      eventId: "activity-1",
      eventType: "set_power_target.completed",
      eventCategory: "device_command",
      scopeType: "miner",
      scopeCount: 6000,
      username: "scheduler",
      result: "failure",
      batchId: "batch-1",
      createdAt: { seconds: 1_781_000_000n },
      metadata: { success_count: 5999, failure_count: 1 },
    });

    render(<ActivityDetailModal entry={entry} onDismiss={vi.fn()} />);

    await waitFor(() => {
      expect(fetchBatchResultsMock).toHaveBeenCalledWith("batch-1");
    });

    expect(screen.getByText("Issues")).toBeInTheDocument();
    expect(screen.getByText("Issue details may be outside the results shown.")).toBeInTheDocument();
    expect(screen.getByText("Some miner details may not be shown.")).toBeInTheDocument();
  });

  it.each([
    ["session", "", "User session"],
    ["api_key", "key-204", "API key: key-204"],
    ["internal", "scheduler:17", "Internal: scheduler:17"],
  ])("shows the recorded %s source in command details", (kind, identifier, label) => {
    getBatchResultMock.mockReturnValue({
      data: create(GetCommandBatchDeviceResultsResponseSchema, { origin: { kind, identifier }, status: "finished" }),
    });
    const entry = create(ActivityEntrySchema, { eventType: "reboot.completed", batchId: "batch-1" });
    render(<ActivityDetailModal entry={entry} onDismiss={vi.fn()} />);
    expect(screen.getByText("Batch source")).toBeInTheDocument();
    expect(screen.getByText(label)).toBeInTheDocument();
  });

  it("shows successful miners even without issues and identifies a truncated result list", () => {
    const data = create(GetCommandBatchDeviceResultsResponseSchema, {
      status: "finished",
      totalCount: 1,
      successCount: 1,
      deviceResults: [{ deviceIdentifier: "miner-without-a-name", status: "success" }],
    });
    const modal = <ActivityDetailModal entry={scheduleRun} onDismiss={vi.fn()} />;
    getBatchResultMock.mockReturnValue({ data });
    const { rerender } = render(modal);
    expect(screen.getByText("1/1 miner completed")).toBeInTheDocument();
    expect(screen.getByText("miner-without-a-name")).toBeInTheDocument();
    expect(screen.queryByText("Issues")).not.toBeInTheDocument();

    getBatchResultMock.mockReturnValue({ data: { ...data, totalCount: 5001, successCount: 5001, truncated: true } });
    rerender(<ActivityDetailModal entry={scheduleRun} onDismiss={vi.fn()} />);
    expect(screen.getByText("5001/5001 miners completed")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Completed miners shown" })).toHaveTextContent("miner-without-a-name");
    expect(screen.getByText("Some miner details may not be shown.")).toBeInTheDocument();
  });

  it("uses the revert batch and distinguishes dispatch, work in progress, and pruned results", () => {
    const entry = create(ActivityEntrySchema, { ...scheduleRun, batchId: "grouping-only" });
    const modal = () => <ActivityDetailModal entry={entry} onDismiss={vi.fn()} />;
    getBatchResultMock.mockReturnValue({ data: null, isLoading: true });
    const { rerender } = render(modal());
    expect(fetchBatchResultsMock).toHaveBeenCalledWith("revert-batch");
    expect(getBatchResultMock).toHaveBeenCalledWith("revert-batch");
    expect(screen.getByText("Dispatched")).toBeInTheDocument();

    getBatchResultMock.mockReturnValue({ data: null, error: "Batch details not available" });
    rerender(modal());
    expect(screen.getByText("Dispatched")).toBeInTheDocument();
    expect(screen.getByText("Batch details not available")).toBeInTheDocument();

    getBatchResultMock.mockReturnValue({
      data: create(GetCommandBatchDeviceResultsResponseSchema, { status: "pending", totalCount: 2 }),
    });
    rerender(modal());
    expect(screen.getByText("In progress")).toBeInTheDocument();
    expect(screen.getByText("Results will appear as devices complete.")).toBeInTheDocument();

    getBatchResultMock.mockReturnValue({
      data: create(GetCommandBatchDeviceResultsResponseSchema, {
        status: "finished",
        totalCount: 2,
        detailsPruned: true,
      }),
    });
    rerender(modal());
    expect(screen.getByText("Dispatched")).toBeInTheDocument();
    expect(screen.getByText("Per-miner details are no longer available.")).toBeInTheDocument();
    expect(screen.queryByText(/completed/i)).not.toBeInTheDocument();
  });

  it.each([undefined, { results_batch_id: "   " }, { results_batch_id: 17 }])(
    "does not infer a batch or completion from a schedule without a results link (%o)",
    (metadata) => {
      const entry = create(ActivityEntrySchema, { ...scheduleRun, metadata, batchId: "grouping-only" });
      render(<ActivityDetailModal entry={entry} onDismiss={vi.fn()} />);
      expect(fetchBatchResultsMock).not.toHaveBeenCalled();
      expect(screen.getByText("Miner results unavailable")).toBeInTheDocument();
      expect(screen.queryByText(/completed/i)).not.toBeInTheDocument();
    },
  );

  it("reports a failed dispatch without trying to load a batch", () => {
    const entry = create(ActivityEntrySchema, { ...scheduleRun, metadata: undefined, result: "failure" });
    render(<ActivityDetailModal entry={entry} onDismiss={vi.fn()} />);
    expect(fetchBatchResultsMock).not.toHaveBeenCalled();
    expect(screen.getByText("Couldn't dispatch")).toBeInTheDocument();
    expect(screen.queryByText(/completed/i)).not.toBeInTheDocument();
  });
});
