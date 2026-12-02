import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, expect, test } from "vitest";
import { usePlantAlarmFirstSeenTracking } from "./usePlantAlarmFirstSeenTracking";
import { toCanonicalContainer, toCanonicalSystemInfo } from "@/protoOS/api/adapters/mdkV2/normalize";
import { resetAlarmFirstSeenForTests } from "@/protoOS/features/containerHome/utils/alarmFirstSeen";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { createEmptyTelemetryState } from "@/protoOS/store/utils/createEmptyTelemetryState";
import { seedHardware } from "@/protoOS/tests/seedMinerStore";

const map = { containerMap: { tanks: [{ id: 1 }] } };
const alarm = { id: "coolant-low-pressure", name: "Coolant low pressure", severity: "SEVERITY_WARNING" };
const storageKey = "proto-os:plant-alarms:first-seen:device%3Act1-test";

/** Merges a plant observation through the real normalizer, as a poll would. */
const observe = (alarms?: object[]) =>
  act(() => {
    const fixture = toCanonicalContainer(
      map,
      {},
      { timestamp: new Date().toISOString(), alarms, plant: { alarmActive: Boolean(alarms?.length) } } as never,
      "ct1-test",
      NaN,
    );
    const store = useMinerStore.getState();
    seedHardware(fixture.hardware);
    store.telemetry.mergeTelemetry(fixture.telemetry);
  });

beforeEach(() => {
  localStorage.clear();
  resetAlarmFirstSeenForTests();
  useMinerStore.getState().resetDeviceData();
  useMinerStore
    .getState()
    .systemInfo.setSystemInfo(toCanonicalSystemInfo({ info: { id: "ct1-test", product: "CT1" } }));
});
afterEach(() => localStorage.clear());

test("records the alarms each plant reading lists, on any page", () => {
  renderHook(() => usePlantAlarmFirstSeenTracking());
  expect(localStorage.getItem(storageKey)).toBeNull();
  observe([alarm]);
  expect(JSON.parse(localStorage.getItem(storageKey)!)).toHaveProperty("coolant-low-pressure");
});

test("treats a plant reading without an alarm list as unknown rather than clear", () => {
  renderHook(() => usePlantAlarmFirstSeenTracking());
  observe([alarm]);
  const recorded = localStorage.getItem(storageKey);
  act(() => {
    const store = useMinerStore.getState();
    const plantId = [...store.hardware.plant.values()].find((component) => component.kind === "plant")!.ref.id;
    const telemetry = createEmptyTelemetryState();
    telemetry.plant.set(plantId, { componentId: plantId, alarmActive: true });
    store.telemetry.mergeTelemetry(telemetry);
  });
  expect(localStorage.getItem(storageKey)).toBe(recorded);
});

test("stops recording once unmounted", () => {
  const { unmount } = renderHook(() => usePlantAlarmFirstSeenTracking());
  unmount();
  observe([alarm]);
  expect(localStorage.getItem(storageKey)).toBeNull();
});
