import { FleetNodeHARole } from "@/protoFleet/api/generated/fleetnodeadmin/v1/fleetnodeadmin_pb";
import type { FleetNodeItem } from "@/protoFleet/api/useFleetNodes";
import { effectiveDiscoveryRanges } from "@/protoFleet/utils/fleetNodeDiscovery";

// The heartbeat accepts arbitrary text. Keep release versions and the local
// build label, not messages or network addresses in the version field.
const nodeVersion = /^(?:dev|v?\d+\.\d+\.\d+(?:-[a-zA-Z0-9.-]+)?(?:\+[a-zA-Z0-9.-]+)?)$/;

export function nodeDiagnostics(node: FleetNodeItem, peer?: FleetNodeItem) {
  const capturedAt = new Date();
  const role =
    node.haRole === FleetNodeHARole.FLEET_NODE_HA_ROLE_ACTIVE
      ? "active"
      : node.haRole === FleetNodeHARole.FLEET_NODE_HA_ROLE_STANDBY
        ? "standby"
        : "standalone";

  // Only copy these fields. In particular, HA reasons and node names are free text.
  const diagnostics = {
    capturedAt: capturedAt.toISOString(),
    version: nodeVersion.test(node.version) ? node.version : null,
    role,
    connection: node.controlStreamConnected ? "connected" : "disconnected",
    heartbeatAgeSeconds: node.lastSeenAt
      ? Math.max(0, Math.floor((capturedAt.getTime() - node.lastSeenAt.getTime()) / 1000))
      : null,
    haState:
      role === "standalone"
        ? null
        : { standbyReady: node.haStandbyReady, peerConnected: peer?.controlStreamConnected ?? null },
    rangeCount: effectiveDiscoveryRanges(node)?.length ?? null,
  };
  return JSON.stringify(diagnostics, null, 2);
}
