import { act, renderHook } from "@testing-library/react";
import { beforeEach, expect, test } from "vitest";
import { useMinerStatusCircle } from "./useMinerStatusCircle";
import { useMinerStatusTitle } from "./useMinerStatusTitle";
import { moduleFixture } from "@/protoOS/api/adapters/mdkV2/moduleFixtures";
import { toErrorObservations } from "@/protoOS/api/adapters/mdkV2/normalize";
import { transformErrorsForModal } from "@/protoOS/components/StatusModal/utils";
import { asModuleId, type MinerError } from "@/protoOS/store/contract";
import {
  isPlantAlarmError,
  useDetailedErrors,
  useErrors,
  useGroupedErrors,
  useHasIssues,
} from "@/protoOS/store/hooks/useMinerStatus";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { seedHardware } from "@/protoOS/tests/seedMinerStore";

// Generated MDK enums are private to the adapter; their values are the wire strings.
type Severity = NonNullable<
  NonNullable<NonNullable<Parameters<typeof toErrorObservations>[2]>["alarms"]>[number]["severity"]
>;

const plantAlarms = () =>
  toErrorObservations({}, "ct1", {
    alarms: [
      { id: "COOLANT_LOW", name: "Coolant low pressure", severity: "SEVERITY_WARNING" as Severity },
      { id: "TANK_B_HOT", name: "Tank B outlet over temperature", severity: "SEVERITY_CRITICAL" as Severity },
    ],
  }).reports;

const hashboardFault: MinerError = {
  id: "hashboard-fault",
  code: "hashboard-fault",
  message: "Hashboard fault",
  severity: "critical",
  owner: { kind: "module", id: asModuleId("module:1") },
  source: { kind: "hashboard", slot: 1 },
};

const rigFault: MinerError = {
  id: "rig-fault",
  code: "rig-fault",
  message: "Control board fault",
  severity: "critical",
  owner: { kind: "module", id: asModuleId("module:1") },
  source: { kind: "rig" },
};

beforeEach(() => useMinerStore.getState().resetDeviceData());

test("keeps informational CT1 alarms in reports without counting them as faults", () => {
  seedHardware(moduleFixture().hardware);
  const info = toErrorObservations({}, "ct1", {
    alarms: [{ id: "DOOR", name: "Door open", severity: "SEVERITY_INFO" as Severity }],
  }).reports;
  const { setErrors } = useMinerStore.getState().minerStatus;
  setErrors(info);
  const { result } = renderHook(() => ({
    reports: useErrors(),
    alarms: useGroupedErrors().plant,
    hasIssues: useHasIssues(),
    indicator: useMinerStatusCircle(),
    title: useMinerStatusTitle().title,
  }));
  expect(result.current.alarms).toMatchObject([{ message: "Info: Door open" }]);
  expect(result.current.reports).toEqual(result.current.alarms);
  expect(result.current.hasIssues).toBe(false);
  expect(result.current.indicator).not.toBe("error");
  act(() => setErrors([...info, ...plantAlarms()]));
  expect(result.current.alarms).toHaveLength(3);
  expect(result.current.hasIssues).toBe(true);
  expect(result.current.indicator).toBe("error");
  expect(result.current.title).toBe("2 issues");
});

test("counts plant alarms as issues instead of control board failures", () => {
  act(() => useMinerStore.getState().minerStatus.setErrors(plantAlarms()));
  const grouped = renderHook(() => useGroupedErrors()).result.current;
  expect(grouped.system).toEqual([]);
  expect(grouped.plant).toHaveLength(2);
  expect(renderHook(() => useMinerStatusTitle()).result.current.title).toBe("2 issues");
});

test("plant alarms alongside a hardware fault read as multiple failures", () => {
  act(() => useMinerStore.getState().minerStatus.setErrors([...plantAlarms(), hashboardFault]));
  expect(renderHook(() => useMinerStatusTitle()).result.current.title).toBe("Multiple failures");
});

test("rig errors without a component still count as control board failures", () => {
  act(() => useMinerStore.getState().minerStatus.setErrors([rigFault]));
  const grouped = renderHook(() => useGroupedErrors()).result.current;
  expect(grouped.system).toHaveLength(1);
  expect(grouped.plant).toEqual([]);
  expect(isPlantAlarmError(rigFault)).toBe(false);
});

test("labels plant alarm rows in the status modal", () => {
  act(() => useMinerStore.getState().minerStatus.setErrors(plantAlarms()));
  const errors = renderHook(() => useDetailedErrors()).result.current;
  expect(transformErrorsForModal(errors, () => "unused").map((row) => [row.componentName, row.message])).toEqual([
    ["Container alarm", "Warning: Coolant low pressure"],
    ["Container alarm", "Critical: Tank B outlet over temperature"],
  ]);
});
