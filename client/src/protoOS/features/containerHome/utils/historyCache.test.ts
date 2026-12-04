import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { HISTORY_STALE_MS, type HistoryLoadRequest, loadHistory, readCachedHistory } from "./historyCache";
import {
  containerHistoryKey,
  type ContainerHistoryRequest,
  type ContainerHistoryResult,
} from "@/protoOS/api/adapters/containerHistory";
import type { AdapterRequestOptions } from "@/protoOS/api/adapters/types";
import useMinerStore from "@/protoOS/store/useMinerStore";

const HOUR = 3_600_000;
const respond = (request: ContainerHistoryRequest, value = 1): ContainerHistoryResult => ({
  series: Object.fromEntries(
    request.selections.map((selection) => [
      containerHistoryKey(selection),
      { units: "W", points: [{ timestampMs: Date.parse(request.startTime), value }] },
    ]),
  ),
  unavailable: [],
});
const adapterFor = (
  implementation = (request: ContainerHistoryRequest, _options?: AdapterRequestOptions) =>
    Promise.resolve(respond(request)),
) => ({ getContainerHistory: vi.fn(implementation) });
const latest = (end: number, selections: HistoryLoadRequest["selections"]): HistoryLoadRequest => ({
  duration: "1h",
  selections,
  window: [end - HOUR, end],
  live: true,
});
const fixedWindow = (end: number, selections: HistoryLoadRequest["selections"]) => ({
  ...latest(end, selections),
  live: false,
});

describe("container history cache", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    useMinerStore.getState().resetDeviceData();
  });
  afterEach(() => vi.useRealTimers());

  it("requests only stale or missing series and serves fresh ones from the cache", async () => {
    const adapter = adapterFor();
    await loadHistory(adapter, latest(HOUR, [{ metric: "hashrate" }, { metric: "facilityPower" }]));
    const result = await loadHistory(adapter, latest(HOUR, [{ metric: "facilityPower" }, { metric: "power" }]));
    expect(adapter.getContainerHistory).toHaveBeenCalledTimes(2);
    expect(adapter.getContainerHistory.mock.calls[1][0].selections).toEqual([{ metric: "power" }]);
    expect(Object.keys(result.series)).toEqual(["facilityPower:", "power:"]);

    vi.advanceTimersByTime(HISTORY_STALE_MS);
    await loadHistory(adapter, latest(HOUR, [{ metric: "facilityPower" }]));
    expect(adapter.getContainerHistory).toHaveBeenCalledTimes(3);
  });

  it("shares an in-flight request and aborts it only when every caller is aborted", async () => {
    const adapter = adapterFor(() => new Promise(() => {}));
    const first = new AbortController();
    const second = new AbortController();
    const firstLoad = loadHistory(adapter, latest(HOUR, [{ metric: "hashrate" }]), { signal: first.signal });
    const secondLoad = loadHistory(adapter, latest(HOUR, [{ metric: "hashrate" }]), { signal: second.signal });
    expect(adapter.getContainerHistory).toHaveBeenCalledTimes(1);
    const requestSignal = adapter.getContainerHistory.mock.calls[0][1]!.signal!;

    first.abort();
    await expect(firstLoad).rejects.toThrow("aborted");
    expect(requestSignal.aborted).toBe(false);
    second.abort();
    await expect(secondLoad).rejects.toThrow("aborted");
    expect(requestSignal.aborted).toBe(true);

    // A later caller does not join the aborted request.
    void loadHistory(adapter, latest(HOUR, [{ metric: "hashrate" }])).catch(() => undefined);
    expect(adapter.getContainerHistory).toHaveBeenCalledTimes(2);
  });

  it("delivers a shared request's result to a caller that joined it", async () => {
    let answer!: () => void;
    const adapter = adapterFor((request) => new Promise((resolve) => (answer = () => resolve(respond(request, 7)))));
    const owner = new AbortController();
    const ownerLoad = loadHistory(adapter, latest(HOUR, [{ metric: "hashrate" }]), { signal: owner.signal });
    const joined = loadHistory(adapter, latest(HOUR, [{ metric: "hashrate" }]));
    owner.abort();
    await expect(ownerLoad).rejects.toThrow("aborted");
    answer();
    expect((await joined).series["hashrate:"]?.points[0]?.value).toBe(7);
  });

  it("keeps a shared request for a caller that joins just after the last caller aborts", async () => {
    let answer!: () => void;
    const adapter = adapterFor((request) => new Promise((resolve) => (answer = () => resolve(respond(request, 7)))));
    const previous = new AbortController();
    const previousLoad = loadHistory(adapter, latest(HOUR, [{ metric: "facilityPower" }]), {
      signal: previous.signal,
    });
    // On navigation, the old view aborts before the new view starts in the same commit.
    previous.abort();
    const next = loadHistory(adapter, latest(HOUR, [{ metric: "facilityPower" }]));
    await expect(previousLoad).rejects.toThrow("aborted");
    expect(adapter.getContainerHistory).toHaveBeenCalledTimes(1);
    expect(adapter.getContainerHistory.mock.calls[0][1]!.signal!.aborted).toBe(false);
    answer();
    expect((await next).series["facilityPower:"]?.points[0]?.value).toBe(7);
  });

  it("aborts its own request when a request it joined fails", async () => {
    let fail!: () => void;
    const adapter = adapterFor(() => new Promise(() => {}));
    adapter.getContainerHistory.mockImplementationOnce(
      () => new Promise((_, reject) => (fail = () => reject(new Error("offline")))),
    );
    const first = loadHistory(adapter, latest(HOUR, [{ metric: "hashrate" }]));
    const second = loadHistory(adapter, latest(HOUR, [{ metric: "hashrate" }, { metric: "power" }]));
    expect(adapter.getContainerHistory).toHaveBeenCalledTimes(2);
    expect(adapter.getContainerHistory.mock.calls[1][0].selections).toEqual([{ metric: "power" }]);
    fail();
    await expect(first).rejects.toThrow("offline");
    await expect(second).rejects.toThrow("offline");
    expect(adapter.getContainerHistory.mock.calls[1][1]!.signal!.aborted).toBe(true);
  });

  it("shows each series from its newest latest window", async () => {
    const adapter = adapterFor();
    await loadHistory(adapter, latest(HOUR, [{ metric: "hashrate" }, { metric: "power" }]));
    await loadHistory(adapter, latest(2 * HOUR, [{ metric: "hashrate" }]));
    // A fixed window is never shown in place of the latest window.
    await loadHistory(adapter, fixedWindow(3 * HOUR, [{ metric: "hashrate" }, { metric: "power" }]));

    const both = readCachedHistory(adapter, {
      duration: "1h",
      selections: [{ metric: "hashrate" }, { metric: "power" }],
    });
    expect(both?.window).toEqual([HOUR, 2 * HOUR]);
    expect(both?.result.series["hashrate:"]?.points[0]?.timestampMs).toBe(HOUR);
    expect(both?.result.series["power:"]?.points[0]?.timestampMs).toBe(0);
    // Series from different windows are shown, but they still need a refresh.
    expect(both?.fresh).toBe(false);
    const one = readCachedHistory(adapter, { duration: "1h", selections: [{ metric: "hashrate" }] });
    expect(one?.window).toEqual([HOUR, 2 * HOUR]);
    expect(one?.fresh).toBe(true);
    expect(readCachedHistory(adapter, { duration: "12h", selections: [{ metric: "hashrate" }] })).toBeUndefined();

    const fixed = readCachedHistory(adapter, { duration: "1h", selections: [{ metric: "power" }], endTime: 3 * HOUR });
    expect(fixed?.window).toEqual([2 * HOUR, 3 * HOUR]);
    vi.advanceTimersByTime(HISTORY_STALE_MS);
    expect(
      readCachedHistory(adapter, { duration: "1h", selections: [{ metric: "power" }], endTime: 3 * HOUR })?.fresh,
    ).toBe(false);
  });

  it("keeps only the newest latest window of a series and keeps fixed windows", async () => {
    const adapter = adapterFor();
    const hashrate = [{ metric: "hashrate" as const }];
    await loadHistory(adapter, latest(HOUR, hashrate));
    await loadHistory(adapter, fixedWindow(HOUR + 60_000, hashrate));
    // Each poll moves the latest window by one bucket.
    await loadHistory(adapter, latest(HOUR + 120_000, hashrate));
    expect(readCachedHistory(adapter, { duration: "1h", selections: hashrate, endTime: HOUR })).toBeUndefined();
    expect(readCachedHistory(adapter, { duration: "1h", selections: hashrate, endTime: HOUR + 60_000 })).toBeDefined();
    expect(readCachedHistory(adapter, { duration: "1h", selections: hashrate })?.window[1]).toBe(HOUR + 120_000);
  });

  it("keeps at most 200 entries and removes the least recently used first", async () => {
    const adapter = adapterFor();
    const hashrate = [{ metric: "hashrate" as const }];
    const read = (hour: number) =>
      readCachedHistory(adapter, { duration: "1h", selections: hashrate, endTime: hour * HOUR });
    for (let hour = 1; hour <= 200; hour += 1) await loadHistory(adapter, fixedWindow(hour * HOUR, hashrate));
    expect(read(1)).toBeDefined();
    await loadHistory(adapter, fixedWindow(201 * HOUR, hashrate));
    // Hour 1 was read last, so hour 2 is now the least recently used entry.
    expect(read(2)).toBeUndefined();
    expect(read(1)).toBeDefined();
    expect(read(3)).toBeDefined();
    expect(read(201)).toBeDefined();
  });

  it("clears the cache for another adapter or after a device reset", async () => {
    const adapter = adapterFor();
    const query = { duration: "1h" as const, selections: [{ metric: "hashrate" as const }] };
    await loadHistory(adapter, latest(HOUR, query.selections));
    expect(readCachedHistory(adapter, query)).toBeDefined();
    expect(readCachedHistory(adapterFor(), query)).toBeUndefined();
    expect(readCachedHistory(adapter, query)).toBeUndefined();

    let answer!: () => void;
    adapter.getContainerHistory.mockImplementation(
      (request) => new Promise((resolve) => (answer = () => resolve(respond(request)))),
    );
    const pending = loadHistory(adapter, latest(HOUR, query.selections));
    useMinerStore.getState().resetDeviceData();
    answer();
    await pending;
    expect(readCachedHistory(adapter, query)).toBeUndefined();
  });
});
