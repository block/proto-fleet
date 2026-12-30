import type { ReactNode } from "react";
import { MemoryRouter } from "react-router-dom";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import NodesPage from "./NodesPage";
import { DeviceClass } from "@/protoFleet/api/generated/common/v1/common_pb";
import { PairingStatus } from "@/protoFleet/api/generated/fleetmanagement/v1/fleetmanagement_pb";
import {
  DevicePairingResultSchema,
  FleetNodeDeviceSummarySchema,
  FleetNodeDiscoveredDeviceSchema,
  FleetNodeEnrollmentStatus,
  FleetNodeHARole,
} from "@/protoFleet/api/generated/fleetnodeadmin/v1/fleetnodeadmin_pb";
import { DiscoverResponseSchema } from "@/protoFleet/api/generated/pairing/v1/pairing_pb";
import type { FleetNodeItem } from "@/protoFleet/api/useFleetNodes";
import { POLL_INTERVAL_MS } from "@/protoFleet/constants/polling";
import type { ColConfig, ColTitles, ListAction, ListActionValue } from "@/shared/components/List/types";
import { pushToast } from "@/shared/features/toaster";
import { copyToClipboard } from "@/shared/utils/utility";
import { createDeferred } from "@/tests/deferred";

const permissionsMock = vi.hoisted(() => ({ current: [] as string[] }));
const listFleetNodesMock = vi.hoisted(() => vi.fn());
const revokeFleetNodeMock = vi.hoisted(() => vi.fn());
const listFleetNodeDevicesMock = vi.hoisted(() => vi.fn());
const listFleetNodeDiscoveredDevicesMock = vi.hoisted(() => vi.fn());
const discoverOnFleetNodeMock = vi.hoisted(() => vi.fn());
const pairDiscoveredDevicesOnFleetNodeMock = vi.hoisted(() => vi.fn());

vi.mock("@/protoFleet/store", () => ({
  useHasPermission: (permission: string) => permissionsMock.current.includes(permission),
  usePermissions: () => permissionsMock.current,
}));

vi.mock("@/protoFleet/api/useFleetNodes", () => ({
  useFleetNodes: () => ({
    listFleetNodes: listFleetNodesMock,
    createEnrollmentCode: vi.fn(),
    confirmFleetNode: vi.fn(),
    revokeFleetNode: revokeFleetNodeMock,
    listFleetNodeDevices: listFleetNodeDevicesMock,
    listFleetNodeDiscoveredDevices: listFleetNodeDiscoveredDevicesMock,
    discoverOnFleetNode: discoverOnFleetNodeMock,
    pairDiscoveredDevicesOnFleetNode: pairDiscoveredDevicesOnFleetNodeMock,
  }),
}));

vi.mock("@/protoFleet/features/settings/components/Nodes/EnrollNodeModal", () => ({
  default: ({ open, resumeNode }: { open: boolean; resumeNode?: FleetNodeItem | null }) =>
    open ? (
      <div data-testid="enroll-node-modal">{resumeNode ? `Resume ${resumeNode.name}` : "New enrollment"}</div>
    ) : null,
}));

vi.mock("@/shared/components/List", () => {
  const resolveActionValue = <Value,>(
    value: ListActionValue<FleetNodeItem, Value> | undefined,
    item: FleetNodeItem,
  ): Value | undefined => (typeof value === "function" ? (value as (item: FleetNodeItem) => Value)(item) : value);

  return {
    default: ({
      items,
      noDataElement,
      actions,
      onRowClick,
      activeCols,
      colConfig,
      colTitles,
    }: {
      items: FleetNodeItem[];
      noDataElement?: ReactNode;
      actions?: ListAction<FleetNodeItem>[];
      onRowClick?: (node: FleetNodeItem) => void;
      activeCols: string[];
      colConfig: ColConfig<FleetNodeItem, string, string>;
      colTitles: ColTitles<string>;
    }) => (
      <div data-testid="nodes-list">
        {activeCols.map((column) => (
          <span key={column}>{colTitles[column]}</span>
        ))}
        {items.length === 0
          ? noDataElement
          : items.map((node) => (
              <div key={node.fleetNodeId}>
                {activeCols.map((column) => (
                  <div key={column}>{colConfig[column]?.component?.(node, [])}</div>
                ))}
                {onRowClick ? (
                  <button type="button" onClick={() => onRowClick(node)}>
                    View {node.name}
                  </button>
                ) : null}
                {actions?.map((action, index) => {
                  if (resolveActionValue(action.hidden, node)) {
                    return null;
                  }

                  const title = resolveActionValue(action.title, node);
                  return (
                    <button key={`${title}-${index}`} type="button" onClick={() => action.actionHandler(node)}>
                      {title}
                    </button>
                  );
                })}
              </div>
            ))}
      </div>
    ),
  };
});

vi.mock("@/shared/features/toaster", () => ({
  pushToast: vi.fn(),
  STATUSES: { error: "error", success: "success" },
}));

vi.mock("@/shared/utils/utility", async () => {
  const actual = await vi.importActual<typeof import("@/shared/utils/utility")>("@/shared/utils/utility");
  return { ...actual, copyToClipboard: vi.fn() };
});

const mockCopyToClipboard = vi.mocked(copyToClipboard);
const mockPushToast = vi.mocked(pushToast);

const confirmedNode: FleetNodeItem = {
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
  pairedDeviceCount: 0,
  haRole: FleetNodeHARole.FLEET_NODE_HA_ROLE_UNSPECIFIED,
  haPeerNodeId: null,
  haPeerNodeName: "",
  haStandbyReady: false,
  haStatusReason: "",
  ipAddresses: [],
  version: "",
  enrolledBy: "",
  createdAt: new Date("2026-07-09T12:00:00Z"),
  lastSeenAt: new Date("2026-07-09T12:01:00Z"),
};

const awaitingNode: FleetNodeItem = {
  ...confirmedNode,
  pendingEnrollmentId: "11",
  name: "node-pending",
  enrollmentStatus: FleetNodeEnrollmentStatus.AWAITING_CONFIRMATION,
};

const renderNodesPage = () =>
  render(
    <MemoryRouter>
      <NodesPage />
    </MemoryRouter>,
  );

const openNodeRevoke = async (name = "node-01") => {
  fireEvent.click(screen.getByRole("button", { name: `View ${name}` }));
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Revoke" }));
  });
};

describe("NodesPage", () => {
  it("shows effective discovery ranges only while connected", async () => {
    permissionsMock.current = ["fleetnode:read"];
    listFleetNodesMock.mockResolvedValue([
      {
        ...confirmedNode,
        controlStreamConnected: true,
        discoveryConfigReported: true,
        discoveryRanges: ["10.0.0.1-10.0.15.254"],
      },
    ]);
    renderNodesPage();
    expect(await screen.findByText("10.0.0.1-10.0.15.254")).toBeVisible();
  });

  it("hides stale discovery ranges while the node is disconnected", async () => {
    permissionsMock.current = ["fleetnode:read"];
    listFleetNodesMock.mockResolvedValue([
      {
        ...confirmedNode,
        controlStreamConnected: false,
        discoveryConfigReported: true,
        discoveryRanges: ["10.0.0.1-10.0.15.254"],
      },
    ]);
    renderNodesPage();
    const label = await screen.findByText("Unavailable");
    expect(label).not.toHaveAttribute("title");
    expect(screen.queryByText("10.0.0.1-10.0.15.254")).not.toBeInTheDocument();
  });

  it("asks for an upgrade when a connected node has not reported ranges", async () => {
    permissionsMock.current = ["fleetnode:read"];
    listFleetNodesMock.mockResolvedValue([{ ...confirmedNode, discoveryConfigReported: false }]);
    renderNodesPage();
    const label = await screen.findByText("Upgrade node to report ranges");
    expect(label).not.toHaveAttribute("title");
  });

  it("shows when a connected node reports no ranges", async () => {
    permissionsMock.current = ["fleetnode:read"];
    listFleetNodesMock.mockResolvedValue([
      { ...confirmedNode, controlStreamConnected: true, discoveryConfigReported: true, discoveryRanges: [] },
    ]);
    renderNodesPage();
    expect(await screen.findByText("Not configured")).toBeVisible();
  });

  it("flags differing HA ranges only for a connected node that reported them", async () => {
    permissionsMock.current = ["fleetnode:read"];
    listFleetNodesMock.mockResolvedValue([
      {
        ...confirmedNode,
        controlStreamConnected: true,
        discoveryConfigReported: true,
        discoveryConfigMismatch: true,
        discoveryRanges: ["10.0.0.1-10.0.15.254"],
      },
    ]);
    renderNodesPage();
    expect(await screen.findByText("HA ranges differ: 10.0.0.1-10.0.15.254")).toBeVisible();
  });

  it.each([
    ["disconnected", { controlStreamConnected: false, discoveryConfigReported: true }, "Unavailable"],
    [
      "not reporting ranges",
      { controlStreamConnected: true, discoveryConfigReported: false },
      "Upgrade node to report ranges",
    ],
  ])("omits the HA ranges prefix while a mismatched node is %s", async (_state, overrides, label) => {
    permissionsMock.current = ["fleetnode:read"];
    listFleetNodesMock.mockResolvedValue([{ ...confirmedNode, ...overrides, discoveryConfigMismatch: true }]);
    renderNodesPage();
    expect(await screen.findByText(label)).toBeVisible();
    expect(screen.queryByText(/HA ranges differ/)).not.toBeInTheDocument();
  });

  afterEach(() => vi.useRealTimers());
  beforeEach(() => {
    permissionsMock.current = ["fleetnode:read", "fleetnode:manage"];
    listFleetNodesMock.mockReset();
    listFleetNodesMock.mockResolvedValue([confirmedNode]);
    revokeFleetNodeMock.mockReset();
    revokeFleetNodeMock.mockResolvedValue(undefined);
    listFleetNodeDevicesMock.mockReset();
    listFleetNodeDevicesMock.mockResolvedValue([]);
    listFleetNodeDiscoveredDevicesMock.mockReset();
    listFleetNodeDiscoveredDevicesMock.mockResolvedValue({ devices: [], nextCursor: 0n });
    discoverOnFleetNodeMock.mockReset();
    discoverOnFleetNodeMock.mockResolvedValue(undefined);
    pairDiscoveredDevicesOnFleetNodeMock.mockReset();
    pairDiscoveredDevicesOnFleetNodeMock.mockResolvedValue(undefined);
    mockCopyToClipboard.mockReset();
    mockCopyToClipboard.mockResolvedValue(undefined);
    mockPushToast.mockClear();
  });

  it("copies the node's first IP address and confirms with a toast", async () => {
    listFleetNodesMock.mockResolvedValue([{ ...confirmedNode, ipAddresses: ["192.168.1.7", "fd00::7"] }]);
    renderNodesPage();

    expect(await screen.findByText("192.168.1.7 +1")).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "Copy IP address 192.168.1.7" }));

    await waitFor(() =>
      expect(mockPushToast).toHaveBeenCalledWith({ message: "IP address copied to clipboard", status: "success" }),
    );
    expect(mockCopyToClipboard).toHaveBeenCalledWith("192.168.1.7");
    expect(screen.queryByTestId("node-details-modal")).not.toBeInTheDocument();
  });

  it("reports an error toast when copying the IP address fails", async () => {
    mockCopyToClipboard.mockRejectedValue(new Error("copy failed"));
    listFleetNodesMock.mockResolvedValue([{ ...confirmedNode, ipAddresses: ["192.168.1.7"] }]);
    renderNodesPage();

    fireEvent.click(await screen.findByRole("button", { name: "Copy IP address 192.168.1.7" }));

    await waitFor(() =>
      expect(mockPushToast).toHaveBeenCalledWith({ message: "Failed to copy IP address", status: "error" }),
    );
  });

  it("offers no copy button for a node that has not reported an IP address", async () => {
    renderNodesPage();

    expect(await screen.findByText("node-01")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Copy IP address/ })).not.toBeInTheDocument();
  });

  it("flags a recommended upgrade beside the version while the connection stays Connected", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-07-09T12:01:30Z"));
    listFleetNodesMock.mockResolvedValue([
      { ...confirmedNode, version: "v0.6.2-internal.8", commandProtocolUpgradeRecommended: true },
    ]);
    renderNodesPage();

    expect(await screen.findByTitle("Upgrade recommended")).toHaveTextContent("v0.6.2-internal.8");
    expect(screen.getByText("Connected")).toBeVisible();
  });

  it("renders nodes for read-only users without management actions", async () => {
    permissionsMock.current = ["fleetnode:read"];

    renderNodesPage();

    expect(await screen.findByText("node-01")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Set up a node" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Confirm enrollment" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "View node-01" }));
    expect(screen.queryByRole("button", { name: "Revoke" })).not.toBeInTheDocument();
  });

  describe("paired devices", () => {
    const assigned = new Date("2026-08-02T09:15:00Z");
    const device = create(FleetNodeDeviceSummarySchema, {
      fleetNodeId: 7n,
      deviceId: 100n,
      deviceIdentifier: "rig:1&2",
      model: "R2",
      assignedAt: timestampFromDate(assigned),
    });

    beforeEach(() => {
      permissionsMock.current = ["fleetnode:read"];
      listFleetNodesMock.mockResolvedValue([{ ...confirmedNode, pairedDeviceCount: 1 }]);
      listFleetNodeDevicesMock.mockResolvedValue([device]);
    });

    afterEach(() => {
      expect(revokeFleetNodeMock).not.toHaveBeenCalled();
      expect(discoverOnFleetNodeMock).not.toHaveBeenCalled();
      expect(listFleetNodeDiscoveredDevicesMock).not.toHaveBeenCalled();
      expect(pairDiscoveredDevicesOnFleetNodeMock).not.toHaveBeenCalled();
    });

    it("opens a read-only list from the count without exposing inventory links to node-only readers", async () => {
      renderNodesPage();
      fireEvent.click(await screen.findByRole("button", { name: "View paired devices for node-01 (1)" }));
      const dialog = within(screen.getByRole("dialog", { name: "Paired devices for node-01" }));
      expect(await dialog.findByText("rig:1&2")).toBeVisible();
      expect(dialog.getByText("R2")).toBeVisible();
      expect(dialog.getByText("Assigned at")).toBeVisible();
      expect(dialog.getByText(assigned.toLocaleString())).toBeVisible();
      expect(dialog.queryByRole("link")).not.toBeInTheDocument();
      expect(listFleetNodeDevicesMock).toHaveBeenCalledExactlyOnceWith("7", expect.any(AbortSignal));
    });

    it("opens inventory by identifier for a reader with inventory access and returns to details on close", async () => {
      permissionsMock.current.push("site:read", "fleet:read", "miner:read");
      renderNodesPage();
      fireEvent.click(await screen.findByRole("button", { name: "View node-01" }));
      const details = within(screen.getByTestId("node-details-modal"));
      fireEvent.click(details.getByRole("button", { name: /View paired devices/ }));
      expect(await screen.findByRole("link", { name: "rig:1&2" })).toHaveAttribute(
        "href",
        "/fleet/miners?search=rig%3A1%262",
      );
      fireEvent.click(screen.getByRole("button", { name: "Close dialog" }));
      expect(screen.getByTestId("node-details-modal")).toBeInTheDocument();
    });

    it("retries a failed read and displays the empty state", async () => {
      listFleetNodesMock.mockResolvedValue([confirmedNode]);
      listFleetNodeDevicesMock.mockRejectedValueOnce(new Error("Unavailable")).mockResolvedValue([]);
      renderNodesPage();
      fireEvent.click(await screen.findByRole("button", { name: "View paired devices for node-01 (0)" }));
      expect(await screen.findByRole("alert")).toHaveTextContent("Could not load paired devices");
      fireEvent.click(screen.getByRole("button", { name: "Retry" }));
      expect(await screen.findByText("No devices are paired with this node.")).toBeVisible();
      expect(listFleetNodeDevicesMock).toHaveBeenCalledTimes(2);
    });

    it("ignores a delayed read for the previous node", async () => {
      const slow = createDeferred<(typeof device)[]>();
      listFleetNodesMock.mockResolvedValue([confirmedNode, { ...confirmedNode, fleetNodeId: "8", name: "node-02" }]);
      listFleetNodeDevicesMock
        .mockReturnValueOnce(slow.promise)
        .mockResolvedValue([
          create(FleetNodeDeviceSummarySchema, { fleetNodeId: 8n, deviceIdentifier: "other", deviceType: "asicrs" }),
        ]);
      renderNodesPage();
      fireEvent.click(await screen.findByRole("button", { name: /View paired devices for node-01/ }));
      expect(screen.getByText("Loading paired devices…")).toBeInTheDocument();
      fireEvent.click(screen.getByRole("button", { name: "Close dialog" }));
      fireEvent.click(screen.getByRole("button", { name: /View paired devices for node-02/ }));
      expect(await screen.findByText("other")).toBeVisible();
      await act(async () => slow.resolve([device]));
      expect(screen.getByText("asicrs")).toBeVisible();
      expect(screen.queryByText("rig:1&2")).not.toBeInTheDocument();
      expect(listFleetNodeDevicesMock.mock.calls[0][1].aborted).toBe(true);
      expect(listFleetNodeDevicesMock).toHaveBeenLastCalledWith("8", expect.any(AbortSignal));
    });
  });

  it("shows an initial error instead of an empty inventory and retries the read", async () => {
    listFleetNodesMock.mockRejectedValueOnce(new Error("Offline")).mockResolvedValue([]);
    renderNodesPage();
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not load nodes");
    expect(screen.queryByText("No nodes yet")).not.toBeInTheDocument();
    expect(screen.queryByText(/Last successful refresh/)).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("No nodes yet")).toBeVisible();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("keeps the last successful refresh and warning through failures, then recovers on the next poll", async () => {
    vi.useFakeTimers();
    const firstRead = new Date("2026-07-09T12:02:00Z");
    vi.setSystemTime(firstRead);
    await act(async () => {
      renderNodesPage();
    });
    expect(screen.getByText(firstRead.toLocaleString())).toBeVisible();
    expect(screen.getByTitle(confirmedNode.lastSeenAt!.toLocaleString())).toBeVisible();

    listFleetNodesMock.mockRejectedValueOnce(new Error("Offline")).mockRejectedValueOnce(new Error("Offline"));
    await act(() => vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS));
    expect(screen.getByRole("alert")).toHaveTextContent("The data may be out of date");
    expect(screen.getByText("node-01")).toBeVisible();
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    });
    expect(listFleetNodesMock).toHaveBeenCalledTimes(3);
    expect(screen.getByRole("alert")).toHaveTextContent(firstRead.toLocaleString());
    expect(mockPushToast).not.toHaveBeenCalled();

    await act(() => vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(screen.getByText(new Date().toLocaleString())).toBeVisible();
  });

  it("shows each HA member's role separately from its connection", async () => {
    listFleetNodesMock.mockResolvedValue([
      {
        ...confirmedNode,
        haRole: FleetNodeHARole.FLEET_NODE_HA_ROLE_ACTIVE,
        haPeerNodeId: "8",
        haPeerNodeName: "standby-node",
      },
      {
        ...confirmedNode,
        fleetNodeId: "8",
        name: "standby-node",
        haRole: FleetNodeHARole.FLEET_NODE_HA_ROLE_STANDBY,
        haPeerNodeId: "7",
        haPeerNodeName: "node-01",
        haStatusReason: "Waiting for both nodes to connect",
      },
    ]);

    renderNodesPage();

    expect(await screen.findByText("standby-node")).toBeInTheDocument();
    expect(screen.getByText("Active")).toBeInTheDocument();
    expect(screen.getByText("Preparing")).toBeInTheDocument();
    expect(screen.getAllByTitle("Waiting for both nodes to connect")).not.toHaveLength(0);
  });

  it.each([
    { ipAddresses: ["192.168.1.7"], expected: "192.168.1.7", version: "v0.5.1-test" },
    { ipAddresses: ["192.168.1.7", "fd00::7"], expected: "192.168.1.7 +1", version: "v0.5.1-test" },
    { ipAddresses: [], expected: "—", version: "" },
  ])("renders host metadata for $expected", async ({ ipAddresses, expected, version }) => {
    listFleetNodesMock.mockResolvedValue([{ ...confirmedNode, ipAddresses, version }]);

    renderNodesPage();

    await screen.findByText("node-01");
    expect(screen.getByText("IP address")).toBeVisible();
    expect(screen.getByText("Version")).toBeVisible();
    if (ipAddresses.length) {
      expect(screen.getByTitle(ipAddresses.join(", "))).toHaveTextContent(expected);
      expect(screen.getByText(version)).toBeVisible();
    } else {
      expect(screen.getAllByText("—")).toHaveLength(2);
    }
  });

  it("shows management actions for users with fleetnode manage permission", async () => {
    listFleetNodesMock.mockResolvedValue([awaitingNode]);

    renderNodesPage();

    expect(await screen.findByText("node-pending")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Set up a node" }));
    expect(screen.getByTestId("enroll-node-modal")).toHaveTextContent("New enrollment");

    fireEvent.click(screen.getByRole("button", { name: "Confirm enrollment" }));
    expect(screen.getByTestId("enroll-node-modal")).toHaveTextContent("Resume node-pending");
  });

  it("passes the pending enrollment id when revoking an awaiting node", async () => {
    listFleetNodesMock.mockResolvedValue([awaitingNode]);

    renderNodesPage();

    expect(await screen.findByText("node-pending")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Revoke" })).not.toBeInTheDocument();
    await openNodeRevoke("node-pending");
    expect(screen.queryByTestId("node-details-modal")).not.toBeInTheDocument();
    expect(screen.getByText("Revoke node?")).toBeInTheDocument();

    await waitFor(() => expect(screen.getByRole("button", { name: "Revoke node" })).toBeEnabled());
    fireEvent.click(screen.getByRole("button", { name: "Revoke node" }));

    await waitFor(() => expect(revokeFleetNodeMock).toHaveBeenCalledWith("7", "11"));
  });

  it("opens only the stored candidates until the operator selects Run discovery", async () => {
    permissionsMock.current = ["fleetnode:read", "fleetnode:manage", "miner:pair"];
    renderNodesPage();

    await screen.findByText("node-01");
    fireEvent.click(screen.getByRole("button", { name: "View node-01" }));
    fireEvent.click(screen.getByRole("button", { name: "Find miners" }));
    expect(screen.queryByTestId("node-details-modal")).not.toBeInTheDocument();
    expect(screen.getByText("Add miners")).toBeInTheDocument();
    expect(await screen.findByText("No stored devices on node-01")).toBeVisible();
    expect(discoverOnFleetNodeMock).not.toHaveBeenCalled();
    expect(pairDiscoveredDevicesOnFleetNodeMock).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Run discovery" }));
    await waitFor(() =>
      expect(discoverOnFleetNodeMock).toHaveBeenCalledWith(
        "7",
        expect.anything(),
        expect.anything(),
        expect.any(AbortSignal),
      ),
    );
  });

  it("reattaches to a running Node scan after closing and reopening the finder", async () => {
    permissionsMock.current = ["fleetnode:read", "fleetnode:manage", "miner:pair"];
    const pending = createDeferred();
    discoverOnFleetNodeMock.mockImplementation((_id, _request, update) => {
      update(create(DiscoverResponseSchema, { devices: [{ deviceIdentifier: "ct1" }], warning: "One range failed." }));
      return pending.promise;
    });
    listFleetNodeDiscoveredDevicesMock.mockResolvedValue({
      devices: [
        create(FleetNodeDiscoveredDeviceSchema, { deviceIdentifier: "ct1", deviceClass: DeviceClass.CONTAINER }),
      ],
      nextCursor: 0n,
    });
    renderNodesPage();

    await screen.findByText("node-01");
    fireEvent.click(screen.getByRole("button", { name: "View node-01" }));
    fireEvent.click(screen.getByRole("button", { name: "Find miners" }));
    await screen.findByText("Stored devices on node-01");
    fireEvent.click(screen.getByRole("button", { name: "Run discovery" }));
    await waitFor(() => expect(discoverOnFleetNodeMock).toHaveBeenCalledTimes(1));

    fireEvent.click(screen.getByRole("button", { name: "Close add miners" }));
    fireEvent.click(screen.getByRole("button", { name: "View node-01" }));
    fireEvent.click(screen.getByRole("button", { name: "Find miners" }));
    await waitFor(() => expect(listFleetNodeDiscoveredDevicesMock).toHaveBeenCalledTimes(2));
    expect(discoverOnFleetNodeMock).toHaveBeenCalledTimes(1);
    const proceed = await screen.findByTestId("add-miners-continue");
    expect(proceed).toBeDisabled();
    fireEvent.click(proceed);
    expect(pairDiscoveredDevicesOnFleetNodeMock).not.toHaveBeenCalled();
    await act(async () => pending.resolve());
    expect(screen.getByRole("alert")).toHaveTextContent("One range failed.");
    expect(screen.getByTestId("add-miners-continue")).toBeEnabled();
    expect(listFleetNodeDiscoveredDevicesMock).toHaveBeenCalledTimes(3);
    expect(discoverOnFleetNodeMock).toHaveBeenCalledTimes(1);
  });

  it("aborts running Node scans when the page unmounts", async () => {
    permissionsMock.current = ["fleetnode:read", "fleetnode:manage", "miner:pair"];
    discoverOnFleetNodeMock.mockImplementation(() => new Promise<void>(() => {}));
    const { unmount } = renderNodesPage();

    await screen.findByText("node-01");
    fireEvent.click(screen.getByRole("button", { name: "View node-01" }));
    fireEvent.click(screen.getByRole("button", { name: "Find miners" }));
    await screen.findByText("No stored devices on node-01");
    fireEvent.click(screen.getByRole("button", { name: "Run discovery" }));
    await waitFor(() => expect(discoverOnFleetNodeMock).toHaveBeenCalledTimes(1));
    const signal = discoverOnFleetNodeMock.mock.calls[0][3] as AbortSignal;
    expect(signal.aborted).toBe(false);

    unmount();

    expect(signal.aborted).toBe(true);
  });

  it("keeps the reopened finder intact when an earlier pairing settles", async () => {
    permissionsMock.current = ["fleetnode:read", "fleetnode:manage", "miner:pair"];
    listFleetNodeDiscoveredDevicesMock.mockResolvedValue({
      devices: [
        create(FleetNodeDiscoveredDeviceSchema, { deviceIdentifier: "miner-2", ipAddress: "192.168.1.2" }),
        create(FleetNodeDiscoveredDeviceSchema, { deviceIdentifier: "miner-3", ipAddress: "192.168.1.3" }),
        create(FleetNodeDiscoveredDeviceSchema, { deviceIdentifier: "miner-4", ipAddress: "192.168.1.4" }),
      ],
      nextCursor: 0n,
    });
    let finishFirstPairing: (() => void) | undefined;
    pairDiscoveredDevicesOnFleetNodeMock.mockImplementationOnce(
      (_nodeId, _identifiers, _credentials, onResults) =>
        new Promise<void>((_resolve, reject) => {
          finishFirstPairing = () => {
            onResults([
              create(DevicePairingResultSchema, {
                deviceIdentifier: "miner-2",
                pairingStatus: PairingStatus.AUTHENTICATION_NEEDED,
              }),
            ]);
            reject(new Error("Pair result stream disconnected"));
          };
        }),
    );
    renderNodesPage();

    await screen.findByText("node-01");
    fireEvent.click(screen.getByRole("button", { name: "View node-01" }));
    fireEvent.click(screen.getByRole("button", { name: "Find miners" }));
    fireEvent.click(await screen.findByRole("button", { name: "Continue with 3 miners" }));
    await waitFor(() => expect(pairDiscoveredDevicesOnFleetNodeMock).toHaveBeenCalledTimes(1));

    fireEvent.click(screen.getByRole("button", { name: "Close add miners" }));
    fireEvent.click(screen.getByRole("button", { name: "View node-01" }));
    fireEvent.click(screen.getByRole("button", { name: "Find miners" }));
    expect(screen.getByText("Add miners")).toBeInTheDocument();
    expect(await screen.findByText(/3 miners have an unknown pairing result/)).toBeInTheDocument();

    await act(async () => finishFirstPairing?.());

    expect(screen.getByText("Add miners")).toBeInTheDocument();
    expect(await screen.findByText(/2 miners have an unknown pairing result/)).toBeInTheDocument();
    await waitFor(() => expect(listFleetNodeDiscoveredDevicesMock).toHaveBeenCalled());
  });

  it("loads the affected miners before allowing revocation", async () => {
    listFleetNodeDevicesMock.mockResolvedValue([
      { deviceIdentifier: "miner-1", deviceType: "asicrs", manufacturer: "Bitmain", model: "S19" },
      { deviceIdentifier: "miner-2", deviceType: "asicrs", manufacturer: "MicroBT", model: "M60" },
    ]);
    renderNodesPage();

    expect(await screen.findByText("node-01")).toBeInTheDocument();
    await openNodeRevoke();
    expect(await screen.findByText("1 paired Bitmain S19 miner will lose connection.")).toBeInTheDocument();
    expect(screen.getByText("1 paired MicroBT M60 miner will lose connection.")).toBeInTheDocument();
    expect(screen.queryByText(/ASIC-RS|miner-1/)).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Revoke node" })).toBeEnabled();
    expect(listFleetNodeDevicesMock).toHaveBeenCalledWith("7");
  });

  const activeNode: FleetNodeItem = {
    ...confirmedNode,
    haRole: FleetNodeHARole.FLEET_NODE_HA_ROLE_ACTIVE,
    haPeerNodeId: "8",
    haPeerNodeName: "standby-node",
    haStandbyReady: true,
  };
  const standbyNode: FleetNodeItem = {
    ...confirmedNode,
    fleetNodeId: "8",
    name: "standby-node",
    haRole: FleetNodeHARole.FLEET_NODE_HA_ROLE_STANDBY,
    haPeerNodeId: "7",
    haPeerNodeName: "node-01",
    haStandbyReady: true,
  };

  it("keeps HA pairs adjacent and in the same order after failover and polling reorder the nodes", async () => {
    vi.useFakeTimers();
    const standalone = { ...confirmedNode, fleetNodeId: "9", name: "other-node" };
    listFleetNodesMock.mockResolvedValue([standbyNode, standalone, activeNode]);
    await act(async () => {
      renderNodesPage();
    });
    const rowNames = () =>
      screen.getAllByRole("button", { name: /^View (?!paired devices)/ }).map((button) => button.textContent);
    expect(rowNames()).toEqual(["View node-01", "View standby-node", "View other-node"]);

    listFleetNodesMock.mockResolvedValue([
      { ...activeNode, haRole: FleetNodeHARole.FLEET_NODE_HA_ROLE_STANDBY },
      standalone,
      { ...standbyNode, haRole: FleetNodeHARole.FLEET_NODE_HA_ROLE_ACTIVE },
    ]);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS);
    });
    expect(rowNames()).toEqual(["View node-01", "View standby-node", "View other-node"]);
  });

  it("explains that a ready standby takes over when revoking the active node", async () => {
    listFleetNodesMock.mockResolvedValue([activeNode, standbyNode]);
    renderNodesPage();
    await screen.findByText("standby-node");

    await openNodeRevoke();

    expect(await screen.findByText(/"node-01" will lose access to Fleet/)).toBeInTheDocument();
    expect(screen.getByText(/standby-node will take over its miners/)).toBeInTheDocument();
  });

  it.each([
    ["role", [{ ...activeNode, haRole: FleetNodeHARole.FLEET_NODE_HA_ROLE_STANDBY }, standbyNode]],
    ["peer", [{ ...activeNode, haPeerNodeId: "9" }, standbyNode]],
    ["readiness", [{ ...activeNode, haStandbyReady: false }, standbyNode]],
    ["device ownership", [{ ...activeNode, pairedDeviceCount: 1 }, standbyNode]],
    ["peer connection", [activeNode, { ...standbyNode, controlStreamConnected: false }]],
    ["removed target", [standbyNode]],
  ])("requires reopening revoke after polling changes %s", async (_change, updatedNodes) => {
    vi.useFakeTimers();
    listFleetNodesMock.mockResolvedValue([activeNode, standbyNode]);
    await act(async () => {
      renderNodesPage();
    });
    await openNodeRevoke();
    expect(screen.getByRole("button", { name: "Revoke node" })).toBeEnabled();

    listFleetNodesMock.mockResolvedValue(updatedNodes);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS);
    });

    expect(listFleetNodesMock).toHaveBeenCalledTimes(2);
    expect(screen.queryByRole("button", { name: "Revoke node" })).not.toBeInTheDocument();
    expect(revokeFleetNodeMock).not.toHaveBeenCalled();
  });

  it("keeps the confirmation open when a poll only updates host metadata", async () => {
    vi.useFakeTimers();
    listFleetNodesMock.mockResolvedValue([activeNode, standbyNode]);
    await act(async () => {
      renderNodesPage();
    });
    await openNodeRevoke();

    listFleetNodesMock.mockResolvedValue([
      { ...activeNode, version: "new-version", lastSeenAt: new Date() },
      standbyNode,
    ]);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS);
    });

    expect(listFleetNodesMock).toHaveBeenCalledTimes(2);
    expect(screen.getByRole("button", { name: "Revoke node" })).toBeEnabled();
  });

  it("reviews the promoted standby's current impact before allowing revocation", async () => {
    vi.useFakeTimers();
    listFleetNodesMock.mockResolvedValue([activeNode, standbyNode]);
    await act(async () => {
      renderNodesPage();
    });
    await openNodeRevoke("standby-node");
    expect(screen.getByText(/node-01 will keep managing its miners/)).toBeInTheDocument();

    listFleetNodesMock.mockResolvedValue([
      {
        ...standbyNode,
        haRole: FleetNodeHARole.FLEET_NODE_HA_ROLE_UNSPECIFIED,
        haPeerNodeId: null,
        haPeerNodeName: "",
        pairedDeviceCount: 1,
      },
    ]);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS);
    });
    expect(screen.queryByRole("button", { name: "Revoke node" })).not.toBeInTheDocument();

    listFleetNodeDevicesMock.mockResolvedValue([{ deviceIdentifier: "miner-1", manufacturer: "Proto", model: "Rig" }]);
    await openNodeRevoke("standby-node");
    expect(screen.getByText("1 paired Proto Rig miner will lose connection.")).toBeInTheDocument();
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Revoke node" }));
    });
    expect(revokeFleetNodeMock).toHaveBeenCalledWith("8", null);
  });

  it("ignores an obsolete impact response after polling invalidates and reopens revoke", async () => {
    vi.useFakeTimers();
    let finishOldImpact: ((devices: unknown[]) => void) | undefined;
    let finishCurrentImpact: ((devices: unknown[]) => void) | undefined;
    listFleetNodeDevicesMock
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            finishOldImpact = resolve;
          }),
      )
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            finishCurrentImpact = resolve;
          }),
      );
    await act(async () => {
      renderNodesPage();
    });
    await openNodeRevoke();
    expect(screen.getByRole("button", { name: "Revoke node" })).toBeDisabled();

    listFleetNodesMock.mockResolvedValue([{ ...confirmedNode, pairedDeviceCount: 1 }]);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS);
    });
    expect(screen.queryByRole("button", { name: "Revoke node" })).not.toBeInTheDocument();
    await openNodeRevoke();
    await act(async () => {
      finishOldImpact?.([{ manufacturer: "Old", model: "Miner" }]);
    });
    expect(screen.getByRole("button", { name: "Revoke node" })).toBeDisabled();
    expect(screen.queryByText(/paired Old Miner/)).not.toBeInTheDocument();

    await act(async () => {
      finishCurrentImpact?.([{ manufacturer: "Proto", model: "Rig" }]);
    });
    expect(screen.getByRole("button", { name: "Revoke node" })).toBeEnabled();
    expect(screen.getByText("1 paired Proto Rig miner will lose connection.")).toBeInTheDocument();
    expect(revokeFleetNodeMock).not.toHaveBeenCalled();
  });

  it("allows retry after authentication is revoked but handoff fails", async () => {
    vi.useFakeTimers();
    listFleetNodesMock.mockResolvedValue([activeNode, standbyNode]);
    revokeFleetNodeMock.mockRejectedValueOnce(new Error("Handoff interrupted"));
    await act(async () => {
      renderNodesPage();
    });
    await openNodeRevoke();
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Revoke node" }));
    });

    listFleetNodesMock.mockResolvedValue([
      { ...activeNode, enrollmentStatus: FleetNodeEnrollmentStatus.REVOKED, controlStreamConnected: false },
      standbyNode,
    ]);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS);
    });

    expect(screen.getByRole("button", { name: "Revoke node" })).toBeEnabled();
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Revoke node" }));
    });
    expect(revokeFleetNodeMock).toHaveBeenCalledTimes(2);
    expect(revokeFleetNodeMock).toHaveBeenLastCalledWith("7", null);
  });

  it("warns that the standby cannot take over when its control stream is down", async () => {
    listFleetNodesMock.mockResolvedValue([activeNode, { ...standbyNode, controlStreamConnected: false }]);
    renderNodesPage();
    await screen.findByText("standby-node");

    await openNodeRevoke();

    expect(
      await screen.findByText(/Its miners will keep running, but Fleet will lose access to them/),
    ).toBeInTheDocument();
  });
});
