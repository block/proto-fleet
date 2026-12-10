// @vitest-environment node
import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { buildContainerOverview } from "./buildContainerOverview";
import type { ContainerOverviewData } from "./hooks/useContainerOverview";
import { ContainerSchema } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import {
  EntityKind,
  EntityRefSchema,
  InventoryItemSchema,
  ModuleHashboardsSchema,
  ModuleIssuesSchema,
} from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";

function fixture(): ContainerOverviewData {
  return {
    container: create(ContainerSchema, { id: 7n, hashrateHs: 2e15, powerW: 30000, efficiencyJh: 15e-12 }),
    tanks: [
      create(InventoryItemSchema, {
        ref: { kind: EntityKind.TANK, id: 81n },
        position: 1,
        assetCount: 2n,
        powerKw: 24,
        minTemperatureC: 60,
        maxTemperatureC: 70,
      }),
    ],
    modules: [2, 1].map((position) =>
      create(InventoryItemSchema, {
        ref: { kind: EntityKind.MODULE, id: BigInt(100 + position) },
        name: `Module ${position}`,
        position,
        state: position === 1 ? "active" : "error",
        ancestors: [
          { kind: EntityKind.CONTAINER, id: 7n },
          { kind: EntityKind.TANK, id: 81n },
        ],
      }),
    ),
  };
}

describe("collected container presentation", () => {
  it.each([
    [[], "0 modules"],
    [["active"], "1 module hashing"],
    [["offline"], "0/1 module hashing"],
    [["inactive", "inactive"], "0/2 modules hashing"],
    [["unknown"], "1 module · readings incomplete"],
  ] as const)("formats module states %j as %s", (moduleStates, expected) => {
    const data = fixture();
    data.tanks[0].assetCount = BigInt(moduleStates.length);
    data.modules = moduleStates.map((state, index) => ({ ...data.modules[index], state }));
    expect(buildContainerOverview(data, "C").tanks[0].moduleSummary).toBe(expected);
  });

  it("uses saved efficiency and never reconstructs an unavailable value", () => {
    const data = fixture();
    data.container.efficiencyJh = 10e-12;
    expect(buildContainerOverview(data, "C").kpis[2].value).toBe("10.0 J/TH");
    data.container.efficiencyJh = undefined;
    expect(buildContainerOverview(data, "C").kpis[2].value).toBe("—");
  });

  it("uses shared PH/s formatting and keeps container power separate from equipment power", () => {
    const view = buildContainerOverview(fixture(), "C");
    expect(view.kpis.map((kpi) => kpi.value)).toEqual(["2.00 PH/s", "30.0 kW", "15.0 J/TH", "1/2"]);
    expect(view.tanks[0].moduleSummary).toBe("1/2 modules hashing · 1 module needs attention");
    expect(view.tanks[0].stats).toEqual(["60.0 °C – 70.0 °C", "24.0 kW"]);
    expect(view.tanks[0].on).toBeUndefined();
    expect(view.tanks[0].slots?.map((slot) => slot.id)).toEqual(["101", "102"]);
  });

  it("distinguishes unavailable readings from measured zero", () => {
    const data = fixture();
    data.container.efficiencyJh = undefined;
    data.container.hashrateHs = undefined;
    data.container.powerW = undefined;
    expect(
      buildContainerOverview(data, "C")
        .kpis.slice(0, 3)
        .map((kpi) => kpi.value),
    ).toEqual(["—", "—", "—"]);
    data.container.hashrateHs = 0;
    data.container.powerW = 0;
    expect(
      buildContainerOverview(data, "C")
        .kpis.slice(0, 3)
        .map((kpi) => kpi.value),
    ).toEqual(["0 TH/s", "0.0 kW", "—"]);
  });

  it.each(["stale", "refresh error"])("preserves topology but hides current readings on %s", (reason) => {
    const data = fixture();
    data.container.stale = reason === "stale";
    const view = buildContainerOverview(data, "F", reason === "refresh error");
    expect(view.kpis.every((kpi) => kpi.value === "—")).toBe(true);
    expect(view.tanks[0].slots?.every((slot) => slot.state === "unknown")).toBe(true);
    expect(view.tanks[0].stats).toEqual(["—", "—"]);
    expect(view.tanks[0].reportingSummary).toEqual([]);
  });

  it("does not claim complete health when an expected module is missing", () => {
    const data = fixture();
    data.modules.pop();
    const view = buildContainerOverview(data, "C");
    expect(view.kpis[3].value).toBe("—");
    expect(view.tanks[0].moduleSummary).toContain("readings incomplete");
  });

  it("groups by typed tank identity, not a colliding controller ID or position", () => {
    const data = fixture();
    data.modules[0].ancestors = [
      create(EntityRefSchema, { kind: EntityKind.CONTAINER, id: 81n }),
      create(EntityRefSchema, { kind: EntityKind.TANK, id: 82n }),
    ];
    expect(buildContainerOverview(data, "C").tanks[0].slots?.map((slot) => slot.id)).toEqual(["101"]);
  });

  it("drops inventory items without a typed ref instead of throwing", () => {
    const data = fixture();
    data.tanks.push(create(InventoryItemSchema, { position: 2, assetCount: 1n }));
    data.modules.push(
      create(InventoryItemSchema, {
        name: "Module 3",
        position: 3,
        state: "active",
        ancestors: [{ kind: EntityKind.TANK, id: 81n }],
      }),
    );
    const view = buildContainerOverview(data, "C");
    expect(view.tanks.map((tank) => tank.id)).toEqual(["81"]);
    expect(view.tanks[0].slots?.map((slot) => slot.id)).toEqual(["101", "102"]);
  });

  it("excludes a retired module and retains a second current module at a claimed position", () => {
    const data = fixture();
    const current = data.modules[1];
    data.modules = [
      create(InventoryItemSchema, {
        ...current,
        ref: create(EntityRefSchema, { kind: EntityKind.MODULE, id: 200n }),
        state: "retired",
      }),
      ...data.modules,
      create(InventoryItemSchema, { ...current, ref: create(EntityRefSchema, { kind: EntityKind.MODULE, id: 201n }) }),
    ];
    data.tanks[0].assetCount = 3n;
    const view = buildContainerOverview(data, "C");
    expect(view.kpis[3].value).toBe("2/3");
    expect(view.tanks[0].slots).toEqual([
      expect.objectContaining({ id: "101", row: 2, column: 1 }),
      expect.objectContaining({ id: "201", position: 1 }),
      expect.objectContaining({ id: "102", row: 1, column: 1 }),
    ]);
    expect(view.tanks[0].slots?.[1].row).toBeUndefined();
    expect(view.tanks[0].slots?.[1].column).toBeUndefined();
  });

  it("keeps the module list in step with the positioned slots", () => {
    const view = buildContainerOverview(fixture(), "C");
    expect(view.tanks[0].modules).toEqual(view.tanks[0].slots?.map((slot) => slot.state));
    expect(view.tanks[0].modules).toEqual(["healthy", "attention"]);
  });

  it("places even modules above odd modules and preserves physical gaps", () => {
    const data = fixture();
    data.tanks[0].assetCount = 16n;
    data.modules = Array.from({ length: 16 }, (_, index) => 16 - index).map((position) =>
      create(InventoryItemSchema, {
        ref: { kind: EntityKind.MODULE, id: BigInt(100 + position) },
        name: `Module ${position}`,
        position,
        state: "active",
        ancestors: [{ kind: EntityKind.TANK, id: 81n }],
      }),
    );
    const tank = buildContainerOverview(data, "C").tanks[0];
    expect(tank.cols).toBe(8);
    expect(tank.rows).toBe(2);
    expect(tank.slots?.map((slot) => slot.id)).toEqual(Array.from({ length: 16 }, (_, index) => String(101 + index)));
    const rowPositions = (row: number) =>
      tank.slots
        ?.filter((slot) => slot.row === row)
        .sort((a, b) => a.column! - b.column!)
        .map((slot) => slot.position);
    expect(rowPositions(1)).toEqual([2, 4, 6, 8, 10, 12, 14, 16]);
    expect(rowPositions(2)).toEqual([1, 3, 5, 7, 9, 11, 13, 15]);
    data.modules = data.modules.slice(0, 9);
    data.tanks[0].assetCount = 9n;
    const partialTank = buildContainerOverview(data, "C").tanks[0];
    expect(partialTank.rows).toBe(2);
    expect(partialTank.slots?.find((slot) => slot.position === 8)).toMatchObject({ row: 1, column: 4 });
    expect(partialTank.slots?.find((slot) => slot.position === 16)).toMatchObject({ row: 1, column: 8 });
  });

  it("shows unknown health and converts temperature preferences", () => {
    const data = fixture();
    data.modules[0].state = "unknown";
    const view = buildContainerOverview(data, "F");
    expect(view.kpis[3].value).toBe("—");
    expect(view.tanks[0].slots?.[1].state).toBe("unknown");
    expect(view.tanks[0].stats[0]).toBe("140.0 °F – 158.0 °F");
  });
});

it("counts a known board fault once when another board is unavailable", () => {
  const data = fixture();
  data.modules[0].state = "unknown";
  data.hashboards = {
    "102": {
      data: create(ModuleHashboardsSchema, {
        moduleId: 102n,
        slots: [
          { position: 3, occupancy: "unknown" },
          { position: 1, occupancy: "occupied", board: { state: "offline" } },
          {
            position: 2,
            occupancy: "occupied",
            board: { state: "active", issues: [{ component: "hashboard", severity: "warning" }] },
          },
        ],
      }),
    },
  };
  const tank = buildContainerOverview(data, "C").tanks[0];
  expect(tank.slots?.[1]).toMatchObject({
    state: "attention",
    severity: "warning",
    boards: ["offline", "warning", "unknown"],
  });
  expect(tank.moduleSummary).toContain("1 module needs attention");

  data.modules[0].moduleIssues = create(ModuleIssuesSchema, {
    complete: false,
    items: [{ component: "psu", severity: "fault" }],
  });
  delete data.hashboards["102"];
  expect(buildContainerOverview(data, "C").tanks[0].slots?.[1]).toMatchObject({
    state: "attention",
    severity: "critical",
    boards: ["unknown", "unknown", "unknown"],
  });
  data.container.stale = true;
  expect(buildContainerOverview(data, "C").tanks[0].slots?.[1]).toMatchObject({ state: "unknown" });
});

it.each([
  ["with", true],
  ["without", false],
])("keeps a PSU fault off the boards %s module issue evidence", (_label, hasModuleIssue) => {
  const data = fixture();
  data.modules[1].state = "error";
  if (hasModuleIssue) {
    data.modules[1].moduleIssues = create(ModuleIssuesSchema, { items: [{ component: "psu", severity: "fault" }] });
  }
  data.hashboards = {
    "101": {
      data: create(ModuleHashboardsSchema, {
        slots: [
          { position: 1, occupancy: "occupied", board: { state: "error", miningState: "MINING_STATE_MINING" } },
          {
            position: 2,
            occupancy: "occupied",
            board: {
              state: "error",
              miningState: "MINING_STATE_MINING",
              hashrailOk: false,
              issues: [{ component: "hashboard", severity: "warning" }],
            },
          },
          { position: 3, occupancy: "empty" },
        ],
      }),
    },
  };
  expect(buildContainerOverview(data, "C").tanks[0].slots?.[0]).toMatchObject({
    state: "attention",
    severity: "critical",
    boards: ["healthy", "attention", "empty"],
  });
});

it("keeps a fresh board issue when its mining state and neighboring readings are unavailable", () => {
  const data = fixture();
  data.modules[0].state = "unknown";
  data.hashboards = {
    "102": {
      data: create(ModuleHashboardsSchema, {
        slots: [
          {
            position: 1,
            occupancy: "occupied",
            board: { state: "unknown", miningState: "MINING_STATE_ERROR" },
          },
          {
            position: 2,
            occupancy: "occupied",
            board: { state: "unknown", issues: [{ component: "hashboard", severity: "fault" }] },
          },
          { position: 3, occupancy: "occupied", board: { state: "inactive", miningState: "MINING_STATE_STARTUP" } },
        ],
      }),
    },
  };
  const tank = buildContainerOverview(data, "C").tanks[0];
  expect(tank.slots?.[1]).toMatchObject({
    state: "attention",
    severity: "critical",
    boards: ["unknown", "attention", "unknown"],
  });
  expect(tank.moduleSummary).toBe("2 modules · readings incomplete · 1 module needs attention");
});

it("counts a current issue from a disconnected board while keeping the board offline", () => {
  const data = fixture();
  data.modules[0].state = "unknown";
  data.hashboards = {
    "102": {
      data: create(ModuleHashboardsSchema, {
        slots: [
          {
            position: 1,
            occupancy: "occupied",
            board: { state: "offline", issues: [{ component: "hashboard", severity: "warning" }] },
          },
        ],
      }),
    },
  };
  const tank = buildContainerOverview(data, "C").tanks[0];
  expect(tank.slots?.[1]).toMatchObject({
    state: "attention",
    severity: "warning",
    boards: ["offline", "unknown", "unknown"],
  });
  expect(tank.moduleSummary).toBe("2 modules · readings incomplete · 1 module needs attention");
});

it.each([
  ["error", "attention"],
  ["maintenance", "sleeping"],
  ["updating", "warning"],
  ["needs_mining_pool", "warning"],
  ["reboot_required", "warning"],
] as const)("uses a reported board state of %s without a raw mining state", (state, expected) => {
  const data = fixture();
  data.hashboards = {
    "101": {
      data: create(ModuleHashboardsSchema, { slots: [{ position: 1, occupancy: "occupied", board: { state } }] }),
    },
  };
  expect(buildContainerOverview(data, "C").tanks[0].slots?.[0].boards?.[0]).toBe(expected);
});

it("keeps a known PSU fault on the module when an aggregate error has no raw mining state", () => {
  const data = fixture();
  data.modules[1].moduleIssues = create(ModuleIssuesSchema, { items: [{ component: "psu", severity: "fault" }] });
  data.hashboards = {
    "101": {
      data: create(ModuleHashboardsSchema, {
        slots: [
          { position: 1, occupancy: "occupied", board: { state: "error" } },
          {
            position: 2,
            occupancy: "occupied",
            board: { state: "error", issues: [{ component: "hashboard", severity: "fault" }] },
          },
        ],
      }),
    },
  };
  expect(buildContainerOverview(data, "C").tanks[0].slots?.[0]).toMatchObject({
    state: "attention",
    severity: "critical",
    boards: ["unknown", "attention", "unknown"],
  });
});

it.each([
  ["MINING_STATE_STARTUP", "unknown", "unknown"],
  ["MINING_STATE_CONFIGURING", "unknown", "unknown"],
  ["MINING_STATE_IDLE", "sleeping", "attention"],
])("distinguishes %s from sleeping while another board hashes", (miningState, boardState, moduleState) => {
  const data = fixture();
  data.hashboards = {
    "101": {
      data: create(ModuleHashboardsSchema, {
        slots: [
          { position: 1, occupancy: "occupied", board: { state: "active", miningState: "MINING_STATE_MINING" } },
          { position: 2, occupancy: "occupied", board: { state: "inactive", miningState } },
        ],
      }),
    },
  };
  expect(buildContainerOverview(data, "C").tanks[0].slots?.[0]).toMatchObject({
    state: moduleState,
    boards: ["healthy", boardState, "unknown"],
  });
});
