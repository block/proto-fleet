import type { ComponentProps } from "react";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import FindNodeMinersModal from "./FindNodeMinersModal";
import { useNodeDiscovery } from "./useNodeDiscovery";
import { DeviceClass } from "@/protoFleet/api/generated/common/v1/common_pb";
import { PairingStatus } from "@/protoFleet/api/generated/fleetmanagement/v1/fleetmanagement_pb";
import {
  DevicePairingResultSchema,
  FleetNodeDiscoveredDeviceSchema,
} from "@/protoFleet/api/generated/fleetnodeadmin/v1/fleetnodeadmin_pb";
import {
  FleetNodeEnrollmentStatus,
  FleetNodeHARole,
} from "@/protoFleet/api/generated/fleetnodeadmin/v1/fleetnodeadmin_pb";
import { DiscoverResponseSchema } from "@/protoFleet/api/generated/pairing/v1/pairing_pb";
import { createErrorWithCause } from "@/protoFleet/api/requestErrors";
import type { FleetNodeItem } from "@/protoFleet/api/useFleetNodes";
import { useFleetStore } from "@/protoFleet/store";
import { createDeferred } from "@/tests/deferred";

const listDiscovered = vi.hoisted(() => vi.fn());
const discoverOnNode = vi.hoisted(() => vi.fn());
const pairOnNode = vi.hoisted(() => vi.fn());

vi.mock("@/protoFleet/api/useFleetNodes", () => ({
  useFleetNodes: () => ({
    listFleetNodeDiscoveredDevices: listDiscovered,
    discoverOnFleetNode: discoverOnNode,
    pairDiscoveredDevicesOnFleetNode: pairOnNode,
  }),
}));

const node: FleetNodeItem = {
  fleetNodeId: "7",
  pendingEnrollmentId: null,
  name: "node-01",
  enrollmentStatus: FleetNodeEnrollmentStatus.CONFIRMED,
  identityFingerprint: "abcd1234abcd1234",
  commandProtocolUpgradeRequired: false,
  commandProtocolUpgradeRecommended: false,
  controlStreamConnected: true,
  discoveryCoverageDegraded: false,
  discoveryConfigReported: true,
  discoveryRanges: ["192.0.2.0/24"],
  pairedDeviceCount: 1,
  haRole: FleetNodeHARole.FLEET_NODE_HA_ROLE_UNSPECIFIED,
  haPeerNodeId: null,
  haPeerNodeName: "",
  haStandbyReady: false,
  haStatusReason: "",
  ipAddresses: [],
  version: "",
  enrolledBy: "",
  createdAt: new Date("2026-07-09T12:00:00Z"),
  lastSeenAt: new Date(),
};

const miner = create(FleetNodeDiscoveredDeviceSchema, {
  fleetNodeId: 7n,
  deviceIdentifier: "miner-2",
  ipAddress: "192.168.1.2",
  model: "Proto Rig",
});
const otherMiner = create(FleetNodeDiscoveredDeviceSchema, {
  fleetNodeId: 7n,
  deviceIdentifier: "miner-3",
  ipAddress: "192.168.1.3",
});

const Finder = (props: Partial<ComponentProps<typeof FindNodeMinersModal>>) => {
  const { scans, runDiscovery } = useNodeDiscovery();
  const current = props.node ?? node;
  return (
    <FindNodeMinersModal
      node={current}
      canPair
      blockedPairingIdentifiers={[]}
      settledPairingRevision={0}
      onDismiss={vi.fn()}
      onUpdated={vi.fn()}
      onPairingStarted={vi.fn()}
      onPairingCompleted={vi.fn()}
      onPairingSettledAfterDismiss={vi.fn()}
      scan={scans[current.fleetNodeId]}
      onRunDiscovery={() => void runDiscovery(current)}
      {...props}
    />
  );
};

const renderFinder = (props: Partial<ComponentProps<typeof FindNodeMinersModal>> = {}) => render(<Finder {...props} />);

const runDiscovery = async () => {
  const button = await screen.findByRole("button", { name: "Run discovery" });
  await waitFor(() => expect(button).toBeEnabled());
  fireEvent.click(button);
};

beforeEach(() => {
  useFleetStore.getState().auth.setPermissions(["fleetnode:read", "fleetnode:manage"]);
  listDiscovered.mockReset().mockResolvedValue({ devices: [miner], nextCursor: 0n });
  discoverOnNode.mockReset().mockResolvedValue(undefined);
  pairOnNode.mockReset().mockResolvedValue(undefined);
});

describe("FindNodeMinersModal", () => {
  it("reads stored devices without running discovery and preserves authentication recovery", async () => {
    const lastSeen = new Date("2026-12-01T13:15:00Z");
    listDiscovered.mockResolvedValue({
      devices: [{ ...miner, lastSeen: timestampFromDate(lastSeen), pairingStatus: "AUTHENTICATION_NEEDED" }],
      nextCursor: 0n,
    });
    renderFinder();
    expect(await screen.findByText("Stored devices on node-01")).toBeInTheDocument();
    expect(listDiscovered).toHaveBeenCalledExactlyOnceWith("7", 0n);
    fireEvent.click(screen.getByRole("button", { name: "Review device" }));
    const review = within(screen.getByRole("dialog", { name: "Review devices" }));
    expect(review.getByText("Authentication needed")).toBeInTheDocument();
    expect(review.getByText(lastSeen.toLocaleString())).toBeInTheDocument();
    expect(review.getByText("node-01")).toBeInTheDocument();
    expect(review.getByRole("checkbox", { name: "Select miner-2" })).toBeChecked();
    expect(discoverOnNode).not.toHaveBeenCalled();
    expect(pairOnNode).not.toHaveBeenCalled();
  });

  it("retries a failed candidate read without running discovery", async () => {
    listDiscovered.mockRejectedValueOnce(new Error("offline"));
    renderFinder();
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not load stored devices");
    expect(screen.queryByText(/No stored devices/)).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("button", { name: /Continue with/ })).toBeEnabled();
    expect(listDiscovered).toHaveBeenCalledTimes(2);
    expect(discoverOnNode).not.toHaveBeenCalled();
  });

  it("reports existing matches that do not appear in the stored candidate list", async () => {
    listDiscovered.mockResolvedValue({ devices: [], nextCursor: 0n });
    discoverOnNode.mockImplementation(async (_id, _request, update) => {
      update(create(DiscoverResponseSchema, { devices: [{ deviceIdentifier: "paired", alreadyPaired: true }] }));
    });
    renderFinder();
    await runDiscovery();
    expect(await screen.findByText("No new devices found")).toBeVisible();
    expect(screen.getByText("Already in Fleet")).toBeVisible();
    expect(screen.queryByTestId("add-miners-continue")).not.toBeInTheDocument();
    expect(pairOnNode).not.toHaveBeenCalled();
  });

  it("keeps authentication retries selectable even if the scan found an existing pairing", async () => {
    listDiscovered.mockResolvedValue({
      devices: [{ ...miner, pairingStatus: "AUTHENTICATION_NEEDED" }],
      nextCursor: 0n,
    });
    discoverOnNode.mockImplementation(async (_id, _request, update) => {
      update(create(DiscoverResponseSchema, { devices: [{ deviceIdentifier: "miner-2", alreadyPaired: true }] }));
    });
    renderFinder();
    await runDiscovery();
    await screen.findByRole("button", { name: "Rescan network" });
    expect(screen.queryByText("No new devices found")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Continue with 1 miner" }));
    expect(pairOnNode).toHaveBeenCalledExactlyOnceWith("7", ["miner-2"], undefined, expect.any(Function));
  });

  it("does not let a connected node with no ranges start discovery", async () => {
    renderFinder({ node: { ...node, discoveryRanges: [] } });
    await screen.findByText("Stored devices on node-01");
    const scan = screen.getByRole("button", { name: "Run discovery" });
    expect(scan).toBeDisabled();
    fireEvent.click(scan);
    expect(discoverOnNode).not.toHaveBeenCalled();
  });

  it("scans this Node's local subnet even when an upgrade is recommended", async () => {
    renderFinder({ node: { ...node, commandProtocolUpgradeRecommended: true } });
    await runDiscovery();

    await waitFor(() => expect(discoverOnNode).toHaveBeenCalledTimes(1));
    expect(discoverOnNode.mock.calls[0][0]).toBe("7");
    expect(discoverOnNode.mock.calls[0][1].mode).toMatchObject({
      case: "networkScan",
      value: { useFleetNodeLocalSubnet: true, target: "" },
    });
    expect(await screen.findByRole("button", { name: "Continue with 1 miner" })).toBeInTheDocument();
  });

  it("lets operators without pairing permission scan without add controls", async () => {
    discoverOnNode.mockImplementation(async (_id, _request, update) => {
      update(create(DiscoverResponseSchema, { devices: [{ deviceIdentifier: "miner-2" }] }));
    });
    renderFinder({ canPair: false });
    await runDiscovery();
    expect(await screen.findByText(/1 miner found on your network/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Continue with/ })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Review device" }));
    expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Select all" })).not.toBeInTheDocument();
    expect(pairOnNode).not.toHaveBeenCalled();
  });

  it("rescans this Node and refreshes its discoveries", async () => {
    listDiscovered
      .mockResolvedValueOnce({ devices: [miner], nextCursor: 0n })
      .mockResolvedValueOnce({ devices: [miner], nextCursor: 0n })
      .mockResolvedValueOnce({ devices: [otherMiner], nextCursor: 0n });
    renderFinder();

    await runDiscovery();
    fireEvent.click(await screen.findByRole("button", { name: "Rescan network" }));

    await waitFor(() => expect(listDiscovered).toHaveBeenCalledTimes(3));
    fireEvent.click(screen.getByRole("button", { name: "Continue with 1 miner" }));
    expect(pairOnNode).toHaveBeenCalledWith("7", ["miner-3"], undefined, expect.any(Function));
    expect(discoverOnNode).toHaveBeenCalledTimes(2);
  });

  it("loads miners saved by a scan even when its stream fails", async () => {
    listDiscovered
      .mockResolvedValueOnce({ devices: [], nextCursor: 0n })
      .mockResolvedValueOnce({ devices: [miner], nextCursor: 0n });
    discoverOnNode.mockRejectedValue(new Error("Scan disconnected"));
    renderFinder();
    await runDiscovery();

    expect(await screen.findByRole("button", { name: "Continue with 1 miner" })).toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent("Scan disconnected");
    expect(screen.getByRole("button", { name: "Rescan network" })).toBeEnabled();
  });

  it("waits for a delayed controller and the final candidate read before pairing a CT1", async () => {
    const first = create(FleetNodeDiscoveredDeviceSchema, {
      deviceClass: DeviceClass.CONTAINER,
      deviceIdentifier: "ct1",
      ipAddress: "192.0.2.10",
    });
    const last = create(FleetNodeDiscoveredDeviceSchema, {
      deviceClass: first.deviceClass,
      deviceIdentifier: first.deviceIdentifier,
      ipAddress: first.ipAddress,
      endpoints: [{ host: "192.0.2.10" }, { host: "192.0.2.11" }],
    });
    const secondController = createDeferred();
    const read = createDeferred<{ devices: (typeof first)[]; nextCursor: bigint }>();
    listDiscovered.mockResolvedValueOnce({ devices: [first], nextCursor: 0n }).mockReturnValueOnce(read.promise);
    discoverOnNode.mockImplementation(async (_id, _request, update) => {
      update(create(DiscoverResponseSchema, { devices: [{ deviceIdentifier: "ct1" }], warning: "Range timed out" }));
      await secondController.promise;
      update(create(DiscoverResponseSchema, { devices: [{ deviceIdentifier: "ct1" }] }));
    });
    renderFinder();
    await runDiscovery();

    const proceed = () => screen.getByTestId("add-miners-continue");
    expect(proceed()).toBeDisabled();
    fireEvent.click(proceed());
    expect(pairOnNode).not.toHaveBeenCalled();
    await act(async () => secondController.resolve());
    expect(proceed()).toBeDisabled();
    fireEvent.click(proceed());
    expect(pairOnNode).not.toHaveBeenCalled();
    await act(async () => read.resolve({ devices: [last], nextCursor: 0n }));

    expect(screen.getByRole("alert")).toHaveTextContent("Range timed out");
    expect(screen.getByRole("button", { name: "Rescan network" })).toBeEnabled();
    fireEvent.click(screen.getByRole("button", { name: "Review device" }));
    expect(screen.getByText("192.0.2.10")).toBeInTheDocument();
    expect(screen.getByText("192.0.2.11")).toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: "Select ct1" })).toBeChecked();
    fireEvent.click(screen.getByRole("button", { name: "Done" }));
    expect(proceed()).toBeEnabled();
    fireEvent.click(proceed());
    expect(pairOnNode).toHaveBeenCalledExactlyOnceWith("7", ["ct1"], undefined, expect.any(Function));
  });

  it("pairs only miners chosen in the shared selection dialog", async () => {
    listDiscovered.mockResolvedValue({ devices: [miner, otherMiner], nextCursor: 0n });
    renderFinder();

    fireEvent.click(await screen.findByRole("button", { name: "Choose miners" }));
    fireEvent.click(screen.getByRole("checkbox", { name: "Select miner-3" }));
    fireEvent.click(screen.getByRole("button", { name: "Done" }));
    fireEvent.click(screen.getByRole("button", { name: "Continue with 1 miner" }));

    await waitFor(() => expect(pairOnNode).toHaveBeenCalledWith("7", ["miner-2"], undefined, expect.any(Function)));
  });

  it("releases reported miners but keeps unreported miners blocked after a stream failure", async () => {
    listDiscovered.mockResolvedValue({ devices: [miner, otherMiner], nextCursor: 0n });
    pairOnNode.mockImplementation(async (_id, _ids, _credentials, onResults) => {
      onResults([
        create(DevicePairingResultSchema, {
          deviceIdentifier: "miner-2",
          pairingStatus: PairingStatus.AUTHENTICATION_NEEDED,
        }),
      ]);
      throw new Error("Pair result stream disconnected");
    });
    const onPairingStarted = vi.fn();
    const onPairingCompleted = vi.fn();
    renderFinder({ onPairingStarted, onPairingCompleted });

    fireEvent.click(await screen.findByRole("button", { name: "Continue with 2 miners" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Pair result stream disconnected");
    expect(onPairingStarted).toHaveBeenCalledWith(["miner-2", "miner-3"]);
    expect(onPairingCompleted).toHaveBeenCalledWith(["miner-2"]);
    expect(onPairingCompleted).toHaveBeenCalledTimes(1);
  });

  it("dismisses after every selected miner is reported paired", async () => {
    listDiscovered.mockResolvedValue({ devices: [miner, otherMiner], nextCursor: 0n });
    pairOnNode.mockImplementation(async (_id, _ids, _credentials, onResults) => {
      onResults([
        create(DevicePairingResultSchema, { deviceIdentifier: "miner-2", pairingStatus: PairingStatus.PAIRED }),
        create(DevicePairingResultSchema, { deviceIdentifier: "miner-3", pairingStatus: PairingStatus.PAIRED }),
      ]);
    });
    const onDismiss = vi.fn();
    const onPairingCompleted = vi.fn();
    renderFinder({ onDismiss, onPairingCompleted });

    fireEvent.click(await screen.findByRole("button", { name: "Continue with 2 miners" }));

    await waitFor(() => expect(onDismiss).toHaveBeenCalledTimes(1));
    expect(onPairingCompleted).toHaveBeenCalledWith(["miner-2", "miner-3"]);
    expect(onPairingCompleted).toHaveBeenCalledTimes(1);
  });

  it("keeps the finder open when a completed stream has authentication-needed and unreported miners", async () => {
    listDiscovered.mockResolvedValue({ devices: [miner, otherMiner], nextCursor: 0n });
    pairOnNode.mockImplementation(async (_id, _ids, _credentials, onResults) => {
      onResults([
        create(DevicePairingResultSchema, {
          deviceIdentifier: "miner-2",
          pairingStatus: PairingStatus.AUTHENTICATION_NEEDED,
        }),
      ]);
    });
    const onDismiss = vi.fn();
    const onPairingCompleted = vi.fn();
    renderFinder({ onDismiss, onPairingCompleted });

    fireEvent.click(await screen.findByRole("button", { name: "Continue with 2 miners" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Some pairing results need attention");
    expect(onDismiss).not.toHaveBeenCalled();
    expect(onPairingCompleted).toHaveBeenCalledWith(["miner-2"]);
    expect(onPairingCompleted).toHaveBeenCalledTimes(1);
  });

  it("keeps synthetic FAILED pairing results blocked after a stream failure", async () => {
    pairOnNode.mockImplementation(async (_id, _ids, _credentials, onResults) => {
      onResults([
        create(DevicePairingResultSchema, {
          deviceIdentifier: "miner-2",
          pairingStatus: PairingStatus.FAILED,
          error: "device was not paired before the batch completed (timed out or truncated); retry",
        }),
      ]);
      throw new Error("Node control stream disconnected");
    });
    const onPairingStarted = vi.fn();
    const onPairingCompleted = vi.fn();
    renderFinder({ onPairingStarted, onPairingCompleted });

    fireEvent.click(await screen.findByRole("button", { name: "Continue with 1 miner" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Node control stream disconnected");
    expect(onPairingStarted).toHaveBeenCalledWith(["miner-2"]);
    expect(onPairingCompleted).not.toHaveBeenCalled();
  });

  it("keeps later pages visible after a late pairing result refresh", async () => {
    const refreshedMiner = create(FleetNodeDiscoveredDeviceSchema, {
      fleetNodeId: 7n,
      deviceIdentifier: "miner-4",
      ipAddress: "192.168.1.4",
      model: "Proto Rig",
    });
    let refreshed = false;
    const refreshedPageLoaded = vi.fn();
    listDiscovered.mockImplementation(async (_nodeId, cursor = 0n) => {
      if (cursor === 0n) return { devices: [miner], nextCursor: 42n };
      if (refreshed) {
        refreshedPageLoaded();
        return { devices: [refreshedMiner], nextCursor: 0n };
      }
      return { devices: [otherMiner], nextCursor: 0n };
    });
    const props = {
      node,
      canPair: true,
      blockedPairingIdentifiers: [],
      onDismiss: vi.fn(),
      onUpdated: vi.fn(),
      onPairingStarted: vi.fn(),
      onPairingCompleted: vi.fn(),
      onPairingSettledAfterDismiss: vi.fn(),
      onRunDiscovery: vi.fn(),
    };
    const { rerender } = render(<FindNodeMinersModal {...props} settledPairingRevision={0} />);

    await screen.findByRole("button", { name: "Continue with 1 miner" });
    fireEvent.click(screen.getByRole("button", { name: "Load next 100" }));
    expect(await screen.findByRole("button", { name: "Continue with 2 miners" })).toBeInTheDocument();
    refreshed = true;
    rerender(<FindNodeMinersModal {...props} settledPairingRevision={1} />);

    await waitFor(() => expect(refreshedPageLoaded).toHaveBeenCalled());
    fireEvent.click(screen.getByRole("button", { name: "Choose miners" }));
    expect(await screen.findByText("192.168.1.4")).toBeInTheDocument();
    expect(screen.queryByText("192.168.1.3")).not.toBeInTheDocument();
  });

  it("releases retry blocks after definitive pre-dispatch rejection", async () => {
    pairOnNode.mockImplementation(async (_id, _ids, _credentials, onResults) => {
      onResults([
        create(DevicePairingResultSchema, {
          deviceIdentifier: "miner-2",
          pairingStatus: PairingStatus.FAILED,
        }),
      ]);
      throw createErrorWithCause(
        "fleet node has no active control stream",
        new ConnectError("fleet node has no active control stream", Code.FailedPrecondition),
      );
    });
    const onPairingCompleted = vi.fn();
    renderFinder({ onPairingCompleted });

    fireEvent.click(await screen.findByRole("button", { name: "Continue with 1 miner" }));

    await waitFor(() => expect(onPairingCompleted).toHaveBeenCalledWith(["miner-2"]));
  });

  it("releases retry blocks when the Node rejects a busy pairing command", async () => {
    pairOnNode.mockImplementation(async (_id, _ids, _credentials, onResults) => {
      onResults([
        create(DevicePairingResultSchema, {
          deviceIdentifier: "miner-2",
          pairingStatus: PairingStatus.FAILED,
        }),
      ]);
      throw createErrorWithCause(
        "fleet node is busy with another command; retry shortly: busy",
        new ConnectError("fleet node is busy with another command; retry shortly: busy", Code.ResourceExhausted),
      );
    });
    const onPairingCompleted = vi.fn();
    renderFinder({ onPairingCompleted });

    fireEvent.click(await screen.findByRole("button", { name: "Continue with 1 miner" }));

    await waitFor(() => expect(onPairingCompleted).toHaveBeenCalledWith(["miner-2"]));
  });

  it("keeps the original pairing error and result when refreshing fails", async () => {
    pairOnNode.mockImplementation(async (_id, _ids, _credentials, onResults) => {
      onResults([
        create(DevicePairingResultSchema, { deviceIdentifier: "miner-2", pairingStatus: PairingStatus.PAIRED }),
      ]);
      throw new Error("Pair result stream disconnected");
    });
    const onPairingCompleted = vi.fn();
    renderFinder({ onPairingCompleted });

    await screen.findByRole("button", { name: "Continue with 1 miner" });
    listDiscovered.mockRejectedValueOnce(new Error("Refresh failed"));
    fireEvent.click(screen.getByRole("button", { name: "Continue with 1 miner" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Pair result stream disconnected");
    expect(screen.getByText("miner-2: PAIRED")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Continue with 1 miner" })).not.toBeInTheDocument();
    expect(onPairingCompleted).toHaveBeenCalledWith(["miner-2"]);
  });
});
