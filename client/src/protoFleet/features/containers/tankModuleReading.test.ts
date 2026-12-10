// @vitest-environment node
import { describe, expect, it } from "vitest";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { tankModuleReading } from "./tankModuleReading";
import {
  type HashboardReadingSchema,
  InventoryItemSchema,
  ModuleHashboardsSchema,
  ModuleIssueSchema,
} from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";

const mining = { state: "active", miningState: "MINING_STATE_MINING" };
const idle = { state: "inactive", miningState: "MINING_STATE_IDLE" };
const ready = { state: "inactive", miningState: "MINING_STATE_READY" };
const empty = { occupancy: "empty" };
const unknown = { occupancy: "unknown" };

function occupied(board: MessageInitShape<typeof HashboardReadingSchema>) {
  return { occupancy: "occupied", board };
}

describe("Fleet tank module reading", () => {
  it.each([
    ["inactive", [occupied(mining), occupied(mining), empty], "healthy"],
    ["active", [occupied(idle), occupied(ready), empty], "sleeping"],
    ["active", [occupied(mining), unknown, empty], "unknown"],
    ["inactive", [occupied(idle), unknown, empty], "unknown"],
    ["active", [empty, empty, empty], "unknown"],
  ] as const)("uses physical slot readings over the reported %s state", (state, slots, expected) => {
    const item = create(InventoryItemSchema, { state });
    const detail = create(ModuleHashboardsSchema, {
      slots: slots.map((slot, index) => ({ ...slot, position: index + 1 })),
    });
    expect(tankModuleReading(item, detail, { stale: false, boardDetailExpected: true }).state).toBe(expected);
  });

  it.each([
    ["active", "offline"],
    ["unknown", "unknown"],
  ])("checks the freshness of the disconnected state when Fleet projects %s", (state, expected) => {
    const item = create(InventoryItemSchema, { state: "active" });
    const detail = create(ModuleHashboardsSchema, {
      slots: [
        { position: 1, ...occupied({ state, miningState: "MINING_STATE_DISCONNECTED" }) },
        { position: 2, ...empty },
        { position: 3, ...empty },
      ],
    });
    expect(tankModuleReading(item, detail, { stale: false, boardDetailExpected: true })).toMatchObject({
      state: expected,
      boards: [expected, "empty", "empty"],
    });
  });

  it("uses explicit sleep evidence for isolated boards and preserves their faults", () => {
    const item = create(InventoryItemSchema, { state: "unknown" });
    const detail = create(ModuleHashboardsSchema, {
      slots: [
        { position: 1, ...occupied({ ...idle, isolated: true }) },
        { position: 2, ...occupied({ ...ready, isolated: true }) },
        { position: 3, ...empty },
      ],
    });
    const options = { stale: false, boardDetailExpected: true };
    expect(tankModuleReading(item, detail, options)).toEqual({
      state: "sleeping",
      boards: ["sleeping", "sleeping", "empty"],
    });
    detail.slots[0].board!.issues.push(create(ModuleIssueSchema, { component: "hashboard", severity: "fault" }));
    expect(tankModuleReading(item, detail, options)).toEqual({
      state: "attention",
      severity: "critical",
      boards: ["attention", "sleeping", "empty"],
    });
  });

  it.each([
    ["error", "critical"],
    ["updating", "warning"],
    ["needs_mining_pool", "warning"],
    ["reboot_required", "warning"],
  ])("keeps reported %s at %s severity when a board reading is unavailable", (state, severity) => {
    const item = create(InventoryItemSchema, {
      state,
      moduleIssues: state === "error" ? { items: [{ component: "psu", severity: "warning" }] } : undefined,
    });
    const detail = create(ModuleHashboardsSchema, { slots: [{ position: 1, ...occupied(mining) }] });
    expect(tankModuleReading(item, detail, { stale: false, boardDetailExpected: true })).toEqual({
      state: "attention",
      severity,
      boards: ["healthy", "unknown", "unknown"],
    });
  });
});
