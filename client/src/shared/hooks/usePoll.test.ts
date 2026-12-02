import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { Code, ConnectError } from "@connectrpc/connect";

import { usePoll } from "./usePoll";

describe("usePoll", () => {
  test("hands fetchData a live (non-aborted) AbortSignal", async () => {
    const fetchData = vi.fn(async (_signal: AbortSignal) => {});

    renderHook(() => usePoll({ fetchData, poll: false }));

    await waitFor(() => expect(fetchData).toHaveBeenCalledTimes(1));
    const signal = fetchData.mock.calls[0][0];
    expect(signal).toBeInstanceOf(AbortSignal);
    expect(signal.aborted).toBe(false);
  });

  test("aborts the in-flight signal on unmount", async () => {
    let capturedSignal: AbortSignal | undefined;
    // Never resolve, so the request is still 'in flight' when we unmount.
    const fetchData = vi.fn((signal: AbortSignal) => {
      capturedSignal = signal;
      return new Promise<void>(() => {});
    });

    const { unmount } = renderHook(() => usePoll({ fetchData, poll: true }));

    await waitFor(() => expect(fetchData).toHaveBeenCalledTimes(1));
    expect(capturedSignal?.aborted).toBe(false);

    unmount();
    expect(capturedSignal?.aborted).toBe(true);
  });

  test("aborts the previous run's signal when params change", async () => {
    const signals: AbortSignal[] = [];
    const fetchData = vi.fn((signal: AbortSignal) => {
      signals.push(signal);
      return new Promise<void>(() => {});
    });

    const { rerender } = renderHook(({ params }) => usePoll({ fetchData, params, poll: true }), {
      initialProps: { params: "a" },
    });

    await waitFor(() => expect(fetchData).toHaveBeenCalledTimes(1));

    rerender({ params: "b" });
    await waitFor(() => expect(fetchData).toHaveBeenCalledTimes(2));

    // The first run's signal is aborted by its cleanup; the new run's is live.
    expect(signals[0].aborted).toBe(true);
    expect(signals[1].aborted).toBe(false);
  });
});

describe("usePoll timing", () => {
  const INTERVAL_MS = 1_000;
  let visibility: ReturnType<typeof vi.spyOn>;

  const advance = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));
  const setPageHidden = (hidden: boolean) => {
    visibility.mockReturnValue(hidden ? "hidden" : "visible");
    act(() => void document.dispatchEvent(new Event("visibilitychange")));
  };
  /** A fetchData whose promises the test resolves one by one. */
  const pendingFetches = () => {
    const resolvers: (() => void)[] = [];
    const fetchData = vi.fn((_signal: AbortSignal) => new Promise<void>((resolve) => resolvers.push(resolve)));
    const resolveNext = () => act(async () => resolvers.shift()?.());
    return { fetchData, resolveNext };
  };

  beforeEach(() => {
    vi.useFakeTimers();
    visibility = vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible");
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  test("waits for the response, then for the interval", async () => {
    const { fetchData, resolveNext } = pendingFetches();
    renderHook(() => usePoll({ fetchData, poll: true, pollIntervalMs: INTERVAL_MS }));
    expect(fetchData).toHaveBeenCalledTimes(1);

    // The interval does not start while the first request is in flight.
    await advance(INTERVAL_MS * 3);
    expect(fetchData).toHaveBeenCalledTimes(1);

    await resolveNext();
    await advance(INTERVAL_MS - 1);
    expect(fetchData).toHaveBeenCalledTimes(1);
    await advance(1);
    expect(fetchData).toHaveBeenCalledTimes(2);
  });

  test("keeps a fixed rate when fetchData returns nothing", async () => {
    const fetchData = vi.fn();
    renderHook(() => usePoll({ fetchData, poll: true, pollIntervalMs: INTERVAL_MS }));
    await advance(INTERVAL_MS * 3);
    expect(fetchData).toHaveBeenCalledTimes(4);
  });

  test("fetches one time only when poll is false", async () => {
    const fetchData = vi.fn();
    renderHook(() => usePoll({ fetchData, poll: false, pollIntervalMs: INTERVAL_MS }));
    await advance(INTERVAL_MS * 3);
    expect(fetchData).toHaveBeenCalledTimes(1);
  });

  test("continues to poll on a hidden page by default", async () => {
    const fetchData = vi.fn();
    renderHook(() => usePoll({ fetchData, poll: true, pollIntervalMs: INTERVAL_MS }));
    setPageHidden(true);
    await advance(INTERVAL_MS * 2);
    expect(fetchData).toHaveBeenCalledTimes(3);
  });

  describe("failed fetches", () => {
    test("logs a failure one time and schedules the next fetch", async () => {
      const consoleError = vi.spyOn(console, "error").mockImplementation(() => {});
      const failure = new Error("offline");
      const fetchData = vi.fn().mockRejectedValueOnce(failure).mockResolvedValue(undefined);
      renderHook(() => usePoll({ fetchData, poll: true, pollIntervalMs: INTERVAL_MS }));
      await advance(0);
      expect(consoleError).toHaveBeenCalledExactlyOnceWith("Poll request failed:", failure);

      await advance(INTERVAL_MS);
      expect(fetchData).toHaveBeenCalledTimes(2);
      expect(consoleError).toHaveBeenCalledOnce();
    });

    test.each([
      ["an AbortError", () => new DOMException("The operation was aborted.", "AbortError")],
      ["a Connect canceled error", () => new ConnectError("The operation was aborted.", Code.Canceled)],
    ])("does not log %s from a fetch that refetch cancels, and adds no timer", async (_name, abortError) => {
      const consoleError = vi.spyOn(console, "error").mockImplementation(() => {});
      const resolvers: (() => void)[] = [];
      const fetchData = vi.fn(
        (signal: AbortSignal) =>
          new Promise<void>((resolve, reject) => {
            resolvers.push(resolve);
            signal.addEventListener("abort", () => reject(abortError()));
          }),
      );
      const { result } = renderHook(() => usePoll({ fetchData, poll: true, pollIntervalMs: INTERVAL_MS }));

      act(() => result.current.refetch());
      await advance(0);
      expect(consoleError).not.toHaveBeenCalled();
      expect(vi.getTimerCount()).toBe(0);

      // Only the fetch that replaced the cancelled one schedules the next fetch.
      await act(async () => resolvers[1]());
      await advance(INTERVAL_MS);
      expect(fetchData).toHaveBeenCalledTimes(3);
    });
  });

  describe("immediate: false", () => {
    test("waits one interval before the first fetch", async () => {
      const fetchData = vi.fn();
      renderHook(() => usePoll({ fetchData, poll: true, pollIntervalMs: INTERVAL_MS, immediate: false }));
      await advance(INTERVAL_MS - 1);
      expect(fetchData).not.toHaveBeenCalled();
      await advance(1);
      expect(fetchData).toHaveBeenCalledTimes(1);
      await advance(INTERVAL_MS);
      expect(fetchData).toHaveBeenCalledTimes(2);
    });

    test("waits one interval again when params change", async () => {
      const fetchData = vi.fn();
      const { rerender } = renderHook(
        ({ params }) => usePoll({ fetchData, params, poll: true, pollIntervalMs: INTERVAL_MS, immediate: false }),
        { initialProps: { params: "a" } },
      );
      await advance(INTERVAL_MS - 1);
      rerender({ params: "b" });
      await advance(INTERVAL_MS - 1);
      expect(fetchData).not.toHaveBeenCalled();
      await advance(1);
      expect(fetchData).toHaveBeenCalledTimes(1);
    });

    test("does not fetch when poll is false", async () => {
      const fetchData = vi.fn();
      renderHook(() => usePoll({ fetchData, poll: false, pollIntervalMs: INTERVAL_MS, immediate: false }));
      await advance(INTERVAL_MS * 3);
      expect(fetchData).not.toHaveBeenCalled();
    });
  });

  describe("refetch", () => {
    test("has a stable identity", () => {
      const { result, rerender } = renderHook(({ params }) => usePoll({ fetchData: vi.fn(), params }), {
        initialProps: { params: "a" },
      });
      const first = result.current.refetch;
      rerender({ params: "b" });
      expect(result.current.refetch).toBe(first);
    });

    test("fetches now and starts the interval again", async () => {
      const fetchData = vi.fn();
      const { result } = renderHook(() => usePoll({ fetchData, poll: true, pollIntervalMs: INTERVAL_MS }));
      await advance(INTERVAL_MS / 2);
      expect(fetchData).toHaveBeenCalledTimes(1);

      act(() => result.current.refetch());
      await advance(0);
      expect(fetchData).toHaveBeenCalledTimes(2);

      // The fetch that was due at INTERVAL_MS does not run. The next one is
      // one interval after the refetch.
      await advance(INTERVAL_MS - 1);
      expect(fetchData).toHaveBeenCalledTimes(2);
      await advance(1);
      expect(fetchData).toHaveBeenCalledTimes(3);
    });

    test("fetches when poll is false", async () => {
      const fetchData = vi.fn();
      const { result } = renderHook(() => usePoll({ fetchData, poll: false }));
      act(() => result.current.refetch());
      await advance(INTERVAL_MS * 3);
      expect(fetchData).toHaveBeenCalledTimes(2);
    });

    test("cancels the fetch in flight and starts a new one", async () => {
      const { fetchData, resolveNext } = pendingFetches();
      const { result } = renderHook(() => usePoll({ fetchData, poll: true, pollIntervalMs: INTERVAL_MS }));
      expect(fetchData).toHaveBeenCalledTimes(1);

      act(() => result.current.refetch());
      expect(fetchData).toHaveBeenCalledTimes(2);
      expect(fetchData.mock.calls[0][0].aborted).toBe(true);
      expect(fetchData.mock.calls[1][0].aborted).toBe(false);

      // The cancelled fetch completes late. It does not start the interval.
      await resolveNext();
      await advance(INTERVAL_MS * 3);
      expect(fetchData).toHaveBeenCalledTimes(2);

      // The new fetch completes. The interval starts after it.
      await resolveNext();
      await advance(INTERVAL_MS);
      expect(fetchData).toHaveBeenCalledTimes(3);
    });

    test("does not cancel a fetch that is complete", async () => {
      const fetchData = vi.fn(async (_signal: AbortSignal) => {});
      const { result } = renderHook(() => usePoll({ fetchData, poll: false }));
      await advance(0);
      act(() => result.current.refetch());
      await advance(0);
      expect(fetchData).toHaveBeenCalledTimes(2);
      expect(fetchData.mock.calls[0][0].aborted).toBe(false);
      expect(fetchData.mock.calls[1][0]).toBe(fetchData.mock.calls[0][0]);
    });

    test("does nothing while the hook is disabled", async () => {
      const fetchData = vi.fn();
      const { result } = renderHook(() => usePoll({ fetchData, poll: true, enabled: false }));
      act(() => result.current.refetch());
      await advance(INTERVAL_MS * 3);
      expect(fetchData).not.toHaveBeenCalled();
    });

    test("does nothing after unmount", async () => {
      const fetchData = vi.fn();
      const { result, unmount } = renderHook(() => usePoll({ fetchData, poll: false }));
      unmount();
      act(() => result.current.refetch());
      await advance(INTERVAL_MS);
      expect(fetchData).toHaveBeenCalledTimes(1);
    });
  });

  describe("pauseWhenHidden", () => {
    const renderPaused = (fetchData: (signal: AbortSignal) => Promise<void> | void, immediate = true) =>
      renderHook(() =>
        usePoll({ fetchData, poll: true, pollIntervalMs: INTERVAL_MS, pauseWhenHidden: true, immediate }),
      );

    test("waits for a visible page before the first fetch", async () => {
      visibility.mockReturnValue("hidden");
      const fetchData = vi.fn();
      renderPaused(fetchData);
      await advance(INTERVAL_MS * 3);
      expect(fetchData).not.toHaveBeenCalled();
      expect(vi.getTimerCount()).toBe(0);

      setPageHidden(false);
      expect(fetchData).toHaveBeenCalledTimes(1);
    });

    test("stops while the page is hidden and fetches when it is visible again", async () => {
      const fetchData = vi.fn();
      renderPaused(fetchData);
      await advance(INTERVAL_MS);
      expect(fetchData).toHaveBeenCalledTimes(2);

      setPageHidden(true);
      expect(vi.getTimerCount()).toBe(0);
      await advance(INTERVAL_MS * 3);
      expect(fetchData).toHaveBeenCalledTimes(2);

      setPageHidden(false);
      expect(fetchData).toHaveBeenCalledTimes(3);
      await advance(INTERVAL_MS);
      expect(fetchData).toHaveBeenCalledTimes(4);
    });

    test("fetches on a visible page before the first interval ends when immediate is false", async () => {
      visibility.mockReturnValue("hidden");
      const fetchData = vi.fn();
      renderPaused(fetchData, false);
      setPageHidden(false);
      expect(fetchData).toHaveBeenCalledTimes(1);
    });

    test("does not cancel the fetch in flight, and does not schedule the next one, on a hidden page", async () => {
      const { fetchData, resolveNext } = pendingFetches();
      renderPaused(fetchData);
      const signal = fetchData.mock.calls[0][0];

      setPageHidden(true);
      expect(signal.aborted).toBe(false);
      await resolveNext();
      expect(vi.getTimerCount()).toBe(0);

      setPageHidden(false);
      expect(fetchData).toHaveBeenCalledTimes(2);
    });

    test("does not start a second fetch when the page becomes visible during a fetch", async () => {
      const { fetchData, resolveNext } = pendingFetches();
      renderPaused(fetchData);
      setPageHidden(true);
      setPageHidden(false);
      expect(fetchData).toHaveBeenCalledTimes(1);

      // The fetch in flight completes on a visible page, so the interval continues.
      await resolveNext();
      await advance(INTERVAL_MS);
      expect(fetchData).toHaveBeenCalledTimes(2);
    });

    test("delays a refetch until the page is visible", async () => {
      const fetchData = vi.fn();
      const { result } = renderPaused(fetchData);
      setPageHidden(true);
      act(() => result.current.refetch());
      await advance(INTERVAL_MS);
      expect(fetchData).toHaveBeenCalledTimes(1);

      setPageHidden(false);
      expect(fetchData).toHaveBeenCalledTimes(2);
    });

    test("fetches each time the page becomes visible again when poll is false", async () => {
      const fetchData = vi.fn();
      renderHook(() => usePoll({ fetchData, poll: false, pauseWhenHidden: true }));
      await advance(0);
      expect(fetchData).toHaveBeenCalledTimes(1);

      setPageHidden(true);
      setPageHidden(false);
      await advance(0);
      expect(fetchData).toHaveBeenCalledTimes(2);
      expect(vi.getTimerCount()).toBe(0);
    });

    test("removes the visibility listener on unmount", async () => {
      const fetchData = vi.fn();
      const { unmount } = renderPaused(fetchData);
      unmount();
      setPageHidden(true);
      setPageHidden(false);
      await advance(INTERVAL_MS * 2);
      expect(fetchData).toHaveBeenCalledTimes(1);
    });
  });
});
