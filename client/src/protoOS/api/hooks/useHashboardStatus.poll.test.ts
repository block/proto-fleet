import { act, cleanup, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";

import { useHashboardStatus } from "./useHashboardStatus";
import { FleetAdapter } from "@/protoOS/api/adapters/fleet";
import type { FleetBoardASICFrame } from "@/protoOS/api/adapters/fleet/source";
import { toCanonicalHashboardStatus } from "@/protoOS/api/adapters/mdkV2/normalize";
import type { HashboardStatus } from "@/protoOS/api/adapters/types";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import { asAsicId } from "@/protoOS/store/contract";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { getHashboardId } from "@/protoOS/store/utils/entityIds";

vi.mock("@/protoOS/contexts/MinerHostingContext", () => ({ useMinerHosting: vi.fn() }));
// Use the real auth retry with a handler that refreshes on a 401.
const refreshToken = vi.fn(async (): Promise<string | null> => "fresh-token");
type AuthErrorHandler = (props: {
  error: { status?: number };
  onError?: (error: unknown) => void;
  onSuccess?: (token: string) => unknown;
}) => unknown;
const handleAuthErrors: AuthErrorHandler = async ({ error, onError, onSuccess }) => {
  if (error?.status !== 401) return onError?.(error);
  const token = await refreshToken();
  return token === null ? onError?.(error) : onSuccess?.(token);
};
vi.mock("@/protoOS/store/hooks/useAuth", () => ({
  useAuthErrors: () => ({ handleAuthErrors }),
}));

const status = (serial: string, temperature: number): HashboardStatus => {
  const id = `mac:${serial}:asic:0`;
  return {
    serial,
    asicIds: [id],
    asics: [{ id, hashboardSerial: serial, index: 0, row: 0, column: 0 }],
    asicTelemetry: [{ asicId: id, temperature: { value: temperature, units: "°C" } }],
  };
};

const streamHashboardStatus = vi.fn();
const getHashboardStatus = vi.fn(async (serials: string[]) => serials.map((serial) => status(serial, 40)));

const temperature = (serial: string) =>
  useMinerStore.getState().telemetry.asics.get(asAsicId(`mac:${serial}:asic:0`))?.temperature?.latest?.value;

const mockAdapter = (adapter: object) =>
  vi
    .mocked(useMinerHosting)
    .mockReturnValue({ adapter, isFleetHosted: false } as unknown as ReturnType<typeof useMinerHosting>);

describe("useHashboardStatus polling", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    streamHashboardStatus.mockClear();
    getHashboardStatus.mockReset();
    getHashboardStatus.mockImplementation(async (serials: string[]) => serials.map((serial) => status(serial, 40)));
    refreshToken.mockReset();
    refreshToken.mockResolvedValue("fresh-token");
    mockAdapter({ getHashboardStatus, streamHashboardStatus });
    useMinerStore.getState().resetDeviceData();
  });
  afterEach(() => {
    cleanup();
    vi.useRealTimers();
  });

  test("polls even when the adapter supports streams", async () => {
    const { result, unmount } = renderHook(() =>
      useHashboardStatus({ hashboardSerialNumbers: ["AA:01", "AA:02"], poll: true }),
    );
    await act(() => vi.advanceTimersByTimeAsync(0));
    expect(result.current.data).toHaveLength(2);
    expect(temperature("AA:01")).toBe(40);
    expect(streamHashboardStatus).not.toHaveBeenCalled();
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(getHashboardStatus).toHaveBeenCalledTimes(2);
    unmount();
    await act(() => vi.advanceTimersByTimeAsync(20_000));
    expect(getHashboardStatus).toHaveBeenCalledTimes(2);
  });

  test("clears the previous board map only when the controller sends an empty layout", async () => {
    const serial = "AA:01";
    const { result } = renderHook(() => useHashboardStatus({ hashboardSerialNumbers: [serial], poll: true }));
    const asicIds = () => useMinerStore.getState().hardware.getHashboard(serial)?.asicIds;
    await act(() => vi.advanceTimersByTimeAsync(0));
    expect(asicIds()).toHaveLength(1);

    getHashboardStatus.mockResolvedValue([toCanonicalHashboardStatus(serial, { asics: [] })]);
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(asicIds()).toHaveLength(1);

    getHashboardStatus.mockResolvedValue([toCanonicalHashboardStatus(serial, { layout: { entries: [] }, asics: [] })]);
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(asicIds()).toEqual([]);
    expect(result.current.error).toBeUndefined();
    expect(
      useMinerStore.getState().telemetry.hashboards.get(getHashboardId(serial))?.maximumAsicTemperature?.latest?.value,
    ).toBeNull();
  });

  test("clears an explicitly withdrawn layout through the Fleet adapter and store", async () => {
    const serial = "HB-1";
    let snapshot: FleetBoardASICFrame = {
      asicsPerStack: 52,
      asics: [{ index: 0, temperatureC: 61, voltageV: 0.3, hashrateGhs: 100, frequencyMhz: 500, passRatePercent: 99 }],
    };
    const adapter = FleetAdapter.fromSource({
      product: "ct1",
      scope: "module",
      getModuleView: async () => ({
        moduleKey: "module:1",
        name: "Module",
        tankPosition: 1,
        modulePosition: 1,
        state: "active",
        issues: [],
        slots: [{ position: 1, occupancy: "occupied", board: { boardKey: "1", serial, state: "active", issues: [] } }],
      }),
      getBoardReadings: async () => [snapshot],
    });
    mockAdapter(adapter);
    const { result } = renderHook(() => useHashboardStatus({ hashboardSerialNumbers: [serial], poll: true }));
    const asicIds = () => useMinerStore.getState().hardware.getHashboard(serial)?.asicIds;
    await act(() => vi.advanceTimersByTimeAsync(0));
    expect(asicIds()).toHaveLength(1);

    snapshot = { asicsPerStack: 0, asics: [] };
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(asicIds()).toHaveLength(1);
    expect(result.current.error).toMatch(/no ASIC readings/);

    snapshot = { ...snapshot, layoutCleared: true };
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(asicIds()).toEqual([]);
    expect(result.current.error).toBeUndefined();
    expect(
      useMinerStore.getState().telemetry.hashboards.get(getHashboardId(serial))?.maximumAsicTemperature?.latest?.value,
    ).toBeNull();
  });

  test("drops deselected readings and ignores the old in-flight poll", async () => {
    const { result, rerender } = renderHook(
      ({ serials }) => useHashboardStatus({ hashboardSerialNumbers: serials, poll: true }),
      { initialProps: { serials: ["AA:01", "AA:02"] } },
    );
    await act(() => vi.advanceTimersByTimeAsync(0));
    let resolve!: (value: HashboardStatus[]) => void;
    getHashboardStatus.mockImplementation(
      () =>
        new Promise((done) => {
          resolve = done;
        }),
    );
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    const old = resolve;
    rerender({ serials: ["AA:01"] });
    expect(result.current.data.map((board) => board.serial)).toEqual(["AA:01"]);
    await act(async () => old([status("AA:02", 70)]));
    expect(result.current.data.map((board) => board.serial)).toEqual(["AA:01"]);
    expect(result.current.pending).toBe(true);
    expect(temperature("AA:02")).toBe(40);
    rerender({ serials: [] });
    expect(result.current.data).toEqual([]);
    expect(result.current.pending).toBe(false);
    expect(result.current.error).toBeUndefined();
  });

  test("keeps last readings and an error until a poll succeeds", async () => {
    const { result } = renderHook(() => useHashboardStatus({ hashboardSerialNumbers: ["AA:01"], poll: true }));
    await act(() => vi.advanceTimersByTimeAsync(0));
    getHashboardStatus.mockRejectedValue({ status: 503, error: { message: "controller restarting" } });
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(result.current.error).toBe("controller restarting");
    expect(result.current.data).toHaveLength(1);
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(result.current.error).toBe("controller restarting");
    getHashboardStatus.mockImplementation(async (serials: string[]) => serials.map((serial) => status(serial, 50)));
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(result.current.error).toBeUndefined();
    expect(temperature("AA:01")).toBe(50);
  });

  test("updates healthy boards while retaining failed board readings and a warning", async () => {
    const { result } = renderHook(() =>
      useHashboardStatus({ hashboardSerialNumbers: ["AA:01", "AA:02", "AA:03"], poll: true }),
    );
    await act(() => vi.advanceTimersByTimeAsync(0));
    getHashboardStatus.mockResolvedValue([
      status("AA:01", 50),
      { serial: "AA:02", error: "unavailable", asicIds: [], asics: [], asicTelemetry: [] },
      status("AA:03", 60),
    ]);
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect([temperature("AA:01"), temperature("AA:02"), temperature("AA:03")]).toEqual([50, 40, 60]);
    expect(result.current.error).toBe("unavailable");
  });

  test("refreshes authentication for a failed poll", async () => {
    getHashboardStatus.mockRejectedValueOnce({ status: 401, error: { message: "expired" } });
    const { result } = renderHook(() => useHashboardStatus({ hashboardSerialNumbers: ["AA:01"], poll: true }));
    await act(() => vi.advanceTimersByTimeAsync(0));
    expect(refreshToken).toHaveBeenCalledTimes(1);
    expect(result.current.data).toHaveLength(1);
    expect(result.current.error).toBeUndefined();
  });
});
