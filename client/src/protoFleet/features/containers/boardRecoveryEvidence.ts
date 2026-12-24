import { Code, ConnectError } from "@connectrpc/connect";
import { containersClient, fleetInventoryClient } from "@/protoFleet/api/clients";
import type { BoardRecoveryEvidence } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import { EntityKind, InventoryView } from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";
import { timestampToDate } from "@/protoFleet/utils/timestamp";
import type { RecoveryEvidencePage, RecoveryEvidenceSummary } from "@/shared/features/boardHistory/types";

const compactMac = (mac: string) => mac.trim().toLowerCase().replace(/[:.-]/g, "");
const boardUnavailable = "Fleet could not identify this board in the container. Refresh the board and try again.";

// The embedded board view knows the MAC, not the Fleet ID. Inventory search
// also matches serial numbers and module names. Verify the exact MAC and the
// same installation in the second read, so a slot change cannot retarget us.
async function resolveBoardId(containerId: bigint, deviceIdentifier: string, mac: string, signal: AbortSignal) {
  const key = compactMac(mac);
  if (!/^[0-9a-f]{12}$/.test(key)) throw new Error(boardUnavailable);
  const options = { signal, timeoutMs: 10_000 };
  const { items, nextPageToken } = await fleetInventoryClient.listInventory(
    {
      view: InventoryView.MINING_ASSETS,
      kinds: [EntityKind.MODULE],
      ancestors: [{ kind: EntityKind.CONTAINER, id: containerId }],
      searchQuery: key,
      pageSize: 100,
    },
    options,
  );
  signal.throwIfAborted();
  const installations = new Map<bigint, bigint[]>();
  for (const { ref, deviceIdentifier: owner, matchingHashboardInstallationIds } of items) {
    if (owner === deviceIdentifier && ref?.kind === EntityKind.MODULE && matchingHashboardInstallationIds.length) {
      installations.set(ref.id, matchingHashboardInstallationIds);
    }
  }
  if (nextPageToken || !installations.size) throw new Error(boardUnavailable);

  const { modules } = await fleetInventoryClient.getModuleHashboards({ moduleIds: [...installations.keys()] }, options);
  let match: bigint | undefined;
  for (const { moduleId, slots } of modules) {
    for (const { board, occupancy } of slots) {
      if (!board || occupancy !== "occupied" || compactMac(board.macAddress) !== key) continue;
      if (match || board.hashboardId <= 0n || !installations.get(moduleId)?.includes(board.installationId)) {
        throw new Error(boardUnavailable);
      }
      match = board.hashboardId;
    }
  }
  if (!match) throw new Error(boardUnavailable);
  return match;
}

const toSummary = (snapshot: BoardRecoveryEvidence): RecoveryEvidenceSummary => ({
  id: snapshot.evidenceId,
  episodeId: snapshot.episodeId,
  capturedAt: snapshot.capturedAt && timestampToDate(snapshot.capturedAt, "milliseconds").toISOString(),
  capturedBy: snapshot.capturedBy,
  trigger: snapshot.trigger,
  causes: snapshot.causes,
  truncated: snapshot.truncated,
});

export function fleetBoardEvidence(
  containerId: bigint,
  deviceIdentifier: string,
  handleAuthErrors: (props: { error: unknown }) => void,
) {
  const handleFailure = (signal: AbortSignal, error: unknown): never => {
    if (!signal.aborted) handleAuthErrors({ error });
    throw error;
  };
  return async (mac: string, signal: AbortSignal): Promise<RecoveryEvidencePage> => {
    const hashboardId = await resolveBoardId(containerId, deviceIdentifier, mac, signal).catch((error) =>
      handleFailure(signal, error),
    );
    signal.throwIfAborted();
    const target = { deviceIdentifier, hashboardId };
    const page = await containersClient
      .listBoardRecoveryEvidence(target, { signal })
      .catch((error) => handleFailure(signal, error));
    return {
      snapshots: page.snapshots.map(toSummary),
      limitReached: page.limitReached,
      unknownSiteCount: page.unknownSiteCount,
      async readEvidence(evidenceId, detailSignal) {
        const { snapshot, evidenceJson } = await containersClient
          .getBoardRecoveryEvidence({ ...target, evidenceId }, { signal: detailSignal })
          .catch((error) => {
            if (error instanceof ConnectError && error.code === Code.NotFound) {
              throw Object.assign(new Error("No longer available"), { cause: error });
            }
            return handleFailure(detailSignal, error);
          });
        if (!snapshot || snapshot.evidenceId !== evidenceId || !evidenceJson) {
          throw new Error("Fleet did not return the selected snapshot.");
        }
        return { summary: toSummary(snapshot), json: evidenceJson };
      },
    };
  };
}
