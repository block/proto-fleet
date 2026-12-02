import { act, render } from "@testing-library/react";
import { beforeEach, expect, test, vi } from "vitest";

import AuthenticatedShell from "./AuthenticatedShell";
import {
  asComponentId,
  asEntityKey,
  asHashboardId,
  asModuleId,
  type MinerErrorObservations,
} from "@/protoOS/store/contract";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { createEmptyTelemetryState } from "@/protoOS/store/utils/createEmptyTelemetryState";
import { boardTemperatures } from "@/protoOS/store/utils/readingFreshness";

const mocks = vi.hoisted(() => ({
  hashboardStatus: vi.fn(),
  checkFirmwareUpdate: vi.fn(() => Promise.resolve()),
  hosting: vi.fn(() => ({})),
}));

vi.mock("@/protoOS/contexts/MinerHostingContext", () => ({ useMinerHosting: mocks.hosting }));
vi.mock("@/protoOS/api/hooks/useHashboardStatus", () => ({ useHashboardStatus: mocks.hashboardStatus }));
vi.mock("@/protoOS/api/hooks/useNetworkInfo", () => ({ useNetworkInfo: vi.fn() }));
vi.mock("@/protoOS/api/hooks/useErrors", () => ({ useErrors: vi.fn() }));
vi.mock("@/protoOS/api/hooks/usePoolsInfo", () => ({ usePoolsInfo: vi.fn() }));
vi.mock("@/protoOS/api/hooks/useFirmwareUpdate", () => ({
  useFirmwareUpdate: () => ({ checkFirmwareUpdate: mocks.checkFirmwareUpdate }),
}));

beforeEach(() => vi.clearAllMocks());

test("skips eager ASIC loading", () => {
  render(<AuthenticatedShell reloadSystemInfo={vi.fn()} />);
  expect(mocks.hashboardStatus).not.toHaveBeenCalled();
});

test("refreshes CT1 last-online evidence, board temperatures, and PSU health without polling", () => {
  vi.useFakeTimers();
  const observedAt = Date.parse("2026-11-25T18:00:00Z");
  vi.setSystemTime(observedAt + 3_600_000);
  const adapter = {
    now: observedAt + 117_999,
    telemetryNow() {
      return this.now;
    },
    checkTelemetryClock: vi.fn(async () => {}),
    resumeTelemetryClock: vi.fn(async () => {
      adapter.now = NaN;
    }),
  };
  mocks.hosting.mockReturnValue({ adapter });
  const store = useMinerStore.getState();
  const component = {
    kind: "psu",
    id: asComponentId("psu-1"),
    owner: { kind: "module", id: asModuleId("module-1") },
  } as const;
  const moduleKey = asEntityKey(component.owner.id);
  const hashboardId = asHashboardId("mac:02:00:00:00:00:01");
  const sampleTime = { frameAt: observedAt, observedAt };
  const inputPower = { latest: { value: 800, units: "W" } } as const;
  const observations: MinerErrorObservations = {
    reports: [],
    thermal: [{ id: "thermal", component, samples: [{ ...sampleTime, health: "fault" }] }],
  };
  const expectReadings = (temperature: number | null, health: "fault" | "unknown", faults: number) => {
    const { telemetry, minerStatus } = useMinerStore.getState();
    const module = telemetry.rollupsByEntity.get(moduleKey);
    const psu = telemetry.psus.get(component.id);
    expect(module?.temperature?.latest?.value).toBe(temperature);
    expect(module?.power?.latest?.value).toBe(800);
    expect(psu?.inputPower?.latest?.value).toBe(800);
    expect(psu?.health).toBe(health);
    expect(minerStatus.errorsByOwner.size).toBe(faults);
  };
  const { unmount } = render(<AuthenticatedShell reloadSystemInfo={vi.fn()} />);
  try {
    store.telemetry.mergeTelemetry({
      ...createEmptyTelemetryState(),
      rollupsByEntity: new Map([
        [
          moduleKey,
          { ...boardTemperatures([{ at: observedAt, values: [25] }], adapter.now), psuInputIds: [component.id] },
        ],
      ]),
      psus: new Map([
        [
          component.id,
          {
            componentId: component.id,
            inputPower,
            health: "fault",
            observedAt: { electrical: observedAt, thermalState: observedAt },
            rawObservations: {
              electrical: [{ ...sampleTime, values: { inputPower } }],
              temperatures: [],
              thermalState: [{ ...sampleTime, health: "fault" }],
            },
          },
        ],
      ]),
    });
    store.minerStatus.setErrors(observations, adapter.now);
    adapter.now = observedAt + 118_999;
    act(() => vi.advanceTimersByTime(1_000));
    expectReadings(25, "fault", 1);

    act(() => window.dispatchEvent(new Event("focus")));
    expect(adapter.resumeTelemetryClock).toHaveBeenCalledOnce();
    expectReadings(null, "unknown", 0);
    store.telemetry.mergeTelemetry({
      ...createEmptyTelemetryState(),
      boardHealthClockAt: NaN,
      hashboards: new Map([[hashboardId, { hashboardId, healthObservedAt: observedAt }]]),
    });
    const boardTime = () => useMinerStore.getState().telemetry.boardOnline.get(hashboardId);
    expect(boardTime()?.deferredPollAt).toBe(observedAt);

    adapter.now = observedAt + 119_999;
    act(() => vi.advanceTimersByTime(1_000));
    expectReadings(25, "fault", 1);
    expect(boardTime()?.observedAt).toBe(observedAt);
    expect(boardTime()?.deferredPollAt).toBeUndefined();

    adapter.now = observedAt + 120_000;
    act(() => vi.advanceTimersByTime(1_000));
    expectReadings(null, "unknown", 0);
    expect(adapter.checkTelemetryClock).toHaveBeenCalledTimes(3);
  } finally {
    unmount();
    store.resetDeviceData();
    mocks.hosting.mockReturnValue({});
    vi.useRealTimers();
  }
  window.dispatchEvent(new Event("focus"));
  expect(adapter.resumeTelemetryClock).toHaveBeenCalledOnce();
});
