import { type ReactNode, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Code } from "@connectrpc/connect";

import { type SiteWithCounts } from "@/protoFleet/api/generated/sites/v1/sites_pb";
import { useSites } from "@/protoFleet/api/sites";
import { SitesContext, type SitesContextValue } from "@/protoFleet/api/SitesContext";
import { POLL_INTERVAL_MS } from "@/protoFleet/constants/polling";
import { useHasPermission } from "@/protoFleet/store";
import { useFleetStore } from "@/protoFleet/store/useFleetStore";
import { usePoll } from "@/shared/hooks/usePoll";

// Single owner of the org's `ListSites` response. Mounted once in the app
// shell (AppLayout) above PageHeader and every routed page so the picker and
// the page tables share one fetch + poll instead of each firing their own.
export const SitesProvider = ({ children }: { children: ReactNode }) => {
  // The global catalog feeds Fleet, Dashboard, and navigation consumers that
  // require complete site records. Maintenance-only callers use a separate,
  // redacted options fetch so those rows never leak into fleet consumers.
  const canAccessSiteCatalog = useHasPermission("site:read");
  const { listSites } = useSites();
  // Bumped by the site create / rename / delete flows; re-runs the poll effect
  // so a just-mutated site shows up without waiting for the next tick.
  const sitesRevision = useFleetStore((state) => state.ui.sitesRevision);

  const [sites, setSites] = useState<SiteWithCounts[] | undefined>(canAccessSiteCatalog ? undefined : []);
  const [sitesError, setSitesError] = useState<string | null>(null);
  const [sitesLoaded, setSitesLoaded] = useState(false);
  const [sitesSettled, setSitesSettled] = useState(!canAccessSiteCatalog);
  const [sitesPermissionDenied, setSitesPermissionDenied] = useState(false);

  // Tracks the in-flight ListSites request. A mutation fires both a direct
  // refetchSites() and a sitesRevision bump, and the 15s poll can overlap a
  // manual refetch — so without sequencing a slow older response could land
  // after a newer one and resurrect a deleted site or revert a rename.
  // Aborting the previous request before starting a new one keeps state
  // monotonic: listSites skips onSuccess once its signal aborts, and the
  // error callback below ignores a superseded request.
  const abortRef = useRef<AbortController | null>(null);

  const fetchSites = useCallback(() => {
    abortRef.current?.abort();
    const controller = new AbortController();
    abortRef.current = controller;
    return listSites({
      signal: controller.signal,
      onSuccess: (rows) => {
        setSites(rows);
        setSitesError(null);
        setSitesLoaded(true);
        setSitesSettled(true);
        setSitesPermissionDenied(false);
      },
      onError: (msg, code) => {
        // listSites ignores the abort error of an aborted request, but it
        // reports a server error also after an abort. Such an error must not
        // replace the state of the request that superseded this one.
        if (controller.signal.aborted) return;
        setSitesError(msg);
        setSitesSettled(true);
        if (code === Code.PermissionDenied) {
          setSitesPermissionDenied(true);
          // The catalog is genuinely inaccessible now (e.g. a mid-session
          // server-side authz change), so drop the last-good list — otherwise
          // picker consumers, which only read `sites`/`sitesError`, keep
          // rendering stale site names and allow selecting them.
          setSites([]);
        } else {
          // Preserve last-good list across transient errors; only fall to []
          // on the initial-load failure path.
          setSites((prev) => prev ?? []);
        }
      },
    });
  }, [listSites]);

  // Abort any in-flight request on unmount to avoid setState-after-unmount.
  useEffect(() => () => abortRef.current?.abort(), []);

  // Ref-counted opt-in polling. The catalog is one-shot by default (initial
  // fetch on mount + refetch when sitesRevision bumps), so header-only routes
  // like /settings/* don't run the ListSites count/telemetry rollups every
  // 15s. Pages that render live site tables/cards call useSitesPolling() to
  // register while mounted; the shared fetch polls while at least one is
  // active, keeping the single-fetch guarantee.
  const [activePollers, setActivePollers] = useState(0);
  const registerSitesPoll = useCallback(() => {
    setActivePollers((n) => n + 1);
    return () => setActivePollers((n) => Math.max(0, n - 1));
  }, []);

  // One-shot fetch: on mount and whenever a mutation bumps sitesRevision.
  // `poll: false` means usePoll never schedules recurring work — critically,
  // `poll` is a constant, so registering/unregistering a poller below can't
  // change this hook's deps and retrigger an immediate refetch.
  usePoll({
    fetchData: fetchSites,
    params: sitesRevision,
    poll: false,
    pollIntervalMs: POLL_INTERVAL_MS,
    enabled: canAccessSiteCatalog,
  });

  // Recurring refresh while a consumer has opted in. Deliberately does NOT lead
  // with an immediate fetch (usePoll would): the one-shot above already owns
  // mount/revision loads, so re-fetching the moment a Fleet route registers
  // would fire a second ListSites rollup on entry — the duplicate work this
  // refactor removes. The first poll lands one interval later.
  useEffect(() => {
    if (!canAccessSiteCatalog || activePollers === 0) return undefined;
    let alive = true;
    let timeoutId: ReturnType<typeof setTimeout> | null = null;
    const scheduleNext = () => {
      timeoutId = setTimeout(async () => {
        if (!alive) return;
        await fetchSites();
        if (alive) scheduleNext();
      }, POLL_INTERVAL_MS);
    };
    scheduleNext();
    return () => {
      alive = false;
      if (timeoutId !== null) clearTimeout(timeoutId);
    };
  }, [canAccessSiteCatalog, activePollers, fetchSites]);

  const value = useMemo<SitesContextValue>(
    () => ({
      sites,
      sitesError,
      sitesLoaded,
      sitesSettled,
      sitesPermissionDenied,
      siteCatalogAccessGranted: canAccessSiteCatalog && sitesLoaded && !sitesPermissionDenied,
      refetchSites: fetchSites,
      registerSitesPoll,
    }),
    [
      sites,
      sitesError,
      sitesLoaded,
      sitesSettled,
      sitesPermissionDenied,
      canAccessSiteCatalog,
      fetchSites,
      registerSitesPoll,
    ],
  );

  return <SitesContext.Provider value={value}>{children}</SitesContext.Provider>;
};
