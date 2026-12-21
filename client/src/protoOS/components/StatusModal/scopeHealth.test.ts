import { expect, test } from "vitest";
import { getScopeHealth } from "./scopeHealth";
import { moduleFixture } from "@/protoOS/api/adapters/mdkV2/moduleFixtures";
import { toCanonicalContainer, toErrorObservations } from "@/protoOS/api/adapters/mdkV2/normalize";
import { tanksFixture } from "@/protoOS/features/tanks/Tanks.fixtures";
import { asHashboardId, type ContainerTopology, type MinerError } from "@/protoOS/store/contract";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { seedHardware } from "@/protoOS/tests/seedMinerStore";

const storeModuleFixture = () => {
  const fixture = moduleFixture("noPsu");
  const store = useMinerStore.getState();
  store.resetDeviceData();
  seedHardware(fixture.hardware);
  store.telemetry.mergeTelemetry(fixture.telemetry);
  return useMinerStore.getState();
};

test("scopes faults by module ownership, counts components once, and includes PSU-only faults", () => {
  const { hardware, telemetry } = moduleFixture();
  const modules = [...hardware.topology!.modules.values()];
  const psu = hardware.psus.get(modules[0].psuIds[0])!;
  const board = hardware.hashboards.get(modules[1].hashboardIds[0])!;
  const errors: MinerError[] = [psu.ref, psu.ref, board.ref].map((component, index) => ({
    id: String(index),
    code: "fault",
    message: `Fault ${index}`,
    severity: "critical",
    component,
    owner: component.owner,
  }));
  const result = getScopeHealth({ kind: "module", id: modules[0].id }, hardware, telemetry, errors)!;
  expect(result.errors.map((error) => error.message)).toEqual(["Fault 0", "Fault 1"]);
  expect(result.affectedComponents).toBe(1);
  expect(result.subtitle).toBe("1 component affected · 2 reported issues");
  expect(result.moduleStatuses.get(modules[0].id)).toBe("attention");
  expect(result.title).toBe("Needs attention");
});

test("informational reports do not require attention at any level", () => {
  const { topology, hardware, telemetry } = tanksFixture(1, 1);
  const [module] = topology.modules.values();
  const component = hardware.hashboards.get(module.hashboardIds[0])!.ref;
  const info: MinerError = {
    id: "info",
    code: "info",
    message: "Ready",
    component,
    owner: component.owner,
    severity: "info",
  };
  for (const scope of [
    { kind: "container" },
    { kind: "tank", id: module.tankId! },
    { kind: "module", id: module.id },
  ] as const) {
    expect(getScopeHealth(scope, hardware, telemetry, [info])).toMatchObject({
      title: "All components operational",
      errors: [],
      affectedComponents: 0,
      needsAttention: false,
    });
  }
});

test("tank scope excludes another tank even when module and board slots match", () => {
  const { hardware, telemetry, topology } = tanksFixture(2, 2);
  const tanks = [...topology.tanks.values()];
  const refs = tanks.map(
    (tank) => hardware.hashboards.get(topology.modules.get(tank.moduleIds[0])!.hashboardIds[0])!.ref,
  );
  const errors: MinerError[] = refs.map((component, index) => ({
    id: String(index),
    code: "fault",
    message: `Tank ${index + 1} fault`,
    severity: "critical",
    component,
    owner: component.owner,
  }));
  expect(
    getScopeHealth({ kind: "tank", id: tanks[1].id }, hardware, telemetry, errors)!.errors.map((e) => e.message),
  ).toEqual(["Tank 2 fault"]);
});

test("a tank keeps the controller fault when a position is missing or confirmed empty", () => {
  const board = { serial: "HB1", location: { hashboardPosition: 1 }, health: { errors: [{ stack: 2 }] } };
  const read = (emptyPositions: number[]) => {
    const slots = [
      { occupied: true, hashboard: board },
      ...emptyPositions.map((hashboardPosition) => ({ occupied: false, configuredLocation: { hashboardPosition } })),
    ];
    const wire = { containerMap: { tanks: [{ id: 1, modules: [{ id: 1, slots }] }] } };
    const { hardware, telemetry } = toCanonicalContainer(wire, {}, {}, "ct1", NaN);
    const [tank] = [...(hardware.topology as ContainerTopology).tanks.values()];
    const { reports } = toErrorObservations(wire, "ct1");
    return getScopeHealth({ kind: "tank", id: tank.id }, hardware, telemetry, reports)!;
  };
  const partial = read([2]);
  expect(partial.title).toBe("Needs attention");
  expect(partial.affectedModules).toBe(1);
  expect(partial.errors).toHaveLength(1);
  expect(partial.subtitle).toContain("Some hashboard positions are unknown.");
  expect(partial.subtitle).not.toContain("readings are unavailable");
  const complete = read([2, 3]);
  expect(complete.errors).toEqual(partial.errors);
  expect(complete.subtitle).not.toContain("positions are unknown");
});

test("reports health-only faults and unknown readings without manufacturing active errors", () => {
  const { hardware, telemetry } = moduleFixture();
  const topology = hardware.topology as ContainerTopology;
  const module = [...topology.modules.values()][0];
  const board = telemetry.hashboards.get(module.hashboardIds[0])!;
  board.health = "fault";
  let result = getScopeHealth({ kind: "module", id: module.id }, hardware, telemetry, [])!;
  expect(result.errors).toEqual([]);
  expect(result.subtitle).toBe("1 component affected");
  expect(result.observations.some((item) => item.message === "Fault reported; details unavailable")).toBe(true);
  expect(result.affectedComponents).toBe(1);
  board.health = "ok";
  telemetry.psus.delete(module.psuIds[0]);
  result = getScopeHealth({ kind: "module", id: module.id }, hardware, telemetry, [])!;
  expect(result.title).toBe("Status unknown");
  expect(result.observations.some((item) => item.component.id === module.psuIds[0])).toBe(true);
});

test("marks module, tank, and container health unknown when a module has no PSU", () => {
  const { hardware, telemetry } = storeModuleFixture();
  const topology = hardware.topology as ContainerTopology;
  const tank = [...topology.tanks.values()][0];
  const module = topology.modules.get(tank.moduleIds[0])!;

  expect(module.psuIds).toEqual([]);
  for (const scope of [
    { kind: "module", id: module.id },
    { kind: "tank", id: tank.id },
    { kind: "container" },
  ] as const) {
    expect(getScopeHealth(scope, hardware, telemetry, [])!.title).toBe("Status unknown");
  }
});

test.each(["fault", "offline"] as const)("does not let a missing PSU suppress %s hashboard health", (health) => {
  const initial = storeModuleFixture();
  const topology = initial.hardware.topology as ContainerTopology;
  const tank = [...topology.tanks.values()][0];
  const module = topology.modules.get(tank.moduleIds[0])!;
  useMinerStore.setState((state) => {
    Object.assign(state.telemetry.hashboards.get(module.hashboardIds[0])!, {
      health,
      disconnected: health === "offline",
    });
  });
  const { hardware, telemetry } = useMinerStore.getState();

  for (const scope of [
    { kind: "module", id: module.id },
    { kind: "tank", id: tank.id },
    { kind: "container" },
  ] as const) {
    const result = getScopeHealth(scope, hardware, telemetry, [])!;
    expect(result.title).toBe("Needs attention");
    expect(result.moduleStatuses.get(module.id)).toBe("attention");
  }
});

test("requires offline readings for every mapped board and checks for omitted positions", () => {
  const { hardware, telemetry, topology } = tanksFixture(1, 1);
  const module = [...topology.modules.values()][0];
  const [board, ...removed] = module.hashboardIds;
  Object.assign(telemetry.hashboards.get(board)!, { disconnected: true, health: "offline", miningStatus: "unknown" });
  for (const id of removed) {
    topology.hashboards.delete(id);
    telemetry.hashboards.delete(id);
  }
  module.hashboardIds = [board];
  module.unmappedHashboardSlots = [2];
  const scope = { kind: "module" as const, id: module.id };
  const getStatus = () => getScopeHealth(scope, hardware, telemetry, [])!.moduleStatuses.get(module.id);

  expect(getStatus()).toBe("unknown");
  module.unmappedHashboardSlots = [2, 3];
  expect(getStatus()).toBe("offline");
  telemetry.hashboards.get(board)!.faultSeverity = "critical";
  expect(getStatus()).toBe("attention");
});

test("does not treat a disconnected PSU as a module outage while boards are hashing", () => {
  const { hardware, telemetry, topology } = tanksFixture(1, 1);
  const module = [...topology.modules.values()][0];
  const psu = module.psuIds[0];
  telemetry.psus.get(psu)!.health = "offline";

  const result = getScopeHealth({ kind: "module", id: module.id }, hardware, telemetry, [])!;
  expect(result.moduleStatuses.get(module.id)).toBe("attention");
  expect(result.observations).toEqual([
    { component: hardware.psus.get(psu)!.ref, message: "Offline", status: "offline" },
  ]);
  expect(result).toMatchObject({ title: "Needs attention", affectedComponents: 1, affectedModules: 1 });
});

test.each([
  ["stopped", false, "Sleeping"],
  ["unknown", true, "Isolated"],
  ["unknown", false, "Status unknown"],
  [undefined, false, "Status unknown"],
] as const)("does not flag an offline PSU with %s board telemetry (isolated: %s)", (miningStatus, isolated, title) => {
  const { hardware, telemetry, topology } = tanksFixture(1, 1);
  const module = [...topology.modules.values()][0];
  const psu = module.psuIds[0];
  telemetry.psus.get(psu)!.health = "offline";
  for (const id of module.hashboardIds) {
    if (miningStatus) Object.assign(telemetry.hashboards.get(id)!, { miningStatus, isolated });
    else telemetry.hashboards.delete(id);
  }

  const result = getScopeHealth({ kind: "module", id: module.id }, hardware, telemetry, [])!;
  expect(result).toMatchObject({ title, needsAttention: false, affectedComponents: 0, affectedModules: 0 });
  expect(result.observations.some(({ component }) => component.id === psu)).toBe(false);
});

test("keeps a reported PSU fault visible while the module sleeps", () => {
  const { hardware, telemetry, topology } = tanksFixture(1, 1);
  const module = [...topology.modules.values()][0];
  const psu = module.psuIds[0];
  const component = hardware.psus.get(psu)!.ref;
  telemetry.psus.get(psu)!.health = "offline";
  for (const id of module.hashboardIds) telemetry.hashboards.get(id)!.miningStatus = "stopped";
  const error: MinerError = {
    id: "psu",
    code: "psu",
    message: "PSU fault",
    severity: "critical",
    owner: component.owner,
    component,
  };

  const result = getScopeHealth({ kind: "module", id: module.id }, hardware, telemetry, [error])!;
  expect(result).toMatchObject({
    title: "Needs attention",
    affectedComponents: 1,
    affectedModules: 1,
    errors: [error],
  });
  expect(result.observations).toEqual([]);
});

test("does not tag another module's sleeping boards when a single board is offline", () => {
  const { hardware, telemetry, topology } = tanksFixture(1, 2);
  const [hashing, sleeping] = [...topology.modules.values()];
  const board = hashing.hashboardIds[0];
  Object.assign(telemetry.hashboards.get(board)!, { disconnected: true, health: "offline", miningStatus: "unknown" });
  telemetry.hashboards.get(board)!.reportedIssueCount = null;
  for (const id of sleeping.hashboardIds) telemetry.hashboards.get(id)!.miningStatus = "stopped";

  const result = getScopeHealth({ kind: "container" }, hardware, telemetry, [])!;
  expect(result.subtitle).not.toContain("unavailable");
  expect([...result.moduleStatuses.values()]).toEqual(["attention", "sleeping"]);
  expect(result.observations).toEqual([
    { component: hardware.hashboards.get(board)!.ref, message: "Offline", status: "offline" },
  ]);
  expect(result.affectedModules).toBe(1);
});

test.each(["fault", "degraded"] as const)("isolating a board does not hide its %s health", (health) => {
  const { hardware, telemetry } = moduleFixture();
  const module = [...hardware.topology!.modules.values()][0];
  Object.assign(telemetry.hashboards.get(module.hashboardIds[0])!, { health, isolated: true });
  const result = getScopeHealth({ kind: "module", id: module.id }, hardware, telemetry, [])!;
  expect(result.affectedComponents).toBe(1);
  expect(result.observations[0].component.id).toBe(module.hashboardIds[0]);
  expect(result.title).toBe("Needs attention");
});

test.each([false, true])(
  "explains mixed activity even without health data from the mining boards (isolated: %s)",
  (isolated) => {
    const { hardware, telemetry } = moduleFixture();
    const [module] = hardware.topology!.modules.values();
    const [stopped, ...mining] = module.hashboardIds;
    Object.assign(telemetry.hashboards.get(stopped)!, { isolated, miningStatus: isolated ? "unknown" : "stopped" });
    for (const id of mining) telemetry.hashboards.get(id)!.reportedIssueCount = null;
    const summary = getScopeHealth({ kind: "module", id: module.id }, hardware, telemetry, [])!;
    expect(summary.title).toBe("Needs attention");
    expect(summary.observations).toContainEqual({
      component: hardware.hashboards.get(stopped)!.ref,
      message: isolated ? "Isolated" : "Sleeping",
      status: "attention",
    });
    expect(summary.subtitle).toContain("1 component affected");
  },
);

test("does not flag sleeping boards during startup when board activity is unknown", () => {
  const { hardware, telemetry } = moduleFixture();
  const [starting, sleeping] = hardware.topology!.modules.values();
  const [mining, stopped, missing] = starting.hashboardIds;
  for (const id of [stopped, ...sleeping.hashboardIds]) telemetry.hashboards.get(id)!.miningStatus = "stopped";
  telemetry.hashboards.delete(missing);
  const summary = getScopeHealth({ kind: "container" }, hardware, telemetry, [])!;
  expect(summary.moduleStatuses.get(sleeping.id)).toBe("sleeping");
  expect(summary.observations.map((row) => row.message)).not.toContain("Sleeping");
  expect(summary.affectedComponents).toBe(0);
  expect(summary.subtitle).toBe("1 module affected");
  telemetry.hashboards.set(missing, { ...telemetry.hashboards.get(mining)!, hashboardId: missing });
  expect(getScopeHealth({ kind: "container" }, hardware, telemetry, [])!.affectedComponents).toBe(4);
});

test("distinguishes an absent board reading from a known mining state without health data", () => {
  const { hardware, telemetry } = moduleFixture();
  const [module] = hardware.topology!.modules.values();
  const [mining, stopped, missing] = module.hashboardIds;
  telemetry.hashboards.get(mining)!.reportedIssueCount = null;
  telemetry.hashboards.get(stopped)!.miningStatus = "stopped";
  telemetry.hashboards.delete(missing);
  const summary = getScopeHealth({ kind: "module", id: module.id }, hardware, telemetry, [])!;
  expect(summary.title).toBe("Needs attention");
  expect(summary.subtitle).toBe("1 module affected");
  expect(summary.observations.map((row) => row.message)).not.toContain("Sleeping");
});

test("explains a partially sleeping module with a component drill-down", () => {
  const { hardware, telemetry } = moduleFixture();
  const module = [...hardware.topology!.modules.values()][0];
  telemetry.hashboards.get(module.hashboardIds[0])!.miningStatus = "stopped";
  const result = getScopeHealth({ kind: "module", id: module.id }, hardware, telemetry, [])!;
  expect(result.affectedComponents).toBe(1);
  expect(result.observations).toContainEqual({
    component: hardware.hashboards.get(module.hashboardIds[0])!.ref,
    message: "Sleeping",
    status: "attention",
  });
});

test.each([
  { miningStatus: "stopped", isolated: false, title: "Sleeping" },
  { miningStatus: "curtailed", isolated: false, title: "Sleeping" },
  { miningStatus: "mining", isolated: true, title: "Isolated" },
] as const)("explains wholly $title modules in a partially operational scope", ({ miningStatus, isolated, title }) => {
  const { hardware, telemetry, topology } = tanksFixture(2, 2);
  const [tank, otherTank] = [...topology.tanks.values()];
  const module = topology.modules.get(tank.moduleIds[1])!;
  for (const id of module.hashboardIds) Object.assign(telemetry.hashboards.get(id)!, { miningStatus, isolated });

  for (const scope of [{ kind: "tank", id: tank.id }, { kind: "container" }] as const) {
    const result = getScopeHealth(scope, hardware, telemetry, [])!;
    expect(result.title).toBe("Needs attention");
    expect(result.affectedComponents).toBe(3);
    expect(result.affectedModules).toBe(1);
    expect(result.errors).toEqual([]);
    expect(result.observations).toEqual(
      module.hashboardIds.map((id) => ({
        component: hardware.hashboards.get(id)!.ref,
        message: title,
        status: "attention",
      })),
    );
  }
  expect(getScopeHealth({ kind: "module", id: module.id }, hardware, telemetry, [])!.title).toBe(title);
  expect(getScopeHealth({ kind: "tank", id: otherTank.id }, hardware, telemetry, [])!.title).toBe(
    "All components operational",
  );

  for (const reading of telemetry.hashboards.values()) Object.assign(reading, { miningStatus, isolated });
  for (const scope of [{ kind: "tank", id: tank.id }, { kind: "container" }] as const) {
    const result = getScopeHealth(scope, hardware, telemetry, [])!;
    expect(result.title).toBe(title);
    expect(result.affectedComponents).toBe(0);
    expect(result.observations).toEqual([]);
  }
});

test("does not call a mixture of sleeping and isolated modules operational", () => {
  const { hardware, telemetry } = moduleFixture();
  const modules = [...hardware.topology!.modules.values()];
  for (const reading of telemetry.hashboards.values()) reading.miningStatus = "stopped";
  for (const id of modules[0].hashboardIds)
    Object.assign(telemetry.hashboards.get(id)!, { miningStatus: "unknown", isolated: true });
  const result = getScopeHealth({ kind: "container" }, hardware, telemetry, [])!;
  expect(result.title).toBe("Needs attention");
  expect(result.affectedComponents).toBe(telemetry.hashboards.size);
  expect(result.affectedModules).toBe(modules.length);
});

test.each(["unknown", "offline"] as const)("keeps partial-module observations when another module is %s", (health) => {
  const { hardware, telemetry } = moduleFixture();
  const [partial, unavailable] = [...hardware.topology!.modules.values()];
  telemetry.hashboards.get(partial.hashboardIds[0])!.miningStatus = "stopped";
  for (const id of unavailable.hashboardIds)
    Object.assign(telemetry.hashboards.get(id)!, { health, miningStatus: "unknown" });
  const result = getScopeHealth({ kind: "container" }, hardware, telemetry, [])!;
  expect(result.title).toBe("Needs attention");
  expect(result.observations).toContainEqual({
    component: hardware.hashboards.get(partial.hashboardIds[0])!.ref,
    message: "Sleeping",
    status: "attention",
  });
});

const withUnlocatedBoard = () => {
  const fixture = tanksFixture(1, 1);
  const id = asHashboardId("unlocated");
  fixture.topology.hashboards.set(id, { id, identity: { kind: "serial", value: "unlocated" }, asicIds: [] });
  fixture.telemetry.hashboards.set(id, {
    hashboardId: id,
    health: "ok",
    miningStatus: "mining",
    healthObservedAt: Date.now(),
  });
  return { ...fixture, id };
};

test("keeps the affected count for an unlocated board with a detailed report", () => {
  const { hardware, telemetry, topology, id } = withUnlocatedBoard();
  const owner = { kind: "container", id: topology.containerId } as const;
  telemetry.hashboards.get(id)!.health = "fault";
  const fault: MinerError = {
    id: "fault",
    code: "fault",
    message: "Board fault",
    component: { kind: "hashboard", id, owner },
    owner,
    severity: "critical",
  };
  const summary = getScopeHealth({ kind: "container" }, hardware, telemetry, [fault])!;
  expect(summary.subtitle).toBe("1 component affected · 1 reported issue");
  expect(summary.observations).toEqual([]);
});

test("includes missing readings for a board without a location when another board has a fault", () => {
  const { hardware, telemetry, topology, id } = withUnlocatedBoard();
  telemetry.hashboards.delete(id);
  const [module] = topology.modules.values();
  telemetry.hashboards.get(module.hashboardIds[0])!.health = "fault";
  const summary = getScopeHealth({ kind: "container" }, hardware, telemetry, [])!;
  expect(summary.title).toBe("Needs attention");
  expect(summary.subtitle).toBe("1 component affected across 1 module");
  expect(summary.observations).toContainEqual({
    component: { kind: "hashboard", id, owner: { kind: "container", id: topology.containerId } },
    message: "Readings unavailable",
    status: "unknown",
  });
});

test.each(["missing", "expired", "future"] as const)(
  "marks %s unlocated health unknown beside healthy modules",
  (age) => {
    const { hardware, telemetry, topology, id } = withUnlocatedBoard();
    const now = Date.now();
    telemetry.hashboards.get(id)!.healthObservedAt =
      age === "missing" ? undefined : now + (age === "expired" ? -120_000 : 60_000);
    const result = getScopeHealth({ kind: "container" }, hardware, telemetry, [], now)!;
    expect(result.title).toBe("Status unknown");
    expect(result.observations).toContainEqual({
      component: {
        kind: "hashboard",
        id,
        owner: { kind: "container", id: topology.containerId },
      },
      message: "Readings unavailable",
      status: "unknown",
    });
    expect(result.affectedModules).toBe(0);
  },
);

test.each([true, false])(
  "includes unlocated boards in mixed mining states (physical sleeping: %s)",
  (physicalSleeping) => {
    const { hardware, telemetry, topology, id } = withUnlocatedBoard();
    for (const [boardId, reading] of telemetry.hashboards) {
      reading.miningStatus = (boardId === id ? !physicalSleeping : physicalSleeping) ? "stopped" : "mining";
    }
    const result = getScopeHealth({ kind: "container" }, hardware, telemetry, [])!;
    expect(result.title).toBe("Needs attention");
    expect(result.affectedModules).toBe(physicalSleeping ? 1 : 0);
    expect(result.affectedComponents).toBe(physicalSleeping ? 3 : 1);
    const module = [...topology.modules.values()][0];
    expect(getScopeHealth({ kind: "module", id: module.id }, hardware, telemetry, [])!.title).toBe(
      physicalSleeping ? "Sleeping" : "All components operational",
    );
  },
);

test("derives status from unlocated boards when no physical modules exist", () => {
  const { hardware, telemetry, topology, id } = withUnlocatedBoard();
  topology.modules.clear();
  topology.tanks.clear();
  for (const boardId of topology.hashboards.keys()) if (boardId !== id) topology.hashboards.delete(boardId);
  const result = getScopeHealth({ kind: "container" }, hardware, telemetry, [])!;
  expect(result.title).toBe("All components operational");
  expect(result.affectedModules).toBe(0);
});
