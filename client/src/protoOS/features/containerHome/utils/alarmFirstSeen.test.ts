import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { recordAlarmsSeen, resetAlarmFirstSeenForTests, useAlarmFirstSeen } from "./alarmFirstSeen";
import type { PlantAlarm } from "@/protoOS/store/contract";

const pump: PlantAlarm = { id: "coolant-low-pressure", name: "Coolant low pressure", severity: "warning" };
const tank: PlantAlarm = { name: "Tank B over temperature", severity: "critical", componentId: "tank-b" };

beforeEach(() => {
  localStorage.clear();
  resetAlarmFirstSeenForTests();
});
afterEach(() => localStorage.clear());

test("keeps the time an alarm was first listed while it stays listed", () => {
  recordAlarmsSeen("ct1", [pump], 1_000);
  expect(recordAlarmsSeen("ct1", [pump, tank], 5_000)).toEqual({
    "coolant-low-pressure": 1_000,
    "Tank B over temperature:tank-b": 5_000,
  });
});

test("starts over when an alarm clears and is raised again", () => {
  recordAlarmsSeen("ct1", [pump], 1_000);
  recordAlarmsSeen("ct1", [], 2_000);
  expect(recordAlarmsSeen("ct1", [pump], 3_000)).toEqual({ "coolant-low-pressure": 3_000 });
});

test("survives a reload through storage, per controller", () => {
  recordAlarmsSeen("ct1", [pump], 1_000);
  resetAlarmFirstSeenForTests();
  expect(recordAlarmsSeen("ct1", [pump], 9_000)).toEqual({ "coolant-low-pressure": 1_000 });
  expect(recordAlarmsSeen("ct2", [pump], 9_000)).toEqual({ "coolant-low-pressure": 9_000 });
});

test("ignores a malformed stored record", () => {
  localStorage.setItem("proto-os:plant-alarms:first-seen:ct1", "{not json");
  expect(recordAlarmsSeen("ct1", [pump], 4_000)).toEqual({ "coolant-low-pressure": 4_000 });
});

test("keeps only numeric times from a stored record", () => {
  localStorage.setItem(
    "proto-os:plant-alarms:first-seen:ct1",
    JSON.stringify({ "coolant-low-pressure": 1_000, "Tank B over temperature:tank-b": "yesterday" }),
  );
  expect(recordAlarmsSeen("ct1", [pump, tank], 5_000)).toEqual({
    "coolant-low-pressure": 1_000,
    "Tank B over temperature:tank-b": 5_000,
  });
});

test("takes another tab's record over its own cache, whichever is earlier", () => {
  recordAlarmsSeen("ct1", [pump], 3_000);
  // Another tab saw the alarm earlier and wrote its record behind this tab's cache.
  localStorage.setItem("proto-os:plant-alarms:first-seen:ct1", JSON.stringify({ "coolant-low-pressure": 1_000 }));
  expect(recordAlarmsSeen("ct1", [pump, tank], 5_000)).toEqual({
    "coolant-low-pressure": 1_000,
    "Tank B over temperature:tank-b": 5_000,
  });
  // Another tab saw the alarm clear and come back: the new occurrence must not inherit the old time.
  localStorage.setItem("proto-os:plant-alarms:first-seen:ct1", JSON.stringify({ "coolant-low-pressure": 8_000 }));
  expect(recordAlarmsSeen("ct1", [pump], 9_000)).toEqual({ "coolant-low-pressure": 8_000 });
});

test("follows another tab's writes while the record is on screen", () => {
  const key = "proto-os:plant-alarms:first-seen:ct1";
  const { result } = renderHook(() => useAlarmFirstSeen("ct1", undefined));
  act(() => void recordAlarmsSeen("ct1", [pump], 1_000));
  const writeElsewhere = (value: string | null) =>
    act(() => {
      if (value === null) localStorage.clear();
      else localStorage.setItem(key, value);
      window.dispatchEvent(new StorageEvent("storage", { key: value === null ? null : key, newValue: value }));
    });
  // The other tab saw the alarm clear and come back.
  writeElsewhere(JSON.stringify({ "coolant-low-pressure": 4_000 }));
  expect(result.current).toEqual({ "coolant-low-pressure": 4_000 });
  expect(recordAlarmsSeen("ct1", [pump], 5_000)).toEqual({ "coolant-low-pressure": 4_000 });
  // The other tab cleared storage altogether.
  writeElsewhere(null);
  expect(result.current).toEqual({});
});

test("still serves the session when storage cannot be written", () => {
  const setItem = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
    throw new Error("QuotaExceededError");
  });
  try {
    expect(recordAlarmsSeen("ct1", [pump], 1_000)).toEqual({ "coolant-low-pressure": 1_000 });
    expect(recordAlarmsSeen("ct1", [pump, tank], 2_000)).toEqual({
      "coolant-low-pressure": 1_000,
      "Tank B over temperature:tank-b": 2_000,
    });
  } finally {
    setItem.mockRestore();
  }
});

test("re-renders subscribers when a record changes, and not otherwise", () => {
  const { result } = renderHook(() => useAlarmFirstSeen("ct1", undefined));
  expect(result.current).toEqual({});
  act(() => void recordAlarmsSeen("ct1", [pump], 1_000));
  expect(result.current).toEqual({ "coolant-low-pressure": 1_000 });
  const before = result.current;
  act(() => void recordAlarmsSeen("ct1", [pump], 2_000));
  expect(result.current).toBe(before);
  act(() => void recordAlarmsSeen("ct2", [tank], 3_000));
  expect(result.current).toBe(before);
});

test("records the alarms it is given for the controller it is given", () => {
  const { rerender } = renderHook(({ alarms }) => useAlarmFirstSeen("ct1", alarms), {
    initialProps: { alarms: undefined as readonly PlantAlarm[] | undefined },
  });
  expect(localStorage.getItem("proto-os:plant-alarms:first-seen:ct1")).toBeNull();
  rerender({ alarms: [pump] });
  expect(JSON.parse(localStorage.getItem("proto-os:plant-alarms:first-seen:ct1")!)).toHaveProperty(
    "coolant-low-pressure",
  );
});
