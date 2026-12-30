import { useCallback } from "react";

import type { Timestamp } from "@bufbuild/protobuf/wkt";
import { fleetNodeAdminClient } from "@/protoFleet/api/clients";
import type {
  DevicePairingResult,
  FleetNodeDeviceSummary,
  FleetNodeDiscoveredDevice,
  FleetNodeEnrollmentStatus,
  FleetNodeHARole,
  FleetNodeSummary,
} from "@/protoFleet/api/generated/fleetnodeadmin/v1/fleetnodeadmin_pb";
import type { Credentials, DiscoverRequest, DiscoverResponse } from "@/protoFleet/api/generated/pairing/v1/pairing_pb";
import { toError } from "@/protoFleet/api/requestErrors";
import { useAuthErrors } from "@/protoFleet/store";
import { timestampToDate } from "@/protoFleet/utils/timestamp";

export interface FleetNodeItem {
  discoveryRanges?: string[];
  discoveryConfigReported?: boolean;
  discoveryConfigMismatch?: boolean;
  fleetNodeId: string;
  pendingEnrollmentId: string | null;
  name: string;
  enrollmentStatus: FleetNodeEnrollmentStatus;
  identityFingerprint: string;
  commandProtocolUpgradeRequired: boolean;
  commandProtocolUpgradeRecommended: boolean;
  controlStreamConnected: boolean;
  discoveryCoverageDegraded: boolean;
  pairedDeviceCount: number;
  haRole: FleetNodeHARole;
  haPeerNodeId: string | null;
  haPeerNodeName: string;
  haStandbyReady: boolean;
  haStatusReason: string;
  ipAddresses: string[];
  version: string;
  enrolledBy: string;
  createdAt: Date | null;
  lastSeenAt: Date | null;
}

export interface EnrollmentCode {
  code: string;
  pendingEnrollmentId: string;
  expiresAt: Date | null;
}

const toDate = (timestamp?: Timestamp): Date | null =>
  timestamp && timestamp.seconds > 0 ? timestampToDate(timestamp) : null;

function toFleetNodeItem(summary: FleetNodeSummary): FleetNodeItem {
  return {
    discoveryRanges: summary.discoveryRanges,
    discoveryConfigReported: summary.discoveryConfigReported,
    discoveryConfigMismatch: summary.discoveryConfigMismatch,
    fleetNodeId: summary.fleetNodeId.toString(),
    pendingEnrollmentId: summary.pendingEnrollmentId?.toString() ?? null,
    name: summary.name,
    ipAddresses: summary.ipAddresses,
    version: summary.version,
    enrolledBy: summary.enrolledBy,
    enrollmentStatus: summary.enrollmentStatus,
    identityFingerprint: summary.identityFingerprint,
    commandProtocolUpgradeRequired: summary.commandProtocolUpgradeRequired,
    commandProtocolUpgradeRecommended: summary.commandProtocolUpgradeRecommended,
    controlStreamConnected: summary.controlStreamConnected,
    discoveryCoverageDegraded: summary.discoveryCoverageDegraded,
    pairedDeviceCount: Number(summary.pairedDeviceCount),
    haRole: summary.haRole,
    haPeerNodeId: summary.haPeerNodeId?.toString() ?? null,
    haPeerNodeName: summary.haPeerNodeName,
    haStandbyReady: summary.haStandbyReady,
    haStatusReason: summary.haStatusReason,
    createdAt: toDate(summary.createdAt),
    lastSeenAt: toDate(summary.lastSeenAt),
  };
}

const useFleetNodes = () => {
  const { handleAuthErrors } = useAuthErrors();

  const listFleetNodes = useCallback(
    async (signal?: AbortSignal): Promise<FleetNodeItem[]> => {
      try {
        const response = await fleetNodeAdminClient.listFleetNodes({}, { signal });
        return response.fleetNodes.map(toFleetNodeItem);
      } catch (err) {
        if (!signal?.aborted) handleAuthErrors({ error: err });
        throw toError(err, "Failed to load nodes.");
      }
    },
    [handleAuthErrors],
  );

  // Plaintext code is one-time only.
  const createEnrollmentCode = useCallback(
    async (standbyForNodeId?: string): Promise<EnrollmentCode> => {
      try {
        const response = await fleetNodeAdminClient.createEnrollmentCode(
          standbyForNodeId ? { standbyForNodeId: BigInt(standbyForNodeId) } : {},
        );
        return {
          code: response.code,
          pendingEnrollmentId: response.pendingEnrollmentId.toString(),
          expiresAt: toDate(response.expiresAt),
        };
      } catch (err) {
        handleAuthErrors({ error: err });
        throw toError(err, "Failed to create an enrollment code.");
      }
    },
    [handleAuthErrors],
  );

  // Returns one-time api_key plaintext.
  const confirmFleetNode = useCallback(
    async (fleetNodeId: string, pendingEnrollmentId: string): Promise<string> => {
      try {
        const response = await fleetNodeAdminClient.confirmFleetNode({
          fleetNodeId: BigInt(fleetNodeId),
          pendingEnrollmentId: BigInt(pendingEnrollmentId),
        });
        return response.apiKey;
      } catch (err) {
        handleAuthErrors({ error: err });
        throw toError(err, "Failed to confirm the node.");
      }
    },
    [handleAuthErrors],
  );

  const revokeFleetNode = useCallback(
    async (fleetNodeId: string, pendingEnrollmentId?: string | null): Promise<void> => {
      try {
        await fleetNodeAdminClient.revokeFleetNode({
          fleetNodeId: BigInt(fleetNodeId),
          pendingEnrollmentId: pendingEnrollmentId ? BigInt(pendingEnrollmentId) : undefined,
        });
      } catch (err) {
        handleAuthErrors({ error: err });
        throw toError(err, "Failed to revoke the node.");
      }
    },
    [handleAuthErrors],
  );

  const listFleetNodeDevices = useCallback(
    async (fleetNodeId: string, signal?: AbortSignal): Promise<FleetNodeDeviceSummary[]> => {
      try {
        const response = await fleetNodeAdminClient.listFleetNodeDevices(
          { fleetNodeId: BigInt(fleetNodeId) },
          { signal },
        );
        return response.pairs;
      } catch (err) {
        if (!signal?.aborted) handleAuthErrors({ error: err });
        throw toError(err, "Failed to load paired devices.");
      }
    },
    [handleAuthErrors],
  );

  const listFleetNodeDiscoveredDevices = useCallback(
    async (fleetNodeId: string, cursor = 0n): Promise<{ devices: FleetNodeDiscoveredDevice[]; nextCursor: bigint }> => {
      try {
        const response = await fleetNodeAdminClient.listFleetNodeDiscoveredDevices({
          fleetNodeId: BigInt(fleetNodeId),
          cursor,
          limit: 100,
        });
        return { devices: response.devices, nextCursor: response.nextCursor };
      } catch (err) {
        handleAuthErrors({ error: err });
        throw toError(err, "Failed to load discovered miners.");
      }
    },
    [handleAuthErrors],
  );

  const discoverOnFleetNode = useCallback(
    async (
      fleetNodeId: string,
      request: DiscoverRequest,
      onResponse: (response: DiscoverResponse) => void,
      signal?: AbortSignal,
    ) => {
      try {
        for await (const update of fleetNodeAdminClient.discoverOnFleetNode(
          { fleetNodeId: BigInt(fleetNodeId), request },
          { signal },
        )) {
          if (update.response) onResponse(update.response);
        }
      } catch (err) {
        handleAuthErrors({ error: err });
        throw toError(err, "Discovery failed.");
      }
    },
    [handleAuthErrors],
  );

  const pairDiscoveredDevicesOnFleetNode = useCallback(
    async (
      fleetNodeId: string,
      deviceIdentifiers: string[],
      credentials: Credentials | undefined,
      onResults: (results: DevicePairingResult[]) => void,
    ) => {
      try {
        for await (const update of fleetNodeAdminClient.pairDiscoveredDevicesOnFleetNode({
          fleetNodeId: BigInt(fleetNodeId),
          deviceIdentifiers,
          credentials,
        })) {
          if (update.results.length > 0) onResults(update.results);
        }
      } catch (err) {
        handleAuthErrors({ error: err });
        throw toError(err, "Pairing failed or its result is unknown. Refresh the miner lists before retrying.");
      }
    },
    [handleAuthErrors],
  );

  return {
    listFleetNodes,
    createEnrollmentCode,
    confirmFleetNode,
    revokeFleetNode,
    listFleetNodeDevices,
    listFleetNodeDiscoveredDevices,
    discoverOnFleetNode,
    pairDiscoveredDevicesOnFleetNode,
  };
};

export { useFleetNodes };
