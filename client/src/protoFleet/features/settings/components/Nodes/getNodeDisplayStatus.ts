import { FleetNodeEnrollmentStatus } from "@/protoFleet/api/generated/fleetnodeadmin/v1/fleetnodeadmin_pb";
import type { FleetNodeItem } from "@/protoFleet/api/useFleetNodes";
import { discoveryBlocker, effectiveDiscoveryRanges } from "@/protoFleet/utils/fleetNodeDiscovery";

// Four missed heartbeats matches the miner availability and alert thresholds.
export const STALE_AFTER_MS = 120_000;

export type NodeDisplayStatus =
  | "connected"
  | "heartbeatOnly"
  | "upgradeRequired"
  | "stale"
  | "neverConnected"
  | "awaitingConfirmation"
  | "pending"
  | "revoked";

export const getNodeDisplayStatus = (node: FleetNodeItem): NodeDisplayStatus => {
  switch (node.enrollmentStatus) {
    case FleetNodeEnrollmentStatus.AWAITING_CONFIRMATION:
      return "awaitingConfirmation";
    case FleetNodeEnrollmentStatus.CONFIRMED:
      if (node.commandProtocolUpgradeRequired && node.controlStreamConnected) return "upgradeRequired";
      if (node.lastSeenAt && Date.now() - node.lastSeenAt.getTime() > STALE_AFTER_MS) return "stale";
      if (!node.lastSeenAt) return "neverConnected";
      return node.controlStreamConnected ? "connected" : "heartbeatOnly";
    case FleetNodeEnrollmentStatus.REVOKED:
      return "revoked";
    default:
      return "pending";
  }
};

export type NodeUpgradeStatus = "required" | "recommended";

// The server only reports protocol upgrades for a live control connection, so
// a disconnected node's last-known version carries no upgrade state.
export const getNodeUpgradeStatus = (node: FleetNodeItem): NodeUpgradeStatus | null => {
  if (node.enrollmentStatus !== FleetNodeEnrollmentStatus.CONFIRMED || !node.controlStreamConnected) return null;
  if (node.commandProtocolUpgradeRequired) return "required";
  return node.commandProtocolUpgradeRecommended ? "recommended" : null;
};

export const discoveryRangesLabel = (node: FleetNodeItem) => {
  if (!node.controlStreamConnected) return "Unavailable";
  const ranges = effectiveDiscoveryRanges(node);
  if (!ranges) return "Upgrade node to report ranges";
  return ranges.join(", ") || "Not configured";
};

const discoveryGuidance = {
  revoked: "This node was revoked. Enroll a new node.",
  enrollment: "Complete node enrollment before you run discovery.",
  standby: "Standby nodes can't find miners. Run discovery on the active node.",
  disconnected: "No command connection. Check the node service and its connection to Fleet.",
  upgrade: "Upgrade the node to run discovery.",
  unreported: "The node has not reported its configuration. Upgrade the node to report ranges.",
  empty: "Configure at least one discovery range on the node.",
};

export function discoveryBlockedReason(node: FleetNodeItem) {
  const blocker = discoveryBlocker(node);
  return blocker ? discoveryGuidance[blocker] : null;
}

export function compareHaRanges(node: FleetNodeItem, peer?: FleetNodeItem) {
  const ranges = effectiveDiscoveryRanges(node);
  const peerRanges = peer && effectiveDiscoveryRanges(peer);
  if (!ranges || !peerRanges) return "unavailable";
  if (node.discoveryConfigMismatch || peer.discoveryConfigMismatch) return "mismatch";
  if (!ranges.length || !peerRanges.length) return "unavailable";
  return ranges.length === peerRanges.length && ranges.every((range, i) => range === peerRanges[i])
    ? "match"
    : "mismatch";
}
