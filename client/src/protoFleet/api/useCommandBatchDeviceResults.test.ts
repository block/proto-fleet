import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { minerCommandClient } from "./clients";
import { useCommandBatchDeviceResults } from "./useCommandBatchDeviceResults";

vi.mock("./clients", () => ({
  minerCommandClient: {
    getCommandBatchDeviceResults: vi.fn(),
  },
}));

vi.mock("@/protoFleet/store", () => ({
  useAuthErrors: () => ({ handleAuthErrors: vi.fn() }),
}));

const mockGetResults = vi.mocked(minerCommandClient.getCommandBatchDeviceResults);

const POLL_INTERVAL_MS = 1_000;
const advance = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));

describe("useCommandBatchDeviceResults polling", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    mockGetResults.mockReset().mockResolvedValue({ status: "running" } as never);
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("leaves the first fetch to the caller, then fetches the active batch at the interval", async () => {
    renderHook(() => useCommandBatchDeviceResults({ activeBatchId: "batch-1", pollIntervalMs: POLL_INTERVAL_MS }));
    await advance(POLL_INTERVAL_MS - 1);
    expect(mockGetResults).not.toHaveBeenCalled();

    await advance(1);
    expect(mockGetResults).toHaveBeenCalledTimes(1);
    expect(mockGetResults).toHaveBeenLastCalledWith({ batchIdentifier: "batch-1" });

    await advance(POLL_INTERVAL_MS * 2);
    expect(mockGetResults).toHaveBeenCalledTimes(3);
  });

  it("stops when the batch is finished", async () => {
    mockGetResults.mockResolvedValue({ status: "finished" } as never);
    const { result } = renderHook(() =>
      useCommandBatchDeviceResults({ activeBatchId: "batch-1", pollIntervalMs: POLL_INTERVAL_MS }),
    );
    await act(() => result.current.fetch("batch-1"));
    expect(result.current.getResult("batch-1").data?.status).toBe("finished");

    await advance(POLL_INTERVAL_MS * 3);
    expect(mockGetResults).toHaveBeenCalledTimes(1);
  });

  it("starts the interval again for a new active batch", async () => {
    const { rerender } = renderHook(
      ({ activeBatchId }) => useCommandBatchDeviceResults({ activeBatchId, pollIntervalMs: POLL_INTERVAL_MS }),
      { initialProps: { activeBatchId: "batch-1" } },
    );
    await advance(POLL_INTERVAL_MS - 1);
    rerender({ activeBatchId: "batch-2" });
    await advance(POLL_INTERVAL_MS - 1);
    expect(mockGetResults).not.toHaveBeenCalled();

    await advance(1);
    expect(mockGetResults).toHaveBeenCalledTimes(1);
    expect(mockGetResults).toHaveBeenLastCalledWith({ batchIdentifier: "batch-2" });
  });

  it.each([
    ["no active batch", { pollIntervalMs: POLL_INTERVAL_MS }],
    ["no poll interval", { activeBatchId: "batch-1" }],
  ])("does not poll with %s", async (_name, options) => {
    renderHook(() => useCommandBatchDeviceResults(options));
    await advance(POLL_INTERVAL_MS * 3);
    expect(mockGetResults).not.toHaveBeenCalled();
  });
});
