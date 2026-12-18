import { expect, test } from "vitest";
import {
  V2HashboardErrorCause as Cause,
  type V2GetContainerMapResponse,
  type V2Hashboard,
  V2MiningState,
} from "./generated/generatedApi";
import { toCanonicalContainer, toErrorObservations } from "./normalize";
import { getScopeHealth } from "@/protoOS/components/StatusModal/scopeHealth";
import { buildModuleGrid } from "@/protoOS/features/containerHome/utils/buildContainerSummary";
import { buildModuleRows } from "@/protoOS/features/modules/moduleListModel";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { resolvePsuRef, resolveReportedPsu, visibleMinerErrors } from "@/protoOS/store/utils/visibleMinerErrors";

const supply = Cause.HASHBOARD_ERROR_CAUSE_BOARD_POWER_SUPPLY;
const thermal = Cause.HASHBOARD_ERROR_CAUSE_BOARD_POWER_SUPPLY_OVER_TEMPERATURE;
const at = Date.parse("2026-11-17T19:00:00Z");
const timestamp = new Date(at).toISOString();
const wire = (modules: V2Hashboard[][]): V2GetContainerMapResponse => ({
  containerMap: {
    tanks: [
      {
        id: 1,
        modules: modules.map((boards, module) => ({
          id: module + 1,
          slots: boards.map((board, slot) => ({
            hashboard: {
              serial: `M${module + 1}-B${slot + 1}`,
              location: { hashboardPosition: slot + 1 },
              ...board,
            },
          })),
        })),
      },
    ],
  },
});

test("treats blank supply serial numbers as missing in both faults and hardware", () => {
  const response = wire([[{ psuIdentity: { serial: "   " }, health: { timestamp, errors: [{ cause: supply }] } }]]);
  const [fault] = toErrorObservations(response, "ct1").reports;
  const [psu] = toCanonicalContainer(response, {}, {}, "ct1", at).hardware.psus.values();
  expect(psu.serialNumber).toBeUndefined();
  expect(fault.source!.modulePosition!.serial).toBe(psu.serialNumber);
});

test("uses the latest thermal state when only one board identifies the supply", () => {
  const response = wire([
    [
      {
        psuIdentity: { serial: " PSU1 " },
        health: {
          timestamp,
          psuThermal: { thermalStateValid: true, thermalStateAgeMs: 10_000, overTemperatureFault: true },
        },
      },
      { health: { timestamp, psuThermal: { thermalStateValid: true, thermalStateAgeMs: 1_000 } } },
    ],
  ]);
  expect(visibleMinerErrors(toErrorObservations(response, "ct1"), at)).toEqual([]);
});

test("groups reports with and without a serial when only one supply is identified", () => {
  const response = wire([
    [
      { health: { timestamp, warnings: [{ cause: supply }] } },
      { psuIdentity: { serial: " PSU1 " }, health: { timestamp, errors: [{ cause: supply }] } },
    ],
  ]);
  expect(toErrorObservations(response, "ct1").reports).toMatchObject([
    {
      source: { modulePosition: { serial: "PSU1" } },
      severity: "critical",
      reportedBy: [{ label: "Board 1" }, { label: "Board 2" }],
    },
  ]);
});

test("keeps reports and thermal readings separate when boards disagree on the supply serial", () => {
  const response = wire([
    [
      {
        psuIdentity: { serial: "OLD" },
        health: { timestamp, errors: [{ cause: supply }], psuThermal: { thermalStateValid: true } },
      },
      {
        psuIdentity: { serial: " NEW " },
        health: { timestamp, warnings: [{ cause: supply }, { cause: thermal }] },
      },
      {
        psuIdentity: { serial: "NEW" },
        health: { timestamp, psuThermal: { thermalStateValid: true, overTemperatureFault: true } },
      },
    ],
  ]);
  const observations = toErrorObservations(response, "ct1");
  const faults = visibleMinerErrors(observations, at);
  expect(faults).toHaveLength(3);
  const mixed = toCanonicalContainer(response, {}, {}, "ct1", at).hardware;
  expect(faults.every((fault) => resolveReportedPsu(fault, mixed))).toBe(true);
  const current = wire([[{ psuIdentity: { serial: "NEW" } }]]);
  const { hardware } = toCanonicalContainer(current, {}, {}, "ct1", at);
  expect(faults.flatMap((fault) => resolveReportedPsu(fault, hardware) ?? [])).toMatchObject([
    { code: supply, severity: "warning", reportedBy: [{ label: "Board 2" }] },
    { code: "PSU_OVER_TEMPERATURE_FAULT", severity: "critical", reportedBy: [{ label: "Board 2" }] },
  ]);
});

test("groups explicit PSU reports per module, retains reporters, and uses the highest severity", () => {
  const response = wire([
    [
      { health: { timestamp, errors: [{ cause: supply }, { cause: supply }] } },
      { health: { timestamp, warnings: [{ cause: supply }] } },
    ],
    [{ health: { timestamp, errors: [{ cause: supply }] } }],
  ]);
  const { reports } = toErrorObservations(response, "ct1");
  expect(reports).toHaveLength(2);
  expect(reports[0]).toMatchObject({
    component: { kind: "psu" },
    severity: "critical",
    message: "Power supply fault",
    reportedBy: [
      { label: "Board 1", component: { kind: "hashboard" }, observedAt: at },
      { label: "Board 2", component: { kind: "hashboard" }, observedAt: at },
    ],
  });
  expect(reports[0].component?.id).not.toBe(reports[1].component?.id);
  const fixture = toCanonicalContainer(response, {}, {}, "ct1", at);
  const { topology } = fixture.hardware;
  if (topology?.kind !== "container") throw new Error("Expected a container");
  expect(buildModuleRows(topology, fixture.telemetry, reports, at).map((row) => row.issueCount)).toEqual([1, 1]);
  expect(fixture.hardware.psus.size).toBe(2);
  expect([...fixture.telemetry.psus.values()].every((psu) => psu.health === "unknown")).toBe(true);
});

test("drops a previous supply fault when the module ID and supply serial both change", () => {
  const reporter = { serial: "HB1", moduleId: "M1", psuIdentity: { serial: "PSU1" } };
  const previous = wire([[{ ...reporter, health: { errors: [{ cause: supply }] } }]]);
  const [fault] = toErrorObservations(previous, "ct1").reports;
  const position = fault.source!.modulePosition!;
  const replacement = { ...reporter, moduleId: "M2", psuIdentity: { serial: "PSU2" } };
  const inventory = (modules: V2Hashboard[][]) => toCanonicalContainer(wire(modules), {}, {}, "ct1", at).hardware;
  const current = inventory([[replacement]]);
  expect(resolvePsuRef(position, current)).toBeUndefined();
  expect(resolveReportedPsu(fault, current)).toBeUndefined();
  // Older inventory cannot disprove a newer fault or transfer it to another module.
  expect(resolveReportedPsu(fault, current, true)).toBe(fault);
  expect(resolvePsuRef(position, inventory([[], [replacement]]))).toEqual(position.originalRef);
  expect(resolvePsuRef(position, inventory([[{ ...replacement, psuIdentity: undefined }]]))).toEqual(
    position.originalRef,
  );
});

test("retains a PSU report across a missing module ID without following a board to another position", () => {
  const board = { serial: "reporter", psuIdentity: { serial: "PSU1" } };
  const previous = wire([[{ moduleId: "M1" }, { ...board, health: { errors: [{ cause: supply }] } }]]);
  const { reports } = toErrorObservations(previous, "ct1");
  const counts = (response: V2GetContainerMapResponse) => {
    const { hardware, telemetry } = toCanonicalContainer(response, {}, {}, "ct1", at);
    if (hardware.topology?.kind !== "container") throw new Error("Expected a container");
    const resolved = reports.flatMap((report) => resolveReportedPsu(report, hardware) ?? []);
    return buildModuleRows(hardware.topology, telemetry, resolved, at).map((row) => row.issueCount);
  };
  expect(counts(wire([[board]]))).toEqual([1]);
  const replacement = { ...board, psuIdentity: { serial: "PSU2" } };
  expect(counts(wire([[replacement]]))).toEqual([null]);
  expect(counts(wire([[{ psuIdentity: { model: "CT1" } }, replacement]]))).toEqual([null]);
  expect(counts(wire([[{ moduleId: "M1" }, replacement]]))).toEqual([null]);
  const current = { ...replacement, moduleId: "M1", health: {} };
  expect(counts(wire([[current, { health: {} }, { health: {} }]]))).toEqual([0]);
  expect(counts(wire([[{ ...current, health: { warnings: [{ stack: 2 }] } }]]))).toEqual([1]);
  expect(counts(wire([[], [board]]))).toEqual([null, null]);
  expect(counts(wire([[{ ...board, moduleId: "replacement" }]]))).toEqual([null]);
});

test("keeps health unknown when mining continues without a hashboard health report", () => {
  const health = { timestamp, psuThermal: { thermalStateValid: true } };
  const read = (firstHealth?: typeof health) => {
    const boards = [firstHealth, health, health].map((sample) => ({
      health: sample,
      miningState: V2MiningState.MINING_STATE_MINING,
    }));
    const { hardware, telemetry } = toCanonicalContainer(wire([boards]), {}, {}, "ct1", at);
    const { topology } = hardware;
    if (topology?.kind !== "container") throw new Error("Expected a container");
    const [module] = [...topology.modules.values()];
    const expected = firstHealth ? "healthy" : "unknown";
    expect(buildModuleRows(topology, telemetry, [], at)[0].status).toBe(expected);
    expect(buildModuleGrid(hardware, telemetry, [], "", at)!.tanks[0].modules[0]).toMatchObject({
      state: expected,
      boards: [expected, "healthy", "healthy"],
    });
    return getScopeHealth({ kind: "module", id: module.id }, hardware, telemetry, [], at)!;
  };
  const partial = read();
  expect(partial.title).toBe("Status unknown");
  expect(partial.observations).toMatchObject([
    { component: { kind: "hashboard" }, message: "Readings unavailable", status: "unknown" },
  ]);
  expect(read(health).title).toBe("All components operational");
});

test("keeps a current thermal fault through a partial map only until the reading expires", () => {
  const board = { serial: "reporter" };
  const health = { timestamp, psuThermal: { thermalStateValid: true, overTemperatureFault: true } };
  const observations = toErrorObservations(wire([[{ moduleId: "M1" }, { ...board, health }]]), "ct1");
  const { hardware, telemetry } = toCanonicalContainer(wire([[board]]), {}, {}, "ct1", at);
  const [module] = [...hardware.topology!.modules.values()];
  const summary = (now: number) =>
    getScopeHealth(
      { kind: "module", id: module.id },
      hardware,
      telemetry,
      visibleMinerErrors(observations, now).flatMap((report) => resolveReportedPsu(report, hardware) ?? []),
      now,
    )!;
  expect(summary(at).errors).toMatchObject([{ code: "PSU_OVER_TEMPERATURE_FAULT" }]);
  expect(summary(at + 120_000).errors).toEqual([]);
});

test("does not attribute ordinary board current or voltage faults to the PSU", () => {
  const { reports } = toErrorObservations(
    wire([
      [
        {
          health: {
            errors: [
              { cause: Cause.HASHBOARD_ERROR_CAUSE_BOARD_OVER_CURRENT },
              { cause: Cause.HASHBOARD_ERROR_CAUSE_BOARD_OVER_VOLTAGE },
            ],
          },
        },
      ],
    ]),
    "ct1",
  );
  expect(reports).toHaveLength(2);
  expect(reports.every((error) => error.component?.kind === "hashboard")).toBe(true);
});

test("coalesces board overtemperature reports and PSU thermal flags into one issue", () => {
  const observations = toErrorObservations(
    wire([
      [
        {
          health: {
            timestamp,
            errors: [{ cause: thermal }],
            psuThermal: { thermalStateValid: true, overTemperatureFault: true, overTemperatureWarning: true },
          },
        },
      ],
    ]),
    "ct1",
  );
  const errors = visibleMinerErrors(observations, at);
  expect(errors).toHaveLength(1);
  expect(errors[0]).toMatchObject({
    component: { kind: "psu" },
    severity: "critical",
    reportedBy: [{ label: "Board 1" }],
  });
});

test.each([false, true])("expires thermal evidence between polls (board warning present: %s)", (boardWarning) => {
  const response = wire([
    [
      {
        miningState: V2MiningState.MINING_STATE_MINING,
        health: {
          timestamp,
          warnings: boardWarning ? [{ cause: thermal }] : [],
          psuThermal: { thermalStateValid: true, thermalStateAgeMs: 119_000, overTemperatureFault: true },
        },
      },
    ],
  ]);
  const { hardware, telemetry } = toCanonicalContainer(response, {}, {}, "ct1", at);
  const status = () => useMinerStore.getState().minerStatus;
  const errors = () => [...status().errorsByOwner.values()].flat();
  const scope = { kind: "container" } as const;
  status().setErrors(toErrorObservations(response, "ct1"), at);
  try {
    status().refreshThermalFaults(at + 999);
    expect(errors()).toMatchObject([{ severity: "critical" }]);
    expect(getScopeHealth(scope, hardware, telemetry, errors(), at + 999)?.needsAttention).toBe(true);
    status().refreshThermalFaults(at + 1_000);
    expect(getScopeHealth(scope, hardware, telemetry, errors(), at + 1_000)?.needsAttention).toBe(boardWarning);
    if (boardWarning) {
      expect(errors()).toMatchObject([{ code: thermal, severity: "warning", reportedBy: [{ label: "Board 1" }] }]);
    } else {
      expect(errors()).toEqual([]);
    }
  } finally {
    status().setErrors([]);
  }
});

test.each([false, true])(
  "recovers a thermal fault from a map received without a clock (board warning: %s)",
  (boardWarning) => {
    const response = wire([
      [
        {
          health: {
            timestamp,
            warnings: boardWarning ? [{ cause: thermal }] : [],
            psuThermal: { thermalStateValid: true, overTemperatureFault: true },
          },
        },
      ],
    ]);
    const status = () => useMinerStore.getState().minerStatus;
    const errors = () => [...status().errorsByOwner.values()].flat();
    try {
      status().setErrors(toErrorObservations(response, "ct1"), NaN);
      expect(errors().map((error) => error.severity)).toEqual(boardWarning ? ["warning"] : []);
      status().refreshThermalFaults(at + 5_000);
      expect(errors()).toMatchObject([{ severity: "critical" }]);
      status().refreshThermalFaults(at + 120_000);
      expect(errors().map((error) => error.severity)).toEqual(boardWarning ? ["warning"] : []);
      status().setErrors([]);
      status().refreshThermalFaults(at);
      expect(errors()).toEqual([]);
    } finally {
      status().setErrors([]);
    }
  },
);

test("uses the latest eligible thermal state and rejects a future enclosing frame even when its adjusted age is current", () => {
  const board = (offset: number, fault: boolean, age: number): V2Hashboard => ({
    health: {
      timestamp: new Date(at + offset).toISOString(),
      psuThermal: { thermalStateValid: true, overTemperatureFault: fault, thermalStateAgeMs: age },
    },
  });
  const response = wire([[board(-2_000, true, 0), board(-1_000, false, 0), board(10_000, true, 10_000)]]);
  const observations = toErrorObservations(response, "ct1");
  expect(visibleMinerErrors(observations, at)).toEqual([]);
  expect(visibleMinerErrors(observations, at + 10_000)).toMatchObject([{ severity: "critical" }]);
});

test("keeps source observation time and stable identity across report reordering and recovery", () => {
  const response = wire([
    [
      { health: { timestamp: "2020-01-01T00:00:00Z", errors: [{ cause: supply }] } },
      { health: { errors: [{ cause: supply }] } },
    ],
  ]);
  const { reports: original } = toErrorObservations(response, "ct1");
  expect(original[0]).toMatchObject({
    reportedBy: [{ observedAt: Date.parse("2020-01-01T00:00:00Z") }, { observedAt: undefined }],
  });
  response.containerMap!.tanks![0].modules![0].slots!.reverse();
  expect(toErrorObservations(response, "ct1").reports[0].id).toBe(original[0].id);
  for (const slot of response.containerMap!.tanks![0].modules![0].slots!) slot.hashboard!.health!.errors = [];
  expect(toErrorObservations(response, "ct1").reports).toEqual([]);
});
