import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { useErrors } from "./useErrors";
import { partialModuleFixture } from "@/protoOS/api/adapters/mdkV2/moduleFixtures";
import { useMinerStatusSummary } from "@/protoOS/hooks/status";
import { asComponentId, asModuleId, type MinerError, type MinerErrorObservations } from "@/protoOS/store/contract";
import { useDetailedErrors } from "@/protoOS/store/hooks/useMinerStatus";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { seedHardware } from "@/protoOS/tests/seedMinerStore";

const mocks = vi.hoisted(() => ({
  adapter: null as {
    getErrors: ReturnType<typeof vi.fn>;
    getErrorObservations?: () => Promise<MinerErrorObservations>;
    telemetryNow?: () => number;
  } | null,
  getErrors: vi.fn(),
  handleAuthErrors: vi.fn(),
}));
vi.mock("@/protoOS/contexts/MinerHostingContext", () => ({ useMinerHosting: () => ({ adapter: mocks.adapter }) }));
vi.mock("@/protoOS/store/hooks/useAuth", () => ({
  useAuthErrors: () => ({ handleAuthErrors: mocks.handleAuthErrors }),
}));
const failures: MinerError[] = [
  {
    id: "hashboard-fault",
    code: "hashboard-fault",
    message: "Hashboard fault",
    severity: "critical",
    owner: { kind: "module", id: asModuleId("module:1") },
    source: { kind: "hashboard", slot: 1 },
  },
  {
    id: "psu-fault",
    code: "psu-fault",
    message: "PSU fault",
    severity: "critical",
    owner: { kind: "module", id: asModuleId("module:1") },
    source: { kind: "psu", slot: 1 },
  },
];
beforeEach(() => {
  vi.useFakeTimers();
  vi.clearAllMocks();
  mocks.adapter = null;
  mocks.getErrors.mockResolvedValue(failures);
  useMinerStore.getState().resetDeviceData();
});
afterEach(() => vi.useRealTimers());

test("shows a newer supply fault before the hardware poll catches up and drops it after a later replacement", async () => {
  const old = partialModuleFixture("M1", "OLD");
  const current = partialModuleFixture("M1", "NEW");
  const store = useMinerStore.getState();
  seedHardware(old.original.hardware);
  const refresh = (fixture: typeof old) =>
    store.telemetry.mergeTelemetry(fixture.original.telemetry, store.beginStoreWrite().requestId);
  refresh(old);
  const pending = store.beginStoreWrite().requestId;
  mocks.adapter = { getErrors: mocks.getErrors, getErrorObservations: async () => current.errors };
  const { result } = renderHook(() => {
    useErrors();
    return useDetailedErrors().filter((error) => error.component?.kind === "psu");
  });
  await act(async () => {});
  expect(result.current).toHaveLength(1);
  act(() => store.telemetry.mergeTelemetry(old.original.telemetry, pending));
  expect(result.current).toHaveLength(1);
  act(() => refresh(current));
  expect(result.current).toHaveLength(1);
  act(() => refresh(old));
  expect(result.current).toHaveLength(0);
});

test("restores a CT1 thermal fault when the clock recovers without another error poll", async () => {
  const getErrorObservations = vi.fn(async (): Promise<MinerErrorObservations> => ({
    reports: [],
    thermal: [
      {
        id: "thermal",
        component: { kind: "psu", id: asComponentId("psu:1"), owner: { kind: "module", id: asModuleId("module:1") } },
        samples: [{ frameAt: 100_000, observedAt: 100_000, health: "fault" }],
      },
    ],
  }));
  mocks.adapter = { getErrorObservations, getErrors: mocks.getErrors, telemetryNow: () => NaN };
  const { result } = renderHook(() => useErrors());
  await act(async () => {});
  expect(result.current.data).toEqual([]);
  act(() => useMinerStore.getState().minerStatus.refreshThermalFaults(105_000));
  expect(result.current.data).toMatchObject([{ id: "thermal", severity: "critical" }]);
  expect(getErrorObservations).toHaveBeenCalledOnce();
});

test("updates the header as soon as the adapter resolves, without opening its status dialog or waiting for a poll", async () => {
  const { result, rerender, unmount } = renderHook(() => {
    useErrors({ poll: true, pollIntervalMs: 15_000 });
    return useMinerStatusSummary();
  });
  expect(mocks.getErrors).not.toHaveBeenCalled();
  mocks.adapter = { getErrors: mocks.getErrors };
  rerender();
  await act(async () => {});
  expect(mocks.getErrors).toHaveBeenCalledOnce();
  expect(result.current).toBe("Multiple failures");
  // Subsequent refreshes still run once per interval and can clear failures.
  mocks.getErrors.mockResolvedValue([]);
  await act(() => vi.advanceTimersByTimeAsync(15_000));
  expect(mocks.getErrors).toHaveBeenCalledTimes(2);
  expect(result.current).toBe("Hashing");
  const signal = mocks.getErrors.mock.calls[1][0].signal as AbortSignal;
  unmount();
  expect(signal.aborted).toBe(true);
  await act(() => vi.advanceTimersByTimeAsync(15_000));
  expect(mocks.getErrors).toHaveBeenCalledTimes(2);
});

test("respects disabled reads when the adapter resolves and fetches once when enabled", async () => {
  const { rerender } = renderHook(({ enabled }) => useErrors({ enabled, poll: false }), {
    initialProps: { enabled: false },
  });
  mocks.adapter = { getErrors: mocks.getErrors };
  rerender({ enabled: false });
  await act(async () => {});
  expect(mocks.getErrors).not.toHaveBeenCalled();
  rerender({ enabled: true });
  await act(async () => {});
  expect(mocks.getErrors).toHaveBeenCalledOnce();
  await act(() => vi.advanceTimersByTimeAsync(30_000));
  expect(mocks.getErrors).toHaveBeenCalledOnce();
});
