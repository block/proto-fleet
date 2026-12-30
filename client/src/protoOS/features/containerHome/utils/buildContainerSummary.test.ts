import { describe, expect, it } from "vitest";
import { buildIssueSummary, buildModuleGrid } from "./buildContainerSummary";
import { moduleFixture } from "@/protoOS/api/adapters/mdkV2/moduleFixtures";
import { toCanonicalContainer } from "@/protoOS/api/adapters/mdkV2/normalize";
import {
  asAsicId,
  type ComponentId,
  type ContainerId,
  type HashboardId,
  type HashboardTelemetry,
  type MinerError,
  type ModuleId,
  type PsuTelemetry,
} from "@/protoOS/store/contract";

const moduleOwner = { kind: "module" as const, id: "module:1" as ModuleId };
const boardError = (board: string, code: string, severity: MinerError["severity"]): MinerError => ({
  id: `${board}:${code}`,
  code,
  message: code,
  owner: moduleOwner,
  component: { kind: "hashboard", id: board as HashboardId, owner: moduleOwner },
  severity,
});

describe("container summary", () => {
  it("shows board-owned and chip faults on their own board tiles", () => {
    const { hardware, telemetry } = moduleFixture();
    const [module] = hardware.topology!.modules.values();
    const [first, second] = module.hashboardIds;
    const issues: MinerError[] = [
      {
        id: "board",
        code: "board",
        message: "Board warning",
        owner: { kind: "hashboard", id: first },
        severity: "warning",
      },
      {
        id: "chip",
        code: "chip",
        message: "Chip fault",
        severity: "critical",
        owner: { kind: "module", id: module.id },
        component: { kind: "asic", id: asAsicId("chip"), owner: { kind: "hashboard", id: second } },
      },
    ];
    const grid = buildModuleGrid(hardware, telemetry, issues, "")!;
    expect(grid.tanks[0].modules[0]).toMatchObject({ state: "attention", boards: ["warning", "attention", "healthy"] });
    expect(grid.tanks[0].modules[1].boards).toEqual(["healthy", "healthy", "healthy"]);
  });

  it("groups repeated issues by name and counts the affected components once", () => {
    const summary = buildIssueSummary([
      boardError("hb-1", "HASHBOARD_ERROR_CAUSE_WIRING_STALE", "warning"),
      boardError("hb-1", "HASHBOARD_ERROR_CAUSE_WIRING_STALE", "warning"),
      boardError("hb-2", "HASHBOARD_ERROR_CAUSE_WIRING_STALE", "warning"),
      boardError("hb-3", "HASHBOARD_ERROR_CAUSE_OVER_TEMPERATURE", "info"),
      {
        id: "alarm",
        code: "ac_1",
        title: "Air conditioner #1 fault",
        message: "Critical: Air conditioner #1 fault",
        owner: { kind: "container", id: "container:ct1" as ContainerId },
        severity: "critical",
      },
    ]);
    expect(summary).toEqual({
      critical: 1,
      warning: 1,
      unknown: 0,
      groups: [
        expect.objectContaining({ label: "Air conditioner #1 fault", severity: "critical", affected: "1 container" }),
        expect.objectContaining({ label: "Wiring stale", severity: "warning", affected: "2 boards" }),
      ],
    });
  });

  it("keeps PSU capitalization and uses location for other component kinds", () => {
    const fault = { code: "fault", message: "Fault", owner: moduleOwner, severity: "critical" } as const;
    const summary = buildIssueSummary(
      (["psu", "psu", "controlBoard"] as const).map((kind, index) => ({
        ...fault,
        id: String(index),
        component: { kind, id: String(index) as ComponentId, owner: moduleOwner },
      })),
    );

    expect(summary.groups.map((group) => group.affected)).toEqual(["2 PSUs", "1 location"]);
  });

  it("places odd modules above even modules and preserves gaps in each tank", () => {
    const { hardware, telemetry } = toCanonicalContainer(
      {
        containerMap: {
          tanks: [1, 3, 6].map((id) => ({
            id,
            modules: [1, 2, 3, 9, 15, 16].map((slot) => ({
              id: slot,
              slots: [{ hashboard: { serial: `HB-${id}-${slot}` } }],
            })),
          })),
        },
      },
      {},
      {},
      "ct1",
      NaN,
    );
    const grid = buildModuleGrid(hardware, telemetry, [], "/miners/ct1");
    expect(grid?.tanks.map((tank) => tank.slot)).toEqual([1, 3, 6]);
    expect(grid?.tanks[0]).toMatchObject({ columns: 8, rows: 2 });
    expect(grid?.tanks[0].modules.map((module) => ({ label: module.label, position: module.position }))).toEqual([
      { label: "01", position: { row: 1, column: 1 } },
      { label: "02", position: { row: 2, column: 1 } },
      { label: "03", position: { row: 1, column: 2 } },
      { label: "09", position: { row: 1, column: 5 } },
      { label: "15", position: { row: 1, column: 8 } },
      { label: "16", position: { row: 2, column: 8 } },
    ]);
    expect(grid?.tanks[0].modules[0].boards).toHaveLength(3);
  });

  it("does not expose isolation as an overview state", () => {
    const { hardware, telemetry } = toCanonicalContainer(
      {
        containerMap: {
          tanks: [
            {
              id: 1,
              modules: [
                {
                  id: 1,
                  slots: [1, 2, 3].map((slot) => ({
                    hashboard: { serial: `HB-${slot}`, location: { hashboardPosition: slot }, isolated: true },
                  })),
                },
              ],
            },
          ],
        },
      },
      {},
      {},
      "ct1",
      NaN,
    );
    const grid = buildModuleGrid(hardware, telemetry, [], "");
    expect(grid?.tanks[0].modules[0].state).toBe("unknown");
    expect(grid?.tanks[0].modules[0].boards).toEqual(["unknown", "unknown", "unknown"]);
    expect(grid?.counts).not.toHaveProperty("isolated");
  });

  it("keeps a sleeping tank as sleeping when another tank is mining", () => {
    const tank = (id: number) => ({
      id,
      modules: [
        {
          id: 1,
          slots: [1, 2, 3].map((slot) => ({
            hashboard: { serial: `HB-${id}-${slot}`, location: { hashboardPosition: slot } },
          })),
        },
      ],
    });
    const { hardware, telemetry } = toCanonicalContainer(
      { containerMap: { tanks: [tank(1), tank(2)] } },
      {},
      {},
      "ct1",
      NaN,
    );
    if (hardware.topology?.kind !== "container") throw new Error("container topology expected");
    // A module needs three hashboards and a PSU before its state is known.
    [...hardware.topology.modules.values()].forEach((module, index) => {
      const psu = `psu-${index}` as ComponentId;
      module.psuIds = [psu];
      telemetry.psus.set(psu, { health: "ok", observedAt: { thermalState: 0 } } as PsuTelemetry);
      for (const id of module.hashboardIds)
        telemetry.hashboards.set(id, {
          health: "ok",
          miningStatus: index === 0 ? "stopped" : "mining",
        } as HashboardTelemetry);
    });
    const grid = buildModuleGrid(hardware, telemetry, [], "/miners/ct1", 1_000);
    expect(grid?.tanks.map((row) => row.modules.map((module) => module.state))).toEqual([["sleeping"], ["healthy"]]);
    expect(grid?.counts).toMatchObject({ sleeping: 1, healthy: 1, attention: 0 });
    expect(grid?.tanks[0].modules[0].to).toMatch(/^\/miners\/ct1\/modules\/.+\/.+/);
    // A PSU sample that is too old no longer supports a healthy module.
    const stale = buildModuleGrid(hardware, telemetry, [], "/miners/ct1", 121_000);
    expect(stale?.tanks[1].modules[0].state).toBe("unknown");
  });
});

it("keeps unmapped positions blank but omitted positions unknown", () => {
  const { hardware, telemetry } = toCanonicalContainer(
    {
      containerMap: {
        tanks: [
          {
            id: 1,
            modules: [
              {
                id: 1,
                slots: [
                  {
                    occupied: true,
                    hashboard: {
                      serial: "HB1",
                      location: { hashboardPosition: 1 },
                    },
                  },
                  { occupied: false, configuredLocation: { hashboardPosition: 2 } },
                ],
              },
              {
                id: 2,
                slots: [1, 2, 3].map((hashboardPosition) => ({
                  occupied: false,
                  configuredLocation: { hashboardPosition },
                })),
              },
              { id: 3, slots: [] },
            ],
          },
        ],
      },
    },
    {},
    {},
    "ct1",
    NaN,
  );
  const grid = buildModuleGrid(hardware, telemetry, [], "");
  expect(grid?.tanks[0].modules.map((module) => module.boards)).toEqual([
    ["unknown", "empty", "unknown"],
    ["empty", "empty", "empty"],
    ["unknown", "unknown", "unknown"],
  ]);
  expect(Object.values(grid!.counts).reduce((sum, count) => sum + count, 0)).toBe(2);
});

it.each([
  ["stopped", false, "attention", "attention"],
  ["unknown", true, "attention", "offline"],
  ["mining", false, "attention", "attention"],
] as const)("shows %s boards with faults", (miningStatus, disconnected, state, boardState) => {
  const { hardware, telemetry } = toCanonicalContainer(
    {
      containerMap: {
        tanks: [
          {
            id: 1,
            modules: [
              {
                id: 1,
                slots: [1, 2, 3].map((position) => ({
                  occupied: true,
                  hashboard: {
                    serial: `HB${position}`,
                    location: { hashboardPosition: position },
                  },
                })),
              },
            ],
          },
        ],
      },
    },
    {},
    {},
    "ct1",
    NaN,
  );
  [...telemetry.hashboards.values()].forEach((board, index) => {
    board.miningStatus = miningStatus;
    board.disconnected = disconnected;
    board.faultSeverity = index === 2 ? "critical" : null;
  });
  const cell = buildModuleGrid(hardware, telemetry, [], "")?.tanks[0].modules[0];
  expect(cell?.state).toBe(state);
  expect(cell?.boards[2]).toBe(boardState);
});

it("uses board fault severity instead of overall health for board colors", () => {
  const { hardware, telemetry } = toCanonicalContainer(
    {
      containerMap: {
        tanks: [
          {
            id: 1,
            modules: [
              {
                id: 1,
                slots: [1, 2, 3].map((position) => ({
                  occupied: true,
                  hashboard: {
                    serial: `HB${position}`,
                    health: {},
                    location: { hashboardPosition: position },
                  },
                })),
              },
            ],
          },
        ],
      },
    },
    {},
    {},
    "ct1",
    NaN,
  );
  [...telemetry.hashboards.values()].forEach((board, index) => {
    board.miningStatus = "mining";
    board.health = index === 0 ? "fault" : "ok";
    board.faultSeverity = index === 1 ? "warning" : null;
  });
  expect(buildModuleGrid(hardware, telemetry, [], "")?.tanks[0].modules[0]).toMatchObject({
    state: "attention",
    boards: ["healthy", "warning", "healthy"],
    attentionSeverity: "warning",
  });
});

it("keeps a board warning on the tank tile when another board has no readings", () => {
  const { hardware, telemetry } = moduleFixture();
  const [module] = [...hardware.topology!.modules.values()];
  const [first, missing] = module.hashboardIds;
  telemetry.hashboards.delete(missing);
  const error: MinerError = {
    ...boardError(first, "High temperature", "warning"),
    component: hardware.hashboards.get(first)!.ref,
    owner: { kind: "hashboard", id: first },
  };
  const grid = buildModuleGrid(hardware, telemetry, [error], "")!;
  expect(grid.tanks[0].modules[0]).toMatchObject({
    state: "attention",
    boards: ["warning", "unknown", "healthy"],
    attentionSeverity: "warning",
  });
  expect(grid.counts.attention).toBe(1);
  expect(buildModuleGrid(hardware, telemetry, [], "")!.tanks[0].modules[0].state).toBe("unknown");
});

it("does not mark a fully accounted-for partial module unknown", () => {
  const { hardware, telemetry } = toCanonicalContainer(
    {
      containerMap: {
        tanks: [
          {
            id: 1,
            modules: [
              {
                id: 1,
                slots: [
                  { hashboard: { serial: "HB1", health: {}, location: { hashboardPosition: 1 } } },
                  { hashboard: { serial: "HB2", health: {}, location: { hashboardPosition: 2 } } },
                  { occupied: false, configuredLocation: { hashboardPosition: 3 } },
                ],
              },
            ],
          },
        ],
      },
    },
    {},
    {},
    "ct1",
    NaN,
  );
  if (hardware.topology?.kind !== "container") throw new Error("container topology expected");
  const module = [...hardware.topology.modules.values()][0];
  const psu = "psu" as ComponentId;
  module.psuIds = [psu];
  telemetry.psus.set(psu, { componentId: psu, health: "ok", observedAt: { thermalState: 0 } });
  for (const board of telemetry.hashboards.values()) board.miningStatus = "mining";
  expect(buildModuleGrid(hardware, telemetry, [], "", 1_000)?.tanks[0].modules[0]).toMatchObject({
    state: "healthy",
    boards: ["healthy", "healthy", "empty"],
  });
});

it.each([
  ["psu", "critical"],
  ["psu", "warning"],
  ["module", "critical"],
  ["module", "warning"],
] as const)("shows %s %s faults on the module without coloring healthy boards", (source, severity) => {
  const { hardware, telemetry } = moduleFixture();
  const topology = hardware.topology;
  if (topology?.kind !== "container") throw new Error("expected container");
  const module = [...topology.modules.values()][0];
  const errors: MinerError[] = [];
  if (source === "psu") {
    const states = telemetry.psus.get(module.psuIds[0])!.rawObservations!.thermalState;
    for (const state of states) state.health = severity === "critical" ? "fault" : "degraded";
  } else {
    errors.push({
      id: "module-fault",
      code: "module-fault",
      message: "Module fault",
      owner: { kind: "module", id: module.id },
      severity,
    });
  }
  const grid = buildModuleGrid(hardware, telemetry, errors, "");
  expect(grid?.tanks[0].modules.find((item) => item.id === module.id)).toMatchObject({
    state: "attention",
    attentionSeverity: severity,
    boards: ["healthy", "healthy", "healthy"],
  });
});

it("warns about an offline power supply only while its reading is current and a board needs power", () => {
  const { hardware, telemetry } = moduleFixture();
  const module = [...hardware.topology!.modules.values()][0];
  const id = module.psuIds[0];
  const now = Date.now();
  telemetry.psus.set(id, { componentId: id, health: "offline", observedAt: { thermalState: now } });
  const grid = (at: number) => buildModuleGrid(hardware, telemetry, [], "", at)!;
  const current = grid(now);
  expect(current.tanks[0].modules[0]).toMatchObject({
    state: "attention",
    attentionSeverity: "warning",
    boards: ["healthy", "healthy", "healthy"],
  });
  expect(current.counts.attention).toBe(1);
  expect(grid(now + 120_000).tanks[0].modules[0].state).toBe("unknown");

  for (const board of module.hashboardIds) telemetry.hashboards.get(board)!.miningStatus = "stopped";
  expect(grid(now).tanks[0].modules[0].state).toBe("sleeping");
});

it("counts one affected module when a disconnected board shares it with a faulty board", () => {
  const { hardware, telemetry } = moduleFixture();
  const module = [...hardware.topology!.modules.values()][0];
  const [first, second] = module.hashboardIds;
  Object.assign(telemetry.hashboards.get(first)!, { disconnected: true, miningStatus: "unknown" });
  telemetry.hashboards.get(second)!.faultSeverity = "warning";
  const grid = buildModuleGrid(hardware, telemetry, [], "");
  expect(grid?.tanks[0].modules.find((cell) => cell.id === module.id)).toMatchObject({
    state: "attention",
    attentionSeverity: "warning",
    boards: ["offline", "warning", "healthy"],
  });
  expect(grid?.counts.attention).toBe(1);
});

it("shows attention when a disconnected board has no reported slot", () => {
  const { hardware, telemetry } = moduleFixture();
  const topology = hardware.topology!;
  const module = [...topology.modules.values()][0];
  const [board] = module.hashboardIds;
  delete topology.hashboards.get(board)!.location;
  Object.assign(telemetry.hashboards.get(board)!, { disconnected: true, miningStatus: "unknown" });

  const grid = buildModuleGrid(hardware, telemetry, [], "");
  expect(grid?.tanks[0].modules[0]).toMatchObject({
    state: "attention",
    attentionSeverity: "warning",
    boards: ["unknown", "healthy", "healthy"],
  });
  expect(grid?.counts.attention).toBe(1);
});

it.each([0, 1])("counts mixed mining and sleeping when board index %i has no position", (unpositioned) => {
  const { hardware, telemetry } = moduleFixture();
  const topology = hardware.topology!;
  const module = [...topology.modules.values()][0];
  const [hashing, ...sleeping] = module.hashboardIds;
  for (const id of sleeping) telemetry.hashboards.get(id)!.miningStatus = "stopped";
  const board = module.hashboardIds[unpositioned];
  delete topology.hashboards.get(board)!.location;

  const grid = buildModuleGrid(hardware, telemetry, [], "");
  expect(grid?.tanks[0].modules[0]).toMatchObject({
    state: "attention",
    attentionSeverity: "warning",
    boards: board === hashing ? ["unknown", "sleeping", "sleeping"] : ["healthy", "unknown", "sleeping"],
  });
  expect(grid?.counts.attention).toBe(1);
});

it.each(["known", "unknown"])("counts mixed isolation with a %s board position", (position) => {
  const { hardware, telemetry } = moduleFixture();
  const topology = hardware.topology!;
  const module = [...topology.modules.values()][0];
  const [board] = module.hashboardIds;
  if (position === "unknown") delete topology.hashboards.get(board)!.location;
  Object.assign(telemetry.hashboards.get(board)!, { isolated: true, miningStatus: "unknown" });

  const grid = buildModuleGrid(hardware, telemetry, [], "");
  expect(grid?.tanks[0].modules[0]).toMatchObject({
    state: "attention",
    attentionSeverity: "warning",
    boards: ["unknown", "healthy", "healthy"],
  });
  expect(grid?.counts.attention).toBe(1);
});

it("uses current board connection evidence to distinguish a board outage from a module outage", () => {
  const { hardware, telemetry } = moduleFixture();
  const module = [...hardware.topology!.modules.values()][0];
  const [first, second, third] = module.hashboardIds;
  const cell = () => buildModuleGrid(hardware, telemetry, [], "")?.tanks[0].modules[0];
  Object.assign(telemetry.hashboards.get(first)!, {
    disconnected: true,
    miningStatus: "unknown",
    health: "fault",
    faultSeverity: null,
  });
  expect(cell()).toMatchObject({
    state: "attention",
    attentionSeverity: "warning",
    boards: ["offline", "healthy", "healthy"],
  });
  Object.assign(telemetry.hashboards.get(second)!, { disconnected: true, miningStatus: "unknown" });
  Object.assign(telemetry.hashboards.get(third)!, { disconnected: true, miningStatus: "unknown" });
  expect(cell()).toMatchObject({ state: "offline", boards: ["offline", "offline", "offline"] });
  telemetry.hashboards.delete(third);
  expect(cell()).toMatchObject({ state: "unknown", boards: ["offline", "offline", "unknown"] });
});

it("shows a reported board fault in its slot when the board reading is missing", () => {
  const { hardware, telemetry } = moduleFixture();
  const module = [...hardware.topology!.modules.values()][0];
  const board = module.hashboardIds[1];
  telemetry.hashboards.delete(board);
  const issue = boardError(board, "BOARD_FAULT", "critical");
  issue.owner = { kind: "module", id: module.id };
  const grid = buildModuleGrid(hardware, telemetry, [issue], "");
  expect(grid?.tanks[0].modules[0]).toMatchObject({ state: "attention", boards: ["healthy", "attention", "healthy"] });
});
