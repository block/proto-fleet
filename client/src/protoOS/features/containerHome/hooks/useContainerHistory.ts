import { useCallback, useMemo, useState } from "react";
import { HISTORY_POLL_INTERVAL_MS, loadHistory, readCachedHistory } from "../utils/historyCache";
import type { ContainerHistoryResult, ContainerHistorySelection } from "@/protoOS/api/adapters/containerHistory";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import { useAuthRetry } from "@/protoOS/store/hooks/useAuthRetry";
import { beginStoreWrite } from "@/protoOS/store/storeWriteGuard";
import { type Duration, getDurationMs } from "@/shared/components/DurationSelector";
import { usePoll } from "@/shared/hooks/usePoll";

const historyErrors = {
  "clock-unavailable": "Controller time is unavailable.",
  "refresh-failed": "Could not refresh history. Displayed history may be out of date.",
};

interface HistoryOptions {
  startTime?: number;
  endTime?: number;
  requireControllerTime?: boolean;
}

interface HistoryQuery extends HistoryOptions {
  duration: Duration;
  selections: ContainerHistorySelection[];
}

interface Snapshot {
  query: HistoryQuery;
  adapter: ReturnType<typeof useMinerHosting>["adapter"];
  result?: ContainerHistoryResult;
  window?: [number, number];
  pending: boolean;
  error?: keyof typeof historyErrors;
}

/** Query-scoped history stays separate from live telemetry, so a duration change
 * cannot replace current readings or display the previous period's aggregates.
 * Series come from the shared history cache: cached data shows at once and
 * refreshes in the background. */
export function useContainerHistory(
  duration: Duration,
  selections: ContainerHistorySelection[],
  { startTime, endTime, requireControllerTime = false }: HistoryOptions = {},
) {
  const { adapter } = useMinerHosting();
  const authRetry = useAuthRetry();
  const selectionKey = JSON.stringify(selections);
  const query = useMemo<HistoryQuery>(
    () => ({ duration, selections: JSON.parse(selectionKey), startTime, endTime, requireControllerTime }),
    [duration, selectionKey, startTime, endTime, requireControllerTime],
  );
  const params = useMemo(() => ({ adapter, query }), [adapter, query]);
  const [snapshot, setSnapshot] = useState<Snapshot>();
  const enabled = Boolean(adapter?.getContainerHistory) && query.selections.length > 0;
  const cached = useMemo<Snapshot | undefined>(() => {
    const entry = enabled && adapter ? readCachedHistory(adapter, query) : undefined;
    return entry && { query, adapter, result: entry.result, window: entry.window, pending: !entry.fresh };
  }, [enabled, adapter, query]);
  const fetchData = useCallback(
    async (signal: AbortSignal) => {
      if (!adapter?.getContainerHistory) return;
      const snapshotForQuery = (previous: Snapshot | undefined): Snapshot =>
        previous?.query === query && previous.adapter === adapter
          ? previous
          : (cached ?? { query, adapter, pending: true });
      const intervalMs = { "1h": 60_000, "12h": 300_000, "24h": 900_000, "48h": 900_000, "5d": 3_600_000 }[
        query.duration
      ];
      const accept = beginStoreWrite(`container-home:history:${JSON.stringify(query)}`);
      let end = query.endTime;
      if (end === undefined) {
        let now = query.requireControllerTime ? (adapter.telemetryNow?.() ?? NaN) : Date.now();
        if (query.requireControllerTime && !Number.isFinite(now)) {
          // Share any clock refresh already started by the app or by live telemetry.
          await adapter.resumeTelemetryClock?.({ signal }).catch(() => undefined);
          if (signal.aborted || !accept()) return;
          now = adapter.telemetryNow?.() ?? NaN;
          if (!Number.isFinite(now)) {
            setSnapshot((previous) => ({ ...snapshotForQuery(previous), pending: false, error: "clock-unavailable" }));
            return;
          }
        }
        end = Math.floor(now / intervalMs) * intervalMs;
      }
      const window: [number, number] = [query.startTime ?? end - getDurationMs(query.duration), end];
      // Keep the displayed period and stale warning until fresh data arrives.
      setSnapshot((previous) => {
        const current = snapshotForQuery(previous);
        return { ...current, window: current.window ?? window, pending: true };
      });
      const onRefreshFailure = () => {
        if (!signal.aborted && accept())
          setSnapshot((previous) => ({
            ...snapshotForQuery(previous),
            pending: false,
            error: "refresh-failed",
          }));
      };
      await authRetry({
        signal,
        request: (options) =>
          loadHistory(
            adapter,
            {
              duration: query.duration,
              selections: query.selections,
              window,
              intervalMs,
              live: query.endTime === undefined,
            },
            options,
          ),
        onSuccess: (result) => {
          // The adapter resolves per-metric failures as unavailable entries.
          // An empty successful series is valid; no successful series is a failed refresh.
          if (result.unavailable.length > 0 && !Object.values(result.series).some(Boolean)) {
            onRefreshFailure();
            return;
          }
          if (!signal.aborted && accept()) setSnapshot({ query, adapter, result, window, pending: false });
        },
        onError: onRefreshFailure,
      });
    },
    [adapter, authRetry, query, cached],
  );
  const current = enabled && snapshot?.query === query && snapshot.adapter === adapter ? snapshot : cached;
  // A fixed window stops polling only after a successful load. A failed refresh of
  // cached history keeps polling, so a transient failure cannot leave it stale.
  const loadedFixedWindow =
    query.endTime !== undefined && current?.result !== undefined && !current.pending && !current.error;
  usePoll({
    fetchData,
    params,
    enabled: enabled && !loadedFixedWindow,
    poll: true,
    pollIntervalMs: HISTORY_POLL_INTERVAL_MS,
  });
  return {
    result: current?.result,
    window: current?.window,
    pending: enabled && (current?.pending ?? true),
    error: current?.error && historyErrors[current.error],
    clockUnavailable: current?.error === "clock-unavailable",
  };
}
