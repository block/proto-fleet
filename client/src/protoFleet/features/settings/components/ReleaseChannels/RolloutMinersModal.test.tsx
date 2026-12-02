import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";

import { activeRigRollout } from "./ReleaseChannels.fixtures";
import RolloutMinersModal from "./RolloutMinersModal";
import {
  RolloutCancelReason,
  type RolloutDevice,
  RolloutDevicePhase,
  RolloutDeviceSchema,
  RolloutStatus,
} from "@/protoFleet/api/generated/rollout/v1/rollout_pb";
import type { ReleaseChannelsApi } from "@/protoFleet/api/useReleaseChannels";
import { useFleetStore } from "@/protoFleet/store";
import { createDeferred } from "@/tests/deferred";

const initialAuth = useFleetStore.getState().auth;
beforeEach(() =>
  useFleetStore.setState({
    auth: { ...initialAuth, username: "operator", sessionGeneration: 1, isAuthenticated: true },
  }),
);
afterEach(() => {
  cleanup();
  useFleetStore.setState({ auth: initialAuth });
});

const failed = create(RolloutDeviceSchema, {
  deviceIdentifier: "failed-rig",
  phase: RolloutDevicePhase.FAILED,
  lastError: "Install failed",
});
const done = create(RolloutDeviceSchema, { deviceIdentifier: "done-rig", phase: RolloutDevicePhase.DONE });
const propsFor = () => ({
  rollout: activeRigRollout,
  minerNames: { "failed-rig": "Failed rig", "done-rig": "Updated rig" },
  listRolloutDevices: vi.fn<ReleaseChannelsApi["listRolloutDevices"]>().mockResolvedValue([failed, done]),
  onClose: vi.fn(),
});

describe("rollout device wording", () => {
  it("lists a container model's update as containers", async () => {
    const props = propsFor();
    const rollout = { ...props.rollout, manufacturer: "Proto", model: "CT1" };
    render(<RolloutMinersModal {...props} rollout={rollout} minerNames={{ "failed-rig": "Container A" }} />);

    expect(await screen.findByText("Container A")).toBeInTheDocument();
    const modal = screen.getByTestId("rollout-miners-modal");
    expect(within(modal).getByText("Containers in firmware update")).toBeInTheDocument();
    expect(within(modal).getByText("Container", { selector: "th *, th" })).toBeInTheDocument();
    expect(within(modal).getByText("All containers")).toBeInTheDocument();
    expect(modal).toHaveTextContent("2 containers in this update");
    expect(modal).not.toHaveTextContent(/\bminers?\b/i);
  });

  it("keeps miner wording for a miner model's update", async () => {
    const props = propsFor();
    render(<RolloutMinersModal {...props} />);

    await screen.findByText("Failed rig");
    const modal = screen.getByTestId("rollout-miners-modal");
    expect(within(modal).getByText("Miners in firmware update")).toBeInTheDocument();
    expect(within(modal).getByText("All miners")).toBeInTheDocument();
    expect(modal).toHaveTextContent("2 miners in this update");
  });
});

describe("rollout miner detail loading", () => {
  it.each([
    RolloutCancelReason.CANCELED_REMAINING,
    RolloutCancelReason.SUPERSEDED,
    RolloutCancelReason.ROLLED_BACK,
    RolloutCancelReason.CLEARED,
  ])("shows canceled unfinished work without active progress for reason %s", async (cancelReason) => {
    const props = propsFor();
    const devices = [RolloutDevicePhase.QUEUED, RolloutDevicePhase.IN_PROGRESS, RolloutDevicePhase.RETRYING].map(
      (phase, attempts) =>
        create(RolloutDeviceSchema, {
          deviceIdentifier: `unfinished-${phase}`,
          phase,
          attempts,
          lastError: cancelReason === RolloutCancelReason.CANCELED_REMAINING ? "Update canceled by operator" : "",
          online: true,
        }),
    );
    props.listRolloutDevices.mockResolvedValue(devices);
    render(
      <RolloutMinersModal {...props} rollout={{ ...props.rollout, status: RolloutStatus.CANCELED, cancelReason }} />,
    );

    await screen.findByText(devices[0].deviceIdentifier);
    expect(screen.getByText(`${props.rollout.channelName}, Proto Rig`)).toBeInTheDocument();
    for (const device of devices) {
      const row = screen.getByText(device.deviceIdentifier).closest("tr")!;
      expect(within(row).getByText("Canceled")).toBeInTheDocument();
      expect(within(row).getByTitle("Proto Rig")).toBeInTheDocument();
      expect(within(row).queryByText(/Queued|Retrying|Verifying|Updating firmware/)).not.toBeInTheDocument();
      expect(row.querySelector(".animate-spin")).toBeNull();
      if (device.lastError) expect(within(row).getByText(device.lastError)).toBeInTheDocument();
      if (device.attempts > 0) {
        expect(within(row).getByText("Any update command already sent may still finish.")).toBeInTheDocument();
      }
    }
  });

  it("preserves completed, failed, excluded and skipped outcomes in a canceled update", async () => {
    const props = propsFor();
    const outcomes = [
      { phase: RolloutDevicePhase.DONE, label: `Updated to ${props.rollout.firmwareVersion}` },
      { phase: RolloutDevicePhase.FAILED, label: "Failed", lastError: "Install failed" },
      { phase: RolloutDevicePhase.EXCLUDED, label: "Excluded (left the channel)" },
      { phase: RolloutDevicePhase.SKIPPED, label: "Skipped", skipNote: "Kept on current version" },
    ];
    props.listRolloutDevices.mockResolvedValue(
      outcomes.map((outcome) =>
        create(RolloutDeviceSchema, { ...outcome, deviceIdentifier: `settled-${outcome.phase}`, online: true }),
      ),
    );
    render(<RolloutMinersModal {...props} rollout={{ ...props.rollout, status: RolloutStatus.CANCELED }} />);
    await screen.findByText(`settled-${outcomes[0].phase}`);
    for (const outcome of outcomes) {
      const row = screen.getByText(`settled-${outcome.phase}`).closest("tr")!;
      expect(within(row).getByText(outcome.label)).toBeInTheDocument();
      expect(within(row).queryByText("Canceled")).not.toBeInTheDocument();
      if (outcome.lastError) expect(within(row).getByText(outcome.lastError)).toBeInTheDocument();
      if (outcome.skipNote) expect(within(row).getByText(outcome.skipNote)).toBeInTheDocument();
    }
  });

  it("keeps queued and in-flight progress for active updates", async () => {
    const props = propsFor();
    props.listRolloutDevices.mockResolvedValue(
      [RolloutDevicePhase.QUEUED, RolloutDevicePhase.IN_PROGRESS, RolloutDevicePhase.RETRYING].map((phase, attempts) =>
        create(RolloutDeviceSchema, { deviceIdentifier: `active-${phase}`, phase, attempts, online: true }),
      ),
    );
    render(<RolloutMinersModal {...props} />);
    expect(await screen.findByText("Queued")).toBeInTheDocument();
    expect(screen.getByText("Updating firmware")).toBeInTheDocument();
    expect(screen.getByText("Retrying (attempt 2)")).toBeInTheDocument();
    expect(screen.queryByText("Canceled")).not.toBeInTheDocument();
  });

  it.each(["", "Leave this miner on its current firmware"])(
    "shows skipped miners as settled with their optional note: %s",
    async (skipNote) => {
      const props = propsFor();
      props.listRolloutDevices.mockResolvedValue([
        create(RolloutDeviceSchema, {
          deviceIdentifier: "skipped-rig",
          phase: RolloutDevicePhase.SKIPPED,
          firmwareVersion: "previous-version",
          online: true,
          skipNote,
        }),
      ]);
      render(<RolloutMinersModal {...props} />);

      expect(await screen.findByText("Skipped")).toBeInTheDocument();
      expect(screen.queryByText(/Queued/)).not.toBeInTheDocument();
      if (skipNote) expect(screen.getByText(skipNote)).toHaveClass("text-text-primary-50");
    },
  );

  it.each(["constructor", "toString", "__proto__"])(
    "uses only stored display names for identifier %s",
    async (deviceIdentifier) => {
      const props = propsFor();
      props.listRolloutDevices.mockResolvedValue([create(RolloutDeviceSchema, { ...done, deviceIdentifier })]);
      const { rerender } = render(<RolloutMinersModal {...props} minerNames={{}} />);
      expect(await screen.findByText(deviceIdentifier)).toHaveAttribute("title", deviceIdentifier);

      rerender(<RolloutMinersModal {...props} minerNames={Object.fromEntries([[deviceIdentifier, "Named miner"]])} />);
      expect(screen.getByText("Named miner")).toHaveAttribute("title", "Named miner");
      expect(screen.queryByText(deviceIdentifier)).not.toBeInTheDocument();
      expect(props.listRolloutDevices).toHaveBeenCalledOnce();
    },
  );

  it("finishes slow scans across summary polls and preserves filtering and names during the trailing refresh", async () => {
    const first = createDeferred<RolloutDevice[]>();
    const second = createDeferred<RolloutDevice[]>();
    const props = propsFor();
    props.listRolloutDevices.mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise);
    const { rerender } = render(<RolloutMinersModal {...props} initialFilter="failed" />);
    let polledRollout = props.rollout;
    for (let poll = 0; poll < 4; poll += 1) {
      polledRollout = { ...props.rollout };
      rerender(<RolloutMinersModal {...props} rollout={polledRollout} initialFilter="failed" />);
    }
    expect(props.listRolloutDevices).toHaveBeenCalledExactlyOnceWith(props.rollout.id, expect.any(AbortSignal));
    expect(props.listRolloutDevices.mock.calls[0][1]?.aborted).toBe(false);
    await act(async () => first.resolve([failed, done]));
    expect(screen.getByText("Failed rig")).toBeInTheDocument();
    expect(screen.queryByText("Updated rig")).not.toBeInTheDocument();
    expect(screen.getByText("1 miner failed to update")).toBeInTheDocument();
    expect(props.listRolloutDevices).toHaveBeenCalledTimes(2);

    rerender(
      <RolloutMinersModal
        {...props}
        rollout={polledRollout}
        initialFilter="failed"
        minerNames={{ ...props.minerNames, "failed-rig": "Renamed rig" }}
      />,
    );
    expect(screen.getByText("Renamed rig")).toBeInTheDocument();
    fireEvent.mouseDown(screen.getByRole("button", { name: "All miners" }));
    expect(screen.getByText("Updated rig")).toBeInTheDocument();
    expect(props.listRolloutDevices).toHaveBeenCalledTimes(2);
    await act(async () => second.resolve([done]));
    expect(screen.queryByText("Renamed rig")).not.toBeInTheDocument();
    expect(screen.getByText("Updated rig")).toBeInTheDocument();
    expect(props.listRolloutDevices).toHaveBeenCalledTimes(2);
  });

  it("shows an initial failure instead of an empty success, and permits a retry that returns no miners", async () => {
    const retry = createDeferred<RolloutDevice[]>();
    const props = propsFor();
    props.listRolloutDevices
      .mockRejectedValueOnce(new Error("Device list unavailable"))
      .mockReturnValueOnce(retry.promise);
    render(<RolloutMinersModal {...props} />);
    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn't load miners");
    expect(screen.getByRole("alert")).toHaveTextContent("Device list unavailable");
    expect(screen.queryByText("No miners to show.")).not.toBeInTheDocument();
    expect(screen.queryByText("No miners failed.")).not.toBeInTheDocument();
    expect(screen.queryByText("Loading miners…")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(screen.getByRole("button", { name: "Retrying..." })).toBeInTheDocument();
    expect(props.listRolloutDevices).toHaveBeenCalledTimes(2);
    await act(async () => retry.resolve([]));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(screen.getByText("No miners to show.")).toBeInTheDocument();
  });

  it("retains complete rows and the selected filter after a refresh deadline, then recovers through Retry", async () => {
    const props = propsFor();
    const { rerender } = render(<RolloutMinersModal {...props} initialFilter="failed" />);
    await screen.findByText("Failed rig");
    props.listRolloutDevices.mockRejectedValueOnce(new ConnectError("Device read timed out", Code.DeadlineExceeded));
    rerender(<RolloutMinersModal {...props} rollout={{ ...props.rollout }} initialFilter="failed" />);
    expect(await screen.findByRole("alert")).toHaveTextContent("Showing the last loaded data");
    expect(screen.getByRole("alert")).toHaveTextContent("Device read timed out");
    expect(screen.getByText("Failed rig")).toBeInTheDocument();
    expect(screen.queryByText("Updated rig")).not.toBeInTheDocument();
    const retry = createDeferred<RolloutDevice[]>();
    props.listRolloutDevices.mockReturnValueOnce(retry.promise);
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(screen.getByRole("alert")).toHaveAttribute("aria-busy", "true");
    expect(screen.getByText("Failed rig")).toBeInTheDocument();
    await act(async () => retry.resolve([done]));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(screen.queryByText("Failed rig")).not.toBeInTheDocument();
    expect(screen.queryByText("Updated rig")).not.toBeInTheDocument();
    expect(screen.getByText("No miners failed.")).toBeInTheDocument();
    expect(props.listRolloutDevices).toHaveBeenCalledTimes(3);
  });

  it.each(["Done", "Escape"])("aborts pending and queued scans immediately when dismissed with %s", async (dismiss) => {
    const pending = createDeferred<RolloutDevice[]>();
    const props = propsFor();
    props.listRolloutDevices.mockReturnValueOnce(pending.promise);
    const { rerender } = render(<RolloutMinersModal {...props} />);
    rerender(<RolloutMinersModal {...props} rollout={{ ...props.rollout }} />);
    const signal = props.listRolloutDevices.mock.calls[0][1]!;
    if (dismiss === "Done") fireEvent.click(screen.getByRole("button", { name: "Done" }));
    else fireEvent.keyDown(document, { key: "Escape" });
    expect(signal.aborted).toBe(true);
    expect(props.onClose).toHaveBeenCalledOnce();
    await act(async () => pending.resolve([failed]));
    expect(props.listRolloutDevices).toHaveBeenCalledOnce();
    expect(screen.queryByText("Failed rig")).not.toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("hides the preceding rollout's rows and ignores its late failure when another rollout is selected", async () => {
    const props = propsFor();
    const { rerender } = render(<RolloutMinersModal {...props} />);
    await screen.findByText("Failed rig");
    const previous = createDeferred<RolloutDevice[]>();
    const current = createDeferred<RolloutDevice[]>();
    props.listRolloutDevices.mockReturnValueOnce(previous.promise).mockReturnValueOnce(current.promise);
    rerender(<RolloutMinersModal {...props} rollout={{ ...props.rollout }} />);
    const oldSignal = props.listRolloutDevices.mock.calls[1][1]!;
    const replacement = { ...props.rollout, id: 999n, model: "Different model" };
    rerender(<RolloutMinersModal {...props} rollout={replacement} />);
    expect(oldSignal.aborted).toBe(true);
    expect(screen.queryByText("Failed rig")).not.toBeInTheDocument();
    expect(screen.queryByText("Updated rig")).not.toBeInTheDocument();
    expect(props.listRolloutDevices).toHaveBeenLastCalledWith(999n, expect.any(AbortSignal));
    await act(async () => previous.reject(new Error("Old rollout failed")));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    await act(async () => current.resolve([done]));
    expect(screen.getByText("Updated rig")).toBeInTheDocument();
    expect(screen.getByText(`${replacement.channelName}, Proto Different model`)).toBeInTheDocument();
    expect(props.listRolloutDevices).toHaveBeenCalledTimes(3);
  });
});
