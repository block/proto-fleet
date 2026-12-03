import {
  containerHistoryKey,
  type ContainerHistoryResult,
  type ContainerHistorySelection,
} from "@/protoOS/api/adapters/containerHistory";
import type { AdapterRequestOptions, MinerAdapter } from "@/protoOS/api/adapters/types";
import type { MetricTimeSeries } from "@/protoOS/store/contract";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { type Duration, getDurationMs } from "@/shared/components/DurationSelector";

/**
 * Per-series chart history shared by every history view of one device. Each tab
 * requests a different set of series and remounts on navigation, so without this
 * cache, returning to a chart loads all of its series again.
 *
 * The cache holds data for one device only. A different adapter or a device reset
 * (store connection generation) clears it, so one device never shows another
 * device's history.
 */

export const HISTORY_POLL_INTERVAL_MS = 30_000;
/** Shorter than the poll interval, so each poll tick refreshes even with timer jitter. */
export const HISTORY_STALE_MS = HISTORY_POLL_INTERVAL_MS - 5_000;
const MAX_ENTRIES = 200;

type HistoryAdapter = Pick<MinerAdapter, "getContainerHistory">;
type HistoryWindow = [number, number];

interface Entry {
  seriesKey: string;
  duration: Duration;
  window: HistoryWindow;
  /** Fetched as the latest window, so it can stand in for a later latest window. */
  live: boolean;
  series: MetricTimeSeries;
  fetchedAt: number;
}

interface Batch {
  controller: AbortController;
  waiters: number;
  settled: boolean;
  keys: string[];
  promise: Promise<ContainerHistoryResult>;
}

interface HistoryCacheQuery {
  duration: Duration;
  selections: ContainerHistorySelection[];
  /** Fixed window. Omit both for the latest window. */
  startTime?: number;
  endTime?: number;
}

export interface HistoryLoadRequest {
  duration: Duration;
  selections: ContainerHistorySelection[];
  window: HistoryWindow;
  intervalMs: number;
  live: boolean;
}

let owner: { adapter: HistoryAdapter; generation: number } | undefined;
// Map iteration order is insertion order; reinserting on use keeps it least recently used first.
const entries = new Map<string, Entry>();
const inFlight = new Map<string, Batch>();

const entryKey = (seriesKey: string, duration: Duration, [start, end]: HistoryWindow) =>
  `${seriesKey}|${duration}|${start}|${end}`;

const uniqueKeys = (selections: ContainerHistorySelection[]) => [
  ...new Map(selections.map((selection) => [containerHistoryKey(selection), selection])).entries(),
];

/** Clears the cache when the adapter or the device changes. */
const ownedBy = (adapter: HistoryAdapter) => {
  const generation = useMinerStore.getState().connectionGeneration;
  if (owner?.adapter !== adapter || owner.generation !== generation) {
    entries.clear();
    inFlight.clear();
    owner = { adapter, generation };
  }
  return owner;
};

const touch = (key: string, entry: Entry) => {
  entries.delete(key);
  entries.set(key, entry);
};

const store = (entry: Entry) => {
  const key = entryKey(entry.seriesKey, entry.duration, entry.window);
  const live = entry.live || entries.get(key)?.live === true;
  touch(key, { ...entry, live });
  while (entries.size > MAX_ENTRIES) entries.delete(entries.keys().next().value!);
};

/** Later callers start a new request instead of joining a settled or aborted one. */
const release = (batch: Batch) => {
  for (const key of batch.keys) if (inFlight.get(key) === batch) inFlight.delete(key);
};

/**
 * A caller stops waiting for a batch. A batch that nobody waits for is aborted.
 * The abort waits one microtask: on navigation, the old view aborts in the same
 * React commit before the new view starts, and the new view can still join.
 */
const leave = (batch: Batch) => {
  batch.waiters -= 1;
  if (batch.waiters > 0 || batch.settled) return;
  queueMicrotask(() => {
    if (batch.waiters > 0 || batch.settled) return;
    release(batch);
    batch.controller.abort();
  });
};

const isFresh = (entry: Entry, now: number) => now - entry.fetchedAt < HISTORY_STALE_MS;

/**
 * The cached history to show at once for a query, before any request. A fixed
 * window reads only that window. The latest window can have moved since the last
 * fetch, so it uses the cached latest window that covers the most series.
 */
export function readCachedHistory(
  adapter: HistoryAdapter,
  { duration, selections, startTime, endTime }: HistoryCacheQuery,
  now = Date.now(),
): { result: ContainerHistoryResult; window: HistoryWindow; fresh: boolean } | undefined {
  ownedBy(adapter);
  const keys = uniqueKeys(selections).map(([key]) => key);
  const candidates = new Map<string, Entry[]>();
  for (const entry of entries.values()) {
    if (entry.duration !== duration || !keys.includes(entry.seriesKey)) continue;
    const [start, end] = entry.window;
    const sameStart = start === (startTime ?? end - getDurationMs(duration));
    if (!sameStart || (endTime === undefined ? !entry.live : end !== endTime)) continue;
    const id = `${start}|${end}`;
    candidates.set(id, [...(candidates.get(id) ?? []), entry]);
  }
  let best: Entry[] | undefined;
  for (const group of candidates.values()) {
    if (
      !best ||
      group.length > best.length ||
      (group.length === best.length && group[0]!.window[1] > best[0]!.window[1])
    )
      best = group;
  }
  if (!best) return undefined;
  for (const entry of best) touch(entryKey(entry.seriesKey, duration, entry.window), entry);
  return {
    result: {
      series: Object.fromEntries(best.map((entry) => [entry.seriesKey, entry.series])),
      unavailable: [],
    },
    window: best[0]!.window,
    fresh: best.length === keys.length && best.every((entry) => isFresh(entry, now)),
  };
}

const abortError = () => new DOMException("The operation was aborted.", "AbortError");

/**
 * Loads one window of history. Fresh cached series need no request. A series
 * that another view is already loading for the same window joins that request.
 * The remaining series go to the adapter in one request, which keeps the
 * adapter's request concurrency limit. A shared request is aborted only when
 * every caller that waits for it is aborted.
 */
export async function loadHistory(
  adapter: HistoryAdapter,
  { duration, selections, window, intervalMs, live }: HistoryLoadRequest,
  options: AdapterRequestOptions = {},
): Promise<ContainerHistoryResult> {
  const { signal } = options;
  if (signal?.aborted) throw abortError();
  const cacheOwner = ownedBy(adapter);
  const now = Date.now();
  const series: ContainerHistoryResult["series"] = {};
  const batches = new Set<Batch>();
  const missing: [string, ContainerHistorySelection][] = [];
  const keys = uniqueKeys(selections);
  for (const [seriesKey, selection] of keys) {
    const key = entryKey(seriesKey, duration, window);
    const entry = entries.get(key);
    const pending = inFlight.get(key);
    if (entry && isFresh(entry, now)) {
      touch(key, entry);
      series[seriesKey] = entry.series;
    } else if (pending) batches.add(pending);
    else missing.push([seriesKey, selection]);
  }

  if (missing.length > 0) {
    const controller = new AbortController();
    const batch: Batch = {
      controller,
      waiters: 0,
      settled: false,
      keys: missing.map(([seriesKey]) => entryKey(seriesKey, duration, window)),
      promise: adapter.getContainerHistory!(
        {
          startTime: new Date(window[0]).toISOString(),
          endTime: new Date(window[1]).toISOString(),
          intervalMs,
          selections: missing.map(([, selection]) => selection),
        },
        { ...options, signal: controller.signal },
      ).then((result) => {
        if (!controller.signal.aborted && owner === cacheOwner) {
          const fetchedAt = Date.now();
          for (const [seriesKey] of missing) {
            const fetched = result.series[seriesKey];
            if (fetched) store({ seriesKey, duration, window, live, series: fetched, fetchedAt });
          }
        }
        return result;
      }),
    };
    const settle = () => {
      batch.settled = true;
      release(batch);
    };
    batch.promise.then(settle, settle);
    for (const key of batch.keys) inFlight.set(key, batch);
    batches.add(batch);
  }

  for (const batch of batches) batch.waiters += 1;
  // Leave once, on abort or when the wait ends. After a rejected batch, this also
  // aborts any other batch of this call that nobody else waits for.
  let left = false;
  const leaveAll = () => {
    if (left) return;
    left = true;
    for (const batch of batches) leave(batch);
  };
  let onAbort: (() => void) | undefined;
  const aborted = new Promise<never>((_, reject) => {
    onAbort = () => {
      leaveAll();
      reject(abortError());
    };
    signal?.addEventListener("abort", onAbort, { once: true });
  });
  try {
    const results = await Promise.race([Promise.all([...batches].map((batch) => batch.promise)), aborted]);
    for (const result of results) for (const [seriesKey] of keys) series[seriesKey] ??= result.series[seriesKey];
  } finally {
    if (onAbort) signal?.removeEventListener("abort", onAbort);
    leaveAll();
  }
  return {
    series: Object.fromEntries(
      keys.flatMap(([seriesKey]) => (series[seriesKey] ? [[seriesKey, series[seriesKey]]] : [])),
    ),
    unavailable: keys.flatMap(([seriesKey]) => (series[seriesKey] ? [] : [seriesKey])),
  };
}
