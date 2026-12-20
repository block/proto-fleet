import { useCallback, useEffect, useMemo, useRef } from "react";

import { isAbortError } from "@/shared/utils/abort";

interface UsePollProps {
  /**
   * Fetches one tick. Receives the effect run's `AbortSignal` — thread it into
   * the request (`request({ signal })` / adapter `{ signal }`) so navigation or
   * unmount cancels in-flight work instead of leaving it to saturate the
   * connection pool. The signal may be ignored by callers that make no request.
   *
   * The return value sets the timing. If `fetchData` returns a promise, the
   * hook waits for it and then waits `pollIntervalMs`, so two fetches never
   * overlap. If `fetchData` returns nothing, the next fetch starts
   * `pollIntervalMs` after the call, which keeps a fixed rate.
   */
  fetchData: (signal: AbortSignal) => Promise<void> | void;
  params?: any;
  /** When true, schedule recurring fetches after each response. When false, only the initial fetch runs. */
  poll?: boolean;
  /** A function chooses the next delay after a response; undefined stops until refetch or visibility recovery. */
  pollIntervalMs?: number | (() => number | undefined);
  /** Gates the entire hook. When false, no fetches or polls run at all. @default true */
  enabled?: boolean;
  /**
   * When false, the first fetch of each run waits `pollIntervalMs`. Use it when
   * other code makes the initial fetch. When `poll` is also false, a run starts
   * with no fetch.
   * @default true
   */
  immediate?: boolean;
  /**
   * When true, no fetch starts while the page is hidden. The hook fetches each
   * time the page becomes visible again, also when `poll` is false. Then it
   * continues at the interval. A fetch that is in flight when the page becomes
   * hidden is not cancelled.
   * @default false
   */
  pauseWhenHidden?: boolean;
}

interface UsePollResult {
  /**
   * Fetches now, then continues at the interval. A fetch that is in flight is
   * cancelled through its signal, so its late response cannot replace newer
   * data. Does nothing while `enabled` is false. With `pauseWhenHidden`, a
   * hidden page delays the fetch until it is visible.
   */
  refetch: () => void;
}

const noop = () => {};

const usePoll = ({
  fetchData,
  params,
  poll,
  pollIntervalMs = 10 * 1000,
  enabled = true,
  immediate = true,
  pauseWhenHidden = false,
}: UsePollProps): UsePollResult => {
  const fetchDataRef = useRef(fetchData);

  // Keep fetchData ref up to date
  // store this in a ref to avoid re-running the effect below on every
  // render in the case that usePoll is called inline without memoizing fetchData
  useEffect(() => {
    fetchDataRef.current = fetchData;
  }, [fetchData]);

  // The active effect run fills this in, so the stable `refetch` reaches its state.
  const refetchRef = useRef<() => void>(noop);
  const refetch = useCallback(() => refetchRef.current(), []);

  useEffect(() => {
    if (!enabled) return undefined;

    // Effect-local cancellation. Each effect run gets its own `alive`
    // flag and `timeoutId`. Cleanup flips this run's flag and clears
    // its timeout — so the in-flight fetch's continuation can't
    // accidentally schedule a follow-up after the user toggles
    // `enabled` off and back on (e.g. a BuildingCard scrolling out and
    // back into the viewport before its request resolves). Using a
    // shared ref here would let the new effect's `alive = true` reset
    // the flag the old continuation reads, attaching a second
    // concurrent poll loop to the same card.
    let alive = true;
    let timeoutId: ReturnType<typeof setTimeout> | null = null;
    let inFlight = false;
    // One controller for this effect run, unless `refetch` replaces it. Cleanup
    // aborts it, cancelling the in-flight request so it stops running (and
    // frees its HTTP connection) the moment the user navigates away or toggles
    // `enabled` — rather than running to completion and saturating the pool
    // behind the next view.
    let controller = new AbortController();

    const isPaused = () => pauseWhenHidden && document.visibilityState === "hidden";

    const clearTimer = () => {
      if (timeoutId !== null) {
        clearTimeout(timeoutId);
        timeoutId = null;
      }
    };

    const fetchNow = async () => {
      clearTimer();
      // While the page is hidden, the visibility listener starts the next fetch.
      if (!alive || inFlight || isPaused()) return;

      const fetchController = controller;
      inFlight = true;
      try {
        await fetchDataRef.current(fetchController.signal);
      } catch (error) {
        // An abort from our own cleanup or from `refetch` is expected, not a
        // failure. Everything else is handled inside fetchData; log the rest.
        if (!isAbortError(error, fetchController.signal)) console.error("Poll request failed:", error);
      }
      // `refetch` cancelled this fetch. The fetch that replaced it schedules the next one.
      if (fetchController !== controller) return;
      inFlight = false;
      scheduleNext();
    };

    // Schedule next poll only if this effect run is still alive and
    // polling is enabled.
    const scheduleNext = () => {
      if (alive && poll && !isPaused()) {
        const delay = typeof pollIntervalMs === "function" ? pollIntervalMs() : pollIntervalMs;
        if (delay !== undefined) timeoutId = setTimeout(fetchNow, delay);
      }
    };

    const onVisibilityChange = () => {
      if (document.visibilityState === "hidden") {
        clearTimer();
      } else {
        void fetchNow();
      }
    };

    refetchRef.current = () => {
      if (inFlight) {
        controller.abort();
        controller = new AbortController();
        inFlight = false;
      }
      void fetchNow();
    };

    if (pauseWhenHidden) document.addEventListener("visibilitychange", onVisibilityChange);

    // Start polling
    if (immediate) {
      void fetchNow();
    } else {
      scheduleNext();
    }

    return () => {
      alive = false;
      controller.abort();
      clearTimer();
      if (pauseWhenHidden) document.removeEventListener("visibilitychange", onVisibilityChange);
      refetchRef.current = noop;
    };
  }, [enabled, params, poll, pollIntervalMs, immediate, pauseWhenHidden]);

  return useMemo(() => ({ refetch }), [refetch]);
};

export { usePoll };
