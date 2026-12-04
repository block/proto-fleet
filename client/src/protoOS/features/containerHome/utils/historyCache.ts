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
/** Bucket size for each duration. The entry key holds the duration, so it also fixes the resolution. */
export const historyIntervalMs: Record<Duration, number> = {
  "1h": 60_000,
  "12h": 300_000,
  "24h": 900_000,
  "48h": 900_000,
  "5d": 3_600_000,
};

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
  // The latest window moves with each bucket, so keep only the newest latest
  // window of a series. Otherwise each poll adds an entry for each series.
  if (live)
    for (const [otherKey, other] of entries)
      if (
        other.live &&
        other.seriesKey === entry.seriesKey &&
        other.duration === entry.duration &&
        other.window[1] < entry.window[1]
      )
        entries.delete(otherKey);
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
 * window reads only that window. For the latest window, each series uses its
 * newest cached latest window, and the shown window is the newest of these.
 * Buckets have absolute times, so a series from an older window only lacks the
 * newest buckets until the refresh completes.
 */
export function readCachedHistory(
  adapter: HistoryAdapter,
  { duration, selections, startTime, endTime }: HistoryCacheQuery,
  now = Date.now(),
): { result: ContainerHistoryResult; window: HistoryWindow; fresh: boolean } | undefined {
  ownedBy(adapter);
  const keys = uniqueKeys(selections).map(([key]) => key);
  const found = new Map<string, Entry>();
  for (const entry of entries.values()) {
    if (entry.duration !== duration || !keys.includes(entry.seriesKey)) continue;
    const [start, end] = entry.window;
    if (start !== (startTime ?? end - getDurationMs(duration))) continue;
    if (endTime === undefined ? !entry.live : end !== endTime) continue;
    const other = found.get(entry.seriesKey);
    if (!other || end > other.window[1]) found.set(entry.seriesKey, entry);
  }
  const shown = [...found.values()];
  if (shown.length === 0) return undefined;
  const window = shown.reduce(
    (newest, entry) => (entry.window[1] > newest[1] ? entry.window : newest),
    shown[0]!.window,
  );
  for (const entry of shown) touch(entryKey(entry.seriesKey, duration, entry.window), entry);
  return {
    result: { series: Object.fromEntries(shown.map((entry) => [entry.seriesKey, entry.series])), unavailable: [] },
    window,
    fresh: shown.length === keys.length && shown.every((entry) => isFresh(entry, now) && entry.window[1] === window[1]),
  };
}

const abortError = () => new DOMException("The operation was aborted.", "AbortError");

/**
 * Loads one window of history. Fresh cached series need no request. A series
 * that another view is already loading for the same window joins that request.
 * The remaining series go to the adapter in one request. The adapter limits the
 * parallel queries to one controller across all requests. A shared request is
 * aborted only when every caller that waits for it is aborted.
 */
export async function loadHistory(
  adapter: HistoryAdapter,
  { duration, selections, window, live }: HistoryLoadRequest,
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
          intervalMs: historyIntervalMs[duration],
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
