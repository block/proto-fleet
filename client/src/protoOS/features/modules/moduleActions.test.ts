import { expect, test } from "vitest";
import { moduleActionTarget } from "./moduleActions";
import { buildModuleRows } from "./moduleListModel";
import { tanksFixture } from "@/protoOS/features/tanks/Tanks.fixtures";
import { asComponentId } from "@/protoOS/store/contract";

test("targets only the selected modules' boards across repeated tank positions", () => {
  const { topology } = tanksFixture(2, 2);
  const [first, second] = topology.tanks.values();
  const target = moduleActionTarget(topology, [first.moduleIds[0], second.moduleIds[0], first.moduleIds[0]]);
  expect(target?.names).toEqual(["T1-P1", "T2-P1"]);
  expect(target?.identifiers).toEqual(["T1-M1-HB1", "T1-M1-HB2", "T1-M1-HB3", "T2-M1-HB1", "T2-M1-HB2", "T2-M1-HB3"]);
  expect(moduleActionTarget(topology, [])).toBeUndefined();
  expect(moduleActionTarget(topology, ["missing"])).toBeUndefined();
  const module = topology.modules.get(first.moduleIds[0])!;
  topology.hashboards.delete(module.hashboardIds[0]);
  expect(moduleActionTarget(topology, [module.id])).toBeUndefined();
});

test("module error indicators include PSU errors without marking unrelated modules", () => {
  const { topology, telemetry } = tanksFixture(2, 1);
  const module = [...topology.modules.values()][0];
  const psuId = asComponentId("psu:test");
  module.psuIds.push(psuId);
  for (const reading of telemetry.hashboards.values()) {
    reading.health = "ok";
    reading.reportedIssueCount = 0;
  }
  const rows = buildModuleRows(topology, telemetry, [
    {
      id: "psu-error",
      code: "overtemp",
      message: "PSU is too hot",
      severity: "critical",
      owner: { kind: "module", id: module.id },
      component: { kind: "psu", id: psuId, owner: { kind: "module", id: module.id } },
    },
  ]);
  expect(rows.map((row) => row.hasErrors)).toEqual([true, false]);
  telemetry.psus.set(psuId, { componentId: psuId, health: "fault" });
  expect(buildModuleRows(topology, telemetry).map((row) => row.hasErrors)).toEqual([true, false]);
});
