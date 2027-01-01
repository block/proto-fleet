import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import NodeDetailsModal from "./NodeDetailsModal";
import {
  FleetNodeEnrollmentStatus,
  FleetNodeHARole,
} from "@/protoFleet/api/generated/fleetnodeadmin/v1/fleetnodeadmin_pb";
import type { FleetNodeItem } from "@/protoFleet/api/useFleetNodes";
import { pushToast, STATUSES } from "@/shared/features/toaster";
import { copyToClipboard } from "@/shared/utils/utility";

vi.mock("@/shared/features/toaster", () => ({
  pushToast: vi.fn(),
  STATUSES: { success: "success", error: "error" },
}));
vi.mock("@/shared/utils/utility", async () => {
  const actual = await vi.importActual<typeof import("@/shared/utils/utility")>("@/shared/utils/utility");
  return { ...actual, copyToClipboard: vi.fn() };
});

const mockCopyToClipboard = vi.mocked(copyToClipboard);
const mockPushToast = vi.mocked(pushToast);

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
  discoveryRanges: ["192.0.2.1-192.0.2.50", "192.0.2.100"],
  pairedDeviceCount: 12,
  haRole: FleetNodeHARole.FLEET_NODE_HA_ROLE_UNSPECIFIED,
  haPeerNodeId: null,
  haPeerNodeName: "",
  haStandbyReady: false,
  haStatusReason: "",
  createdAt: new Date("2026-07-09T12:00:00Z"),
  lastSeenAt: new Date(),
  ipAddresses: ["192.168.1.7", "fd00::7"],
  version: "v0.5.1-internal.3",
  enrolledBy: "operator@example.com",
};

const active = {
  haRole: FleetNodeHARole.FLEET_NODE_HA_ROLE_ACTIVE,
  haPeerNodeId: "8",
  haPeerNodeName: "standby-node",
  haStandbyReady: true,
};
const standby = {
  ...node,
  fleetNodeId: "8",
  name: "standby-node",
  haRole: FleetNodeHARole.FLEET_NODE_HA_ROLE_STANDBY,
  haPeerNodeId: node.fleetNodeId,
};

const show = (overrides: Partial<FleetNodeItem> = {}, peerNode?: FleetNodeItem) =>
  render(
    <NodeDetailsModal
      node={{ ...node, ...overrides }}
      peerNode={peerNode}
      canFindMiners
      onDismiss={vi.fn()}
      onViewDevices={vi.fn()}
      onFindMiners={vi.fn()}
    />,
  );

describe("NodeDetailsModal", () => {
  afterEach(() => vi.useRealTimers());
  beforeEach(() => {
    vi.clearAllMocks();
    mockCopyToClipboard.mockResolvedValue(undefined);
  });

  it("shows host metadata and enrollment attribution, with technical identity collapsed", async () => {
    show();
    await waitFor(() => expect(screen.getByText("192.168.1.7")).toBeVisible());
    expect(screen.getByText("fd00::7")).toBeVisible();
    expect(screen.getByText("Fleet server").nextSibling).toHaveTextContent(window.location.hostname);
    expect(screen.getByText("Discovery ranges").nextSibling).toHaveTextContent("192.0.2.1-192.0.2.50, 192.0.2.100");
    expect(screen.getByText("Discovery").nextSibling).toHaveTextContent("Ready to scan");
    expect(screen.getByText("v0.5.1-internal.3")).toBeVisible();
    expect(screen.getByText("operator@example.com")).toBeVisible();
    expect(screen.getByRole("button", { name: "View paired devices for node-01 (12)" })).toHaveTextContent("12");
    expect(screen.getByText("Registered")).toBeVisible();
    expect(screen.getByText(node.createdAt!.toLocaleString())).toBeVisible();
    expect(screen.getByText("Technical details").closest("details")).not.toHaveAttribute("open");
    fireEvent.click(screen.getByText("Technical details"));
    expect(screen.getByText(node.identityFingerprint)).toBeVisible();
  });

  it("explicitly marks missing metadata and registration time", async () => {
    show({ ipAddresses: [], version: "", enrolledBy: "", createdAt: null, lastSeenAt: null });
    expect(screen.getAllByText("—")).toHaveLength(4);
    await waitFor(() => expect(screen.getByText("Never")).toBeVisible());
  });

  it.each<[Partial<FleetNodeItem>, string]>([
    [{ enrollmentStatus: FleetNodeEnrollmentStatus.AWAITING_CONFIRMATION }, "Complete node enrollment"],
    [{ enrollmentStatus: FleetNodeEnrollmentStatus.REVOKED }, "Enroll a new node"],
    [{ controlStreamConnected: false }, "Check the node service"],
    [{ commandProtocolUpgradeRequired: true }, "Upgrade the node to run discovery"],
    [{ discoveryConfigReported: false }, "has not reported its configuration"],
    [{ discoveryRanges: [] }, "Configure at least one discovery range"],
  ])("explains why the node cannot scan for %j", (overrides, explanation) => {
    show(overrides);
    expect(screen.getByText("Discovery").nextSibling).toHaveTextContent(explanation);
    expect(screen.getByRole("button", { name: "Find miners" })).toBeDisabled();
  });

  it("spells out a recommended upgrade beside the version, not as the connection", () => {
    show({ commandProtocolUpgradeRecommended: true });

    expect(screen.getByText("Version").nextSibling).toHaveTextContent("v0.5.1-internal.3Upgrade recommended");
    expect(screen.getByText("Upgrade recommended")).not.toHaveClass("sr-only");
    expect(screen.getByText("Connection").nextSibling).toHaveTextContent("Connected");
  });

  it("hides the HA section for a standalone node", () => {
    show();

    expect(screen.getByText("Role").nextSibling).toHaveTextContent("Standalone");
    expect(screen.getByRole("button", { name: "Find miners" })).toBeEnabled();
  });

  it("shows the active node's role and standby peer", () => {
    show(active, standby);

    expect(screen.getByText("Role").nextSibling).toHaveTextContent("Active");
    expect(screen.getByText("Standby node").nextSibling).toHaveTextContent("standby-node");
    expect(screen.getByText("Peer connection").nextSibling).toHaveTextContent("Connected");
    expect(screen.getByText("Ranges match")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Find miners" })).toBeEnabled();
  });

  it("separates a disconnected standby from its key readiness and the active node's discovery", () => {
    show(active, { ...standby, controlStreamConnected: false });
    expect(screen.getByText("Peer connection").nextSibling).toHaveTextContent("Disconnected");
    expect(screen.getByText("Standby readiness").nextSibling).toHaveTextContent("Key ready");
    expect(screen.getByText("Comparison unavailable")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Find miners" })).toBeEnabled();
  });

  it.each([undefined, { ...standby, discoveryConfigReported: false }, { ...standby, discoveryRanges: [] }])(
    "does not claim that missing, unreported or empty peer ranges match",
    (peer) => {
      show(active, peer);
      expect(screen.getByText("Comparison unavailable")).toBeInTheDocument();
    },
  );

  it("warns about a range mismatch without blocking discovery", () => {
    show({ ...active, discoveryConfigMismatch: true }, { ...standby, discoveryRanges: ["198.51.100.0/24"] });
    expect(screen.getByText("HA ranges differ")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Find miners" })).toBeEnabled();
  });

  it("shows the standby relationship and status reason, and disables Find miners", () => {
    show({
      haRole: FleetNodeHARole.FLEET_NODE_HA_ROLE_STANDBY,
      haPeerNodeId: "1",
      haPeerNodeName: "primary",
      haStandbyReady: false,
      haStatusReason: "Waiting for both nodes to connect",
    });

    expect(screen.getByText("Role").nextSibling).toHaveTextContent("Preparing");
    expect(screen.getByText("Standby for").nextSibling).toHaveTextContent("primary");
    expect(screen.getByText("HA status").nextSibling).toHaveTextContent("Waiting for both nodes to connect");
    expect(screen.getByRole("button", { name: "Find miners" })).toBeDisabled();
    expect(screen.getByText(/Standby nodes can't find miners. Run discovery on the active node./)).toBeInTheDocument();
  });

  it("copies only the diagnostic allowlist, without node, network or operator identifiers", () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-12-02T14:30:12Z"));
    show(
      { ...active, lastSeenAt: new Date("2026-12-02T14:30:00Z"), haStatusReason: "Private message: 192.0.2.7" },
      { ...standby, controlStreamConnected: false },
    );
    fireEvent.click(screen.getByRole("button", { name: "Copy diagnostics" }));

    expect(mockCopyToClipboard.mock.calls).toEqual([
      [
        JSON.stringify(
          {
            capturedAt: "2026-12-02T14:30:12.000Z",
            version: "v0.5.1-internal.3",
            role: "active",
            connection: "connected",
            heartbeatAgeSeconds: 12,
            haState: { standbyReady: true, peerConnected: false },
            rangeCount: 2,
          },
          null,
          2,
        ),
      ],
    ]);
  });

  it("omits free text in the version and does not invent a range count or heartbeat age", () => {
    show({ controlStreamConnected: false, lastSeenAt: null, version: "v0.5.1 token=private" });
    expect(screen.getByText("Discovery ranges").nextSibling).toHaveTextContent("Unavailable");
    fireEvent.click(screen.getByRole("button", { name: "Copy diagnostics" }));
    expect(JSON.parse(mockCopyToClipboard.mock.calls[0][0])).toMatchObject({
      version: null,
      rangeCount: null,
      heartbeatAgeSeconds: null,
    });
  });

  it("copies the node id and confirms with a toast", async () => {
    show();
    fireEvent.click(screen.getByText("Technical details"));
    fireEvent.click(screen.getByRole("button", { name: "Copy node id" }));
    await waitFor(() =>
      expect(mockPushToast).toHaveBeenCalledWith({ message: "Node ID copied to clipboard", status: STATUSES.success }),
    );
    expect(mockCopyToClipboard).toHaveBeenCalledWith("7");
  });

  it("reports an error toast when copying the identity fingerprint fails", async () => {
    mockCopyToClipboard.mockRejectedValue(new Error("copy failed"));
    show();
    fireEvent.click(screen.getByText("Technical details"));
    fireEvent.click(screen.getByRole("button", { name: "Copy identity fingerprint" }));
    await waitFor(() =>
      expect(mockPushToast).toHaveBeenCalledWith({
        message: "Failed to copy identity fingerprint",
        status: STATUSES.error,
      }),
    );
    expect(mockCopyToClipboard).toHaveBeenCalledWith(node.identityFingerprint);
  });

  it("marks an empty identity fingerprint as unavailable without a copy button", async () => {
    show({ identityFingerprint: "" });
    fireEvent.click(screen.getByText("Technical details"));
    await waitFor(() => expect(screen.getByText("—")).toBeVisible());
    expect(screen.queryByRole("button", { name: "Copy identity fingerprint" })).not.toBeInTheDocument();
  });
});
