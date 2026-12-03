import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";

import { useNow } from "./useNow";

describe("useNow", () => {
  const START_MS = Date.UTC(2026, 0, 1);

  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(START_MS);
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  test("returns the time of the last tick", () => {
    const { result } = renderHook(() => useNow(1_000));
    expect(result.current).toBe(START_MS);

    act(() => void vi.advanceTimersByTime(999));
    expect(result.current).toBe(START_MS);

    act(() => void vi.advanceTimersByTime(1));
    expect(result.current).toBe(START_MS + 1_000);

    act(() => void vi.advanceTimersByTime(2_500));
    expect(result.current).toBe(START_MS + 3_000);
  });

  test("does not change while disabled, and continues when enabled", () => {
    const { result, rerender } = renderHook(({ enabled }) => useNow(1_000, enabled), {
      initialProps: { enabled: false },
    });
    act(() => void vi.advanceTimersByTime(5_000));
    expect(result.current).toBe(START_MS);
    expect(vi.getTimerCount()).toBe(0);

    rerender({ enabled: true });
    act(() => void vi.advanceTimersByTime(1_000));
    expect(result.current).toBe(START_MS + 6_000);
  });

  test("uses a new interval", () => {
    const { result, rerender } = renderHook(({ intervalMs }) => useNow(intervalMs), {
      initialProps: { intervalMs: 1_000 },
    });
    rerender({ intervalMs: 5_000 });
    act(() => void vi.advanceTimersByTime(4_999));
    expect(result.current).toBe(START_MS);
    act(() => void vi.advanceTimersByTime(1));
    expect(result.current).toBe(START_MS + 5_000);
  });

  test("stops on unmount", () => {
    const { unmount } = renderHook(() => useNow(1_000));
    unmount();
    expect(vi.getTimerCount()).toBe(0);
  });
});
