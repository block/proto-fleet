import {
  FleetNodeEnrollmentStatus,
  FleetNodeHARole,
} from "@/protoFleet/api/generated/fleetnodeadmin/v1/fleetnodeadmin_pb";
import type { FleetNodeItem } from "@/protoFleet/api/useFleetNodes";

// Only the current command connection can supply effective ranges. An empty
// report is different from a missing report.
export const effectiveDiscoveryRanges = (node: FleetNodeItem) =>
  node.controlStreamConnected && node.discoveryConfigReported ? (node.discoveryRanges ?? []) : null;

export function discoveryBlocker(node: FleetNodeItem, canReadNodes = true) {
  if (node.enrollmentStatus === FleetNodeEnrollmentStatus.REVOKED) return "revoked";
  if (node.enrollmentStatus !== FleetNodeEnrollmentStatus.CONFIRMED) return "enrollment";
  if (node.haRole === FleetNodeHARole.FLEET_NODE_HA_ROLE_STANDBY) return "standby";
  if (!node.controlStreamConnected) return "disconnected";
  if (node.commandProtocolUpgradeRequired) return "upgrade";
  if (node.discoveryCoverageDegraded) return "disconnected";

  // ListFleetNodes redacts discovery configuration for pairing-only callers.
  if (canReadNodes) {
    const ranges = effectiveDiscoveryRanges(node);
    if (!ranges) return "unreported";
    if (!ranges.length) return "empty";
  }
  return null;
}
