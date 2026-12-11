import { fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";

import ActivityTable from "./ActivityTable";
import { minerCommandClient } from "@/protoFleet/api/clients";
import { ActivityEntrySchema } from "@/protoFleet/api/generated/activity/v1/activity_pb";
import { GetCommandBatchDeviceResultsResponseSchema } from "@/protoFleet/api/generated/minercommand/v1/command_pb";

describe("ActivityTable", () => {
  afterEach(() => vi.restoreAllMocks());

  const baseEntry = {
    eventCategory: "device_command",
    scopeType: "rack",
    scopeLabel: "Rack A",
    scopeCount: 2,
    actorType: "user",
    username: "alice",
    result: "success",
    createdAt: { seconds: 1_710_000_000n },
  };

  it("uses the displayed activity string as the detail modal title", () => {
    const entry = create(ActivityEntrySchema, {
      ...baseEntry,
      eventId: "activity-1",
      eventType: "reboot.completed",
      description: "Reboot completed miners",
    });

    render(<ActivityTable activities={[entry]} />);

    expect(screen.getByTestId("type")).toHaveTextContent("Rebooted miners");
    expect(screen.getByText("Rebooted miners")).toHaveClass("text-emphasis-300");
    expect(screen.getByText("1 activity")).toHaveClass("pb-4");
    expect(screen.getByText("1 activity")).not.toHaveClass("px-4");
    expect(screen.getByTestId("list-header")).toBeInTheDocument();
    expect(screen.getByRole("columnheader", { name: "Activity" })).not.toHaveClass("phone:hidden");
    expect(screen.getByTestId("list-row").tagName).toBe("TR");
    expect(screen.getByTestId("list-row")).not.toHaveClass("phone:grid-cols-1", "phone:px-0");
    expect(screen.getByTestId("list-header").closest("table")).toHaveClass("phone:table-fixed");
    expect(screen.getByTestId("type")).not.toHaveClass("tablet:sticky");
    expect(screen.getByTestId("scope")).toHaveTextContent("Rack A (2 miners)");
    expect(screen.getByTestId("time")).not.toHaveTextContent("Time");

    fireEvent.click(screen.getByTestId("list-row"));

    const modal = screen.getByTestId("modal");
    expect(within(modal).getByText("Rebooted miners")).toBeInTheDocument();
    expect(within(modal).queryByText("Actions")).not.toBeInTheDocument();
  });

  it("renders alert and destructive activity icons in critical red", () => {
    const failedLogin = create(ActivityEntrySchema, {
      ...baseEntry,
      eventId: "activity-1",
      eventCategory: "auth",
      eventType: "login_failed",
      description: "Login failed",
      result: "failure",
      errorMessage: "invalid credentials",
    });
    const deletedPool = create(ActivityEntrySchema, {
      ...baseEntry,
      eventId: "activity-2",
      eventType: "delete_pool",
      description: "Deleted pool",
    });

    render(<ActivityTable activities={[failedLogin, deletedPool]} />);

    expect(screen.getByText("Couldn't log in")).toBeInTheDocument();
    expect(screen.getByTestId("alert-icon").parentElement).toHaveClass("text-intent-critical-fill");
    expect(screen.queryByTestId("trash-icon")).not.toBeInTheDocument();
    expect(screen.getByTestId("minus-filled-icon").parentElement).toHaveClass("text-intent-critical-fill");

    fireEvent.click(screen.getAllByTestId("list-row")[0]);

    const modal = screen.getByTestId("modal");
    expect(within(modal).getByText("Couldn't complete")).toBeInTheDocument();
    expect(within(modal).getByText("Issue")).toBeInTheDocument();
    expect(within(modal).getByText("Credentials didn't match.")).toBeInTheDocument();
  });

  it("closes the detail modal when its entry leaves the feed", () => {
    const entry = create(ActivityEntrySchema, {
      ...baseEntry,
      eventId: "activity-1",
      eventType: "reboot.completed",
      description: "Reboot completed miners",
    });

    const { rerender } = render(<ActivityTable activities={[entry]} />);
    fireEvent.click(screen.getByTestId("list-row"));
    expect(screen.getByTestId("modal")).toBeInTheDocument();

    // A revoked grant clears the rows; the withdrawn entry must not stay visible in the modal.
    rerender(<ActivityTable activities={[]} />);

    expect(screen.queryByTestId("modal")).not.toBeInTheDocument();
  });

  it("keeps the schedule row after command completion and opens the linked miner results", async () => {
    const batchId = "scheduled-reboot";
    const getResults = vi.spyOn(minerCommandClient, "getCommandBatchDeviceResults").mockResolvedValue(
      create(GetCommandBatchDeviceResultsResponseSchema, {
        batchIdentifier: batchId,
        status: "finished",
        totalCount: 2,
        successCount: 1,
        failureCount: 1,
        deviceResults: [
          { deviceIdentifier: "miner-a", status: "success", deviceName: "Rig A", ipAddress: "192.0.2.1" },
          { deviceIdentifier: "miner-b", status: "failed", errorMessage: "Connection refused" },
        ],
      }),
    );
    const initiated = create(ActivityEntrySchema, {
      ...baseEntry,
      eventId: "initiated",
      eventType: "reboot",
      batchId,
    });
    const completed = create(ActivityEntrySchema, {
      ...baseEntry,
      eventId: "completed",
      eventType: "reboot.completed",
      batchId,
      result: "failure",
      metadata: { results_batch_id: "not-a-command-link" },
    });
    const schedule = create(ActivityEntrySchema, {
      eventId: "dispatch",
      eventType: "schedule_executed",
      eventCategory: "schedule",
      description: 'Schedule "Night shift" executed on 2 devices',
      actorType: "scheduler",
      metadata: { results_batch_id: batchId },
    });

    render(<ActivityTable activities={[completed, schedule, initiated]} />);

    expect(screen.getAllByTestId("list-row")).toHaveLength(2);
    expect(screen.queryByText("Rebooting miners")).not.toBeInTheDocument();
    expect(getResults).not.toHaveBeenCalled();
    fireEvent.click(screen.getByText("Ran schedule: Night shift"));
    const detail = within(screen.getByRole("dialog", { name: "Ran schedule: Night shift" }));
    expect(await detail.findByText("1/2 miners completed")).toBeInTheDocument();
    expect(getResults).toHaveBeenCalledWith({ batchIdentifier: batchId });
    expect(
      within(detail.getByRole("region", { name: "Completed miners" })).getByText("Rig A · 192.0.2.1"),
    ).toBeVisible();
    expect(detail.getByText("miner-b")).toBeVisible();
    expect(detail.getByText("Couldn't connect to miner. Connection was refused.")).toBeVisible();

    fireEvent.click(detail.getByRole("button", { name: "Close dialog" }));
    fireEvent.click(screen.getByText("Rebooted miners"));
    const commandDetail = within(screen.getByRole("dialog", { name: "Rebooted miners" }));
    expect(commandDetail.getByText("1/2 miners completed")).toBeInTheDocument();
    expect(
      within(commandDetail.getByRole("region", { name: "Completed miners" })).getByText("Rig A · 192.0.2.1"),
    ).toBeInTheDocument();
    expect(commandDetail.getByText("Rack A (2 miners)")).toBeInTheDocument();
    expect(getResults).toHaveBeenCalledTimes(1); // The command uses the same cached batch.
  });

  it("renders standalone dash table values in muted text", () => {
    const entry = create(ActivityEntrySchema, {
      eventId: "activity-1",
      eventType: "login",
      eventCategory: "auth",
      result: "success",
      createdAt: { seconds: 1_710_000_000n },
    });

    render(<ActivityTable activities={[entry]} />);

    expect(screen.getByTestId("scope")).toHaveTextContent("—");
    expect(within(screen.getByTestId("scope")).getByText("—")).toHaveClass("text-text-primary-50");
    expect(screen.getByTestId("user")).toHaveTextContent("—");
    expect(within(screen.getByTestId("user")).getByText("—")).toHaveClass("text-text-primary-50");
  });
});
