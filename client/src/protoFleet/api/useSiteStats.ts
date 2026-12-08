import { useCallback } from "react";

import { sitesClient } from "@/protoFleet/api/clients";
import { type GetSiteStatsResponse } from "@/protoFleet/api/generated/sites/v1/sites_pb";
import { useScopedRead } from "@/protoFleet/api/useScopedRead";

interface UseSiteStatsOptions {
  siteId: bigint;
  // When false the hook skips fetching and stays in the loading state.
  // Use to defer until the parent has a real site id.
  enabled?: boolean;
  pollIntervalMs?: number;
}

interface UseSiteStatsReturn {
  stats: GetSiteStatsResponse | undefined;
  isLoading: boolean;
  hasLoaded: boolean;
  error: string | null;
  refetch: () => void;
}

/**
 * Wraps SiteService.GetSiteStats with the read behavior of `useScopedRead`:
 * loading only for the first read, last good data on a failed poll.
 *
 * Scope is server-side: every device with site_id matching the request
 * (racked or directly site-attached).
 */
export const useSiteStats = ({ siteId, enabled = true, pollIntervalMs }: UseSiteStatsOptions): UseSiteStatsReturn => {
  const read = useCallback(() => sitesClient.getSiteStats({ siteId }), [siteId]);
  const logError = useCallback(
    (message: string) =>
      console.error("[useSiteStats] failed to fetch site stats", { siteId: siteId.toString(), error: message }),
    [siteId],
  );

  // The scope key is the siteId only (not `enabled`) so viewport-gated
  // callers can suspend and resume polling without dropping the last-good
  // stats — matching useBuildingStats.
  const {
    data: stats,
    isLoading,
    hasLoaded,
    error,
    refetch,
  } = useScopedRead({
    scopeKey: siteId.toString(),
    read,
    enabled,
    skip: siteId === 0n,
    pollIntervalMs,
    onError: logError,
  });

  return { stats, isLoading, hasLoaded, error, refetch };
};
