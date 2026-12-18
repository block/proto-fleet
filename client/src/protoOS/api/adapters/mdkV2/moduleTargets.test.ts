import { expect, test } from "vitest";
import type { V2Slot } from "./generated/generatedApi";
import { toCanonicalContainer } from "./normalize";
import { moduleActionTarget } from "@/protoOS/features/modules/moduleActions";
import { modulePoolTarget } from "@/protoOS/features/poolAssignment/targets";

const topologyFor = (slots: V2Slot[][]) => {
  const modules = slots.map((slots, index) => ({ id: index + 1, slots }));
  const { hardware } = toCanonicalContainer({ containerMap: { tanks: [{ id: 1, modules }] } }, {}, {}, "ct1", NaN);
  const { topology } = hardware;
  if (topology?.kind !== "container") throw new Error("Expected CT1 topology");
  return topology;
};

const board = (macAddress: string, hashboardPosition: number | string = 1, serial?: string): V2Slot => ({
  occupied: true,
  hashboard: { macAddress, serial, location: { hashboardPosition: hashboardPosition as number } },
});

test("whole-module commands accept positions reported as strings or numbers", () => {
  const topology = topologyFor([[board("a", "1"), board("b", 2), board("c", "3")]]);
  const [id] = topology.modules.keys();
  expect(moduleActionTarget(topology, [id])?.identifiers).toEqual(["a", "b", "c"]);
  expect(modulePoolTarget(topology, [id])?.macs).toEqual(["a", "b", "c"]);
});

test("whole-module commands reject duplicate positions reported as a number and a string", () => {
  const topology = topologyFor([[board("a", 1), board("b", "1")]]);
  const [id] = topology.modules.keys();
  expect(moduleActionTarget(topology, [id])).toBeUndefined();
  expect(modulePoolTarget(topology, [id])).toBeUndefined();
});

test.each([undefined, "", "unknown", "0", "4", "1.5", true])(
  "whole-module commands reject an invalid reported position (%j) even with a configured position",
  (position) => {
    const topology = topologyFor([
      [
        {
          occupied: true,
          configuredLocation: { hashboardPosition: 1 },
          hashboard: { macAddress: "a", location: { hashboardPosition: position as number | undefined } },
        },
      ],
    ]);
    const [id] = topology.modules.keys();
    expect(moduleActionTarget(topology, [id])).toBeUndefined();
    expect(modulePoolTarget(topology, [id])).toBeUndefined();
  },
);

test("a repeated serial only blocks boards that rely on that serial for commands", () => {
  const macs = ["aa:bb:cc:00:00:01", "aa:bb:cc:00:00:02"];
  const topology = topologyFor([
    [board(macs[0], 1, "UNKNOWN")],
    [board(macs[1], 1, "UNKNOWN")],
    [board("", 1, "UNKNOWN")],
    [board("", 1, " unique ")],
    [board("", 1, macs[0])],
  ]);
  const [first, second, ambiguous, unique, macAlias] = topology.modules.keys();
  expect(moduleActionTarget(topology, [first, second])?.identifiers).toEqual(macs);
  expect(modulePoolTarget(topology, [first, second])?.macs).toEqual(macs);
  expect(moduleActionTarget(topology, [ambiguous])).toBeUndefined();
  expect(moduleActionTarget(topology, [unique])?.identifiers).toEqual(["unique"]);
  expect(moduleActionTarget(topology, [macAlias])).toBeUndefined();
});

test("whole-module commands require an unambiguous map for every selected module", () => {
  const slots: V2Slot[][] = [
    [board("a"), { occupied: false }],
    [board("b"), { occupied: true }],
    [board("c"), board("", 2)],
    [board("d"), board("aa:bb:cc:dd:ee:ff", 2)],
    [board("e"), board("AA:BB:CC:DD:EE:FF", 2)],
    [board("f"), board("g")],
    ["h", "i"].map((moduleId, index) => ({
      hashboard: { moduleId, macAddress: moduleId, location: { hashboardPosition: index + 1 } },
    })),
    [{ hashboard: { moduleId: "i", macAddress: "k", location: { hashboardPosition: 1 } } }],
    [
      {
        hashboard: {
          macAddress: "j",
          location: { hashboardPosition: 1, wiringReasons: ["psu_group_location_conflict"] },
        },
      },
    ],
    [board("one"), board("two", 2), { occupied: true, hashboard: { macAddress: "unplaced" } }],
  ];
  const topology = topologyFor(slots);
  const [valid, ...invalid] = topology.modules.keys();
  expect(invalid).toHaveLength(slots.length - 1);
  expect(moduleActionTarget(topology, [valid])?.identifiers).toEqual(["a"]);
  expect(modulePoolTarget(topology, [valid])?.macs).toEqual(["a"]);
  for (const id of invalid) {
    expect(moduleActionTarget(topology, [valid, id])).toBeUndefined();
    expect(modulePoolTarget(topology, [valid, id])).toBeUndefined();
  }
});
