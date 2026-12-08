import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";

import { deviceSetClient, errorQueryClient, fleetManagementClient } from "./clients";
import { useComponentErrors } from "./useComponentErrors";
import { useDeviceSetStateCounts } from "./useDeviceSetStateCounts";
import useFleetCounts from "./useFleetCounts";
import { ComponentErrorsSchema, QueryResponseSchema } from "@/protoFleet/api/generated/errors/v1/errors_pb";

// The timing of the hooks that fetch at mount and then at a fixed rate.

vi.mock("./clients", () => ({
  deviceSetClient: { getDeviceSetStats: vi.fn() },
  errorQueryClient: { query: vi.fn() },
  fleetManagementClient: { getMinerStateCounts: vi.fn() },
}));

const { handleAuthErrors } = vi.hoisted(() => ({ handleAuthErrors: vi.fn() }));

vi.mock("@/protoFleet/store", () => ({
  useFleetStore: (selector: (state: { auth: { authLoading: boolean } }) => unknown) =>
    selector({ auth: { authLoading: false } }),
  useAuthErrors: () => ({ handleAuthErrors }),
}));

const mockGetMinerStateCounts = vi.mocked(fleetManagementClient.getMinerStateCounts);
const mockGetDeviceSetStats = vi.mocked(deviceSetClient.getDeviceSetStats);
const mockQuery = vi.mocked(errorQueryClient.query);

const INTERVAL_MS = 1_000;
const advance = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));
const never = () => new Promise<never>(() => {});

const hooks = [
  {
    name: "useFleetCounts",
    request: mockGetMinerStateCounts,
    render: (pollIntervalMs?: number) => renderHook(() => useFleetCounts({ pollIntervalMs })),
  },
  {
    name: "useDeviceSetStateCounts",
    request: mockGetDeviceSetStats,
    render: (pollIntervalMs?: number) => renderHook(() => useDeviceSetStateCounts({ deviceSetId: 1n, pollIntervalMs })),
  },
  {
    name: "useComponentErrors",
    request: mockQuery,
    render: (pollIntervalMs?: number) => renderHook(() => useComponentErrors({ pollIntervalMs })),
  },
] as const;

describe("fixed-rate polling of the api hooks", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.clearAllMocks();
    mockGetMinerStateCounts.mockResolvedValue({ totalMiners: 1, stateCounts: undefined } as never);
    mockGetDeviceSetStats.mockResolvedValue({ stats: [] } as never);
    mockQuery.mockResolvedValue(
      create(QueryResponseSchema, {
        result: { case: "components", value: create(ComponentErrorsSchema, { items: [] }) },
      }),
    );
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  describe.each(hooks)("$name", ({ request, render }) => {
    it("fetches at mount, then one time for each interval", async () => {
      render(INTERVAL_MS);
      await advance(0);
      expect(request).toHaveBeenCalledTimes(1);

      await advance(INTERVAL_MS - 1);
      expect(request).toHaveBeenCalledTimes(1);
      await advance(1);
      expect(request).toHaveBeenCalledTimes(2);

      await advance(INTERVAL_MS * 2);
      expect(request).toHaveBeenCalledTimes(4);
    });

    it("keeps the rate when a request does not complete", async () => {
      (request as ReturnType<typeof vi.fn>).mockImplementation(never);
      render(INTERVAL_MS);
      await advance(INTERVAL_MS * 3);
      expect(request).toHaveBeenCalledTimes(4);
    });

    it("fetches one time only without an interval", async () => {
      render();
      await advance(INTERVAL_MS * 3);
      expect(request).toHaveBeenCalledTimes(1);
    });

    it("stops at unmount", async () => {
      const { unmount } = render(INTERVAL_MS);
      await advance(0);
      unmount();
      await advance(INTERVAL_MS * 3);
      expect(request).toHaveBeenCalledTimes(1);
    });
  });

  it("useFleetCounts does not fetch or poll while disabled", async () => {
    renderHook(() => useFleetCounts({ pollIntervalMs: INTERVAL_MS, enabled: false }));
    await advance(INTERVAL_MS * 3);
    expect(mockGetMinerStateCounts).not.toHaveBeenCalled();
  });

  it("useFleetCounts fetches for a new site scope and does not start the interval again", async () => {
    const { rerender } = renderHook(({ siteIds }) => useFleetCounts({ pollIntervalMs: INTERVAL_MS, siteIds }), {
      initialProps: { siteIds: [1n] },
    });
    await advance(INTERVAL_MS - 1);
    expect(mockGetMinerStateCounts).toHaveBeenCalledTimes(1);

    rerender({ siteIds: [2n] });
    await advance(0);
    expect(mockGetMinerStateCounts).toHaveBeenCalledTimes(2);

    // The next fetch is one interval after the mount.
    await advance(1);
    expect(mockGetMinerStateCounts).toHaveBeenCalledTimes(3);
  });

  it("useDeviceSetStateCounts fetches for a new device set and starts the interval again", async () => {
    const { rerender } = renderHook(
      ({ deviceSetId }) => useDeviceSetStateCounts({ deviceSetId, pollIntervalMs: INTERVAL_MS }),
      { initialProps: { deviceSetId: 1n } },
    );
    await advance(INTERVAL_MS - 1);
    expect(mockGetDeviceSetStats).toHaveBeenCalledTimes(1);

    rerender({ deviceSetId: 2n });
    await advance(0);
    expect(mockGetDeviceSetStats).toHaveBeenCalledTimes(2);

    // The next fetch is one interval after the change.
    await advance(INTERVAL_MS - 1);
    expect(mockGetDeviceSetStats).toHaveBeenCalledTimes(2);
    await advance(1);
    expect(mockGetDeviceSetStats).toHaveBeenCalledTimes(3);
  });

  it("useDeviceSetStateCounts does not poll without a device set", async () => {
    renderHook(() => useDeviceSetStateCounts({ deviceSetId: undefined, pollIntervalMs: INTERVAL_MS }));
    await advance(INTERVAL_MS * 3);
    expect(mockGetDeviceSetStats).not.toHaveBeenCalled();
  });

  it("useComponentErrors does not poll while disabled", async () => {
    renderHook(() => useComponentErrors({ pollIntervalMs: INTERVAL_MS, enabled: false }));
    await advance(INTERVAL_MS * 3);
    expect(mockQuery).not.toHaveBeenCalled();
  });
});
