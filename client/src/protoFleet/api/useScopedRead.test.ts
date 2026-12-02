import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { Code, ConnectError } from "@connectrpc/connect";

import { buildingsClient, sitesClient } from "./clients";
import { useBuildingStats } from "./useBuildingStats";
import { useScopedRead } from "./useScopedRead";
import { useSiteStats } from "./useSiteStats";
import { useFleetStore } from "@/protoFleet/store";
import { createDeferred } from "@/tests/deferred";

// The site and building statistics hooks are the two callers of `useScopedRead`.
// These tests examine the read behavior through the two hooks.

vi.mock("./clients", () => ({
  buildingsClient: { getBuildingStats: vi.fn() },
  sitesClient: { getSiteStats: vi.fn() },
}));

const INTERVAL_MS = 1_000;
const advance = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));

interface Options {
  id: bigint;
  enabled?: boolean;
  pollIntervalMs?: number;
}

const hooks = [
  {
    name: "useSiteStats",
    request: vi.mocked(sitesClient.getSiteStats),
    use: ({ id, ...rest }: Options) => useSiteStats({ siteId: id, ...rest }),
    requestOf: (id: bigint) => ({ siteId: id }),
  },
  {
    name: "useBuildingStats",
    request: vi.mocked(buildingsClient.getBuildingStats),
    use: ({ id, ...rest }: Options) => useBuildingStats({ buildingId: id, ...rest }),
    requestOf: (id: bigint) => ({ buildingId: id }),
  },
] as const;

describe("useScopedRead", () => {
  beforeEach(() => {
    vi.spyOn(console, "error").mockImplementation(() => {});
  });
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("is not loaded after its only read fails, and is loaded after a good read", async () => {
    const read = vi.fn<() => Promise<string>>().mockRejectedValueOnce(new Error("offline")).mockResolvedValue("data");
    const { result } = renderHook(() => useScopedRead({ scopeKey: "a", read }));
    expect(result.current).toMatchObject({ hasLoaded: false, isLoading: true });

    await act(async () => {});
    expect(result.current).toMatchObject({ data: undefined, hasLoaded: false, isLoading: false, error: "offline" });

    await act(async () => result.current.refetch());
    expect(result.current).toMatchObject({ data: "data", hasLoaded: true, isLoading: false, error: null });
  });

  it("gives the message of a failed read to onError", async () => {
    const onError = vi.fn();
    const read = vi.fn<() => Promise<string>>().mockRejectedValue(new Error("offline"));
    renderHook(() => useScopedRead({ scopeKey: "a", read, onError }));
    await act(async () => {});
    expect(onError).toHaveBeenCalledExactlyOnceWith("offline");
  });
});

describe.each(hooks)("$name", ({ request, use, requestOf }) => {
  const mockRequest = request as unknown as ReturnType<typeof vi.fn>;
  const stats = (deviceCount: number) => ({ deviceCount }) as never;
  const render = (initialProps: Options) => renderHook((props: Options) => use(props), { initialProps });

  beforeEach(() => {
    vi.useFakeTimers();
    vi.clearAllMocks();
    vi.spyOn(console, "error").mockImplementation(() => {});
    useFleetStore.setState((state) => {
      state.auth.isAuthenticated = true;
    });
    mockRequest.mockResolvedValue(stats(1));
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("reads at mount and shows the loading state only for the first read", async () => {
    const first = createDeferred<never>();
    mockRequest.mockReturnValueOnce(first.promise);
    const { result } = render({ id: 7n, pollIntervalMs: INTERVAL_MS });
    expect(mockRequest).toHaveBeenCalledExactlyOnceWith(requestOf(7n));
    expect(result.current).toMatchObject({ stats: undefined, isLoading: true, hasLoaded: false, error: null });

    await act(async () => first.resolve(stats(3)));
    expect(result.current).toMatchObject({ stats: stats(3), isLoading: false, hasLoaded: true, error: null });

    const second = createDeferred<never>();
    mockRequest.mockReturnValueOnce(second.promise);
    await advance(INTERVAL_MS);
    expect(mockRequest).toHaveBeenCalledTimes(2);
    expect(result.current).toMatchObject({ stats: stats(3), isLoading: false, hasLoaded: true });

    await act(async () => second.resolve(stats(4)));
    expect(result.current.stats).toEqual(stats(4));
  });

  it("waits for the response, then for the interval, before the next read", async () => {
    const first = createDeferred<never>();
    mockRequest.mockReturnValueOnce(first.promise);
    render({ id: 7n, pollIntervalMs: INTERVAL_MS });
    await advance(INTERVAL_MS * 3);
    expect(mockRequest).toHaveBeenCalledTimes(1);

    await act(async () => first.resolve(stats(1)));
    await advance(INTERVAL_MS - 1);
    expect(mockRequest).toHaveBeenCalledTimes(1);
    await advance(1);
    expect(mockRequest).toHaveBeenCalledTimes(2);
  });

  it("reads one time only without an interval", async () => {
    render({ id: 7n });
    await advance(INTERVAL_MS * 3);
    expect(mockRequest).toHaveBeenCalledTimes(1);
  });

  it("keeps the last good data and reports the error when a later read fails", async () => {
    const { result } = render({ id: 7n, pollIntervalMs: INTERVAL_MS });
    await advance(0);
    expect(result.current.stats).toEqual(stats(1));

    mockRequest.mockRejectedValueOnce(new ConnectError("database is down", Code.Unavailable));
    await advance(INTERVAL_MS);
    expect(result.current).toMatchObject({
      stats: stats(1),
      isLoading: false,
      hasLoaded: true,
      error: "[unavailable] database is down",
    });
    expect(console.error).toHaveBeenCalledOnce();

    // The next good read removes the error.
    await advance(INTERVAL_MS);
    expect(result.current).toMatchObject({ stats: stats(1), error: null });
  });

  it("is not loaded when the first read fails", async () => {
    mockRequest.mockRejectedValueOnce(new Error("offline"));
    const { result } = render({ id: 7n });
    await advance(0);
    expect(result.current).toMatchObject({ stats: undefined, isLoading: false, hasLoaded: false, error: "offline" });
  });

  it("logs the user out when the session is not valid", async () => {
    mockRequest.mockRejectedValueOnce(new ConnectError("session expired", Code.Unauthenticated));
    render({ id: 7n });
    await advance(0);
    expect(useFleetStore.getState().auth.isAuthenticated).toBe(false);
  });

  it("drops the data, the error, and the late response of the old scope", async () => {
    const old = createDeferred<never>();
    mockRequest.mockReturnValueOnce(old.promise);
    const { result, rerender } = render({ id: 7n });

    const next = createDeferred<never>();
    mockRequest.mockReturnValueOnce(next.promise);
    rerender({ id: 8n });
    expect(mockRequest).toHaveBeenLastCalledWith(requestOf(8n));
    expect(result.current).toMatchObject({ stats: undefined, isLoading: true, hasLoaded: false });

    await act(async () => old.resolve(stats(70)));
    expect(result.current).toMatchObject({ stats: undefined, hasLoaded: false });

    await act(async () => next.resolve(stats(80)));
    expect(result.current).toMatchObject({ stats: stats(80), isLoading: false, hasLoaded: true });
  });

  it("removes the data and the error of the old scope at once", async () => {
    mockRequest.mockRejectedValueOnce(new Error("offline"));
    const { result, rerender } = render({ id: 7n });
    await advance(0);
    expect(result.current.error).toBe("offline");

    mockRequest.mockReturnValueOnce(createDeferred<never>().promise);
    rerender({ id: 8n });
    expect(result.current).toMatchObject({ stats: undefined, hasLoaded: false, error: null });
  });

  it("makes no request while disabled, and keeps the last good data when disabled later", async () => {
    const { result, rerender } = render({ id: 7n, enabled: false, pollIntervalMs: INTERVAL_MS });
    await advance(INTERVAL_MS * 2);
    expect(mockRequest).not.toHaveBeenCalled();
    expect(result.current).toMatchObject({ stats: undefined, isLoading: false, hasLoaded: false });

    rerender({ id: 7n, enabled: true, pollIntervalMs: INTERVAL_MS });
    await advance(0);
    expect(result.current.stats).toEqual(stats(1));

    rerender({ id: 7n, enabled: false, pollIntervalMs: INTERVAL_MS });
    await advance(INTERVAL_MS * 2);
    expect(mockRequest).toHaveBeenCalledTimes(1);
    expect(result.current).toMatchObject({ stats: stats(1), hasLoaded: true });
  });

  it("makes no request for the identifier 0", async () => {
    const { result } = render({ id: 0n, pollIntervalMs: INTERVAL_MS });
    await advance(INTERVAL_MS * 2);
    expect(mockRequest).not.toHaveBeenCalled();
    expect(result.current).toMatchObject({ stats: undefined, isLoading: false, hasLoaded: false });
  });

  it("reads again on refetch, and ignores the response of the read before", async () => {
    const first = createDeferred<never>();
    mockRequest.mockReturnValueOnce(first.promise);
    const { result } = render({ id: 7n });

    const second = createDeferred<never>();
    mockRequest.mockReturnValueOnce(second.promise);
    act(() => {
      void result.current.refetch();
    });
    expect(mockRequest).toHaveBeenCalledTimes(2);

    await act(async () => second.resolve(stats(2)));
    await act(async () => first.resolve(stats(1)));
    expect(result.current.stats).toEqual(stats(2));
  });

  it("has a new refetch function for a new scope only", () => {
    const { result, rerender } = render({ id: 7n });
    const first = result.current.refetch;
    rerender({ id: 7n });
    expect(result.current.refetch).toBe(first);
    rerender({ id: 8n });
    expect(result.current.refetch).not.toBe(first);
  });
});
