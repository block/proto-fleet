import { useCallback } from "react";

import { buildingsClient } from "@/protoFleet/api/clients";
import { type GetBuildingStatsResponse } from "@/protoFleet/api/generated/buildings/v1/buildings_pb";
import { useScopedRead } from "@/protoFleet/api/useScopedRead";

interface UseBuildingStatsOptions {
  buildingId: bigint;
  enabled?: boolean;
  pollIntervalMs?: number;
}

interface UseBuildingStatsReturn {
  stats: GetBuildingStatsResponse | undefined;
  isLoading: boolean;
  hasLoaded: boolean;
  error: string | null;
  refetch: () => void;
}

/**
 * Wraps BuildingService.GetBuildingStats. The response carries both the
 * building-level rollup and a `rackHealth` list keyed by rack_id +
 * rack_label so the BuildingCard floor plan can paint per-cell state
 * without a separate listBuildingRacks fetch.
 */
export const useBuildingStats = ({
  buildingId,
  enabled = true,
  pollIntervalMs,
}: UseBuildingStatsOptions): UseBuildingStatsReturn => {
  const read = useCallback(() => buildingsClient.getBuildingStats({ buildingId }), [buildingId]);
  const logError = useCallback(
    (message: string) =>
      console.error("[useBuildingStats] failed to fetch building stats", {
        buildingId: buildingId.toString(),
        error: message,
      }),
    [buildingId],
  );

  // Scope key only includes buildingId — toggling `enabled` (e.g. by
  // viewport gating to throttle polling on /sites cards) must not wipe
  // the last-good stats and force a skeleton on re-reveal. Only a
  // genuine building change should reset the cached snapshot.
  const {
    data: stats,
    isLoading,
    hasLoaded,
    error,
    refetch,
  } = useScopedRead({
    scopeKey: buildingId.toString(),
    read,
    enabled,
    skip: buildingId === 0n,
    pollIntervalMs,
    onError: logError,
  });

  return { stats, isLoading, hasLoaded, error, refetch };
};
