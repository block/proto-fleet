import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { useMenuRefresh } from "./useMenuRefresh";

beforeEach(() => {
  vi.useFakeTimers();
  vi.spyOn(Math, "random").mockReturnValue(0.5);
});
afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

it("backs off persistent recovery to a capped interval without losing recovery", async () => {
  const refresh = vi.fn(async () => "retry" as const);
  const { unmount } = renderHook(() => useMenuRefresh("row", true, refresh));
  await act(async () => vi.advanceTimersByTimeAsync(120_000));
  expect(refresh).toHaveBeenCalledTimes(6); // 0, 4, 12, 28, 60, 120 seconds
  await act(async () => vi.advanceTimersByTimeAsync(60_000));
  expect(refresh).toHaveBeenCalledTimes(7);
  unmount();
  await act(async () => vi.advanceTimersByTimeAsync(120_000));
  expect(refresh).toHaveBeenCalledTimes(7);
});
