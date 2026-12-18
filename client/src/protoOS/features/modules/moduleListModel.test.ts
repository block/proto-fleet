import { describe, expect, test } from "vitest";

import { buildModuleRows, compareModuleRows } from "./moduleListModel";
import { tanksFixture } from "@/protoOS/features/tanks/Tanks.fixtures";
import { asEntityKey, type MinerError } from "@/protoOS/store/contract";
import useMinerStore from "@/protoOS/store/useMinerStore";

describe("module inventory", () => {
  test("updates PSU attention from retained telemetry when the clock recovers", () => {
    const { topology, telemetry } = tanksFixture(1, 1);
    const module = [...topology.modules.values()][0];
    const now = 200_000;
    telemetry.psus.get(module.psuIds[0])!.rawObservations = {
      electrical: [],
      temperatures: [],
      thermalState: [{ frameAt: now, observedAt: now, health: "degraded" }],
    };
    useMinerStore.getState().resetDeviceData();
    try {
      const store = () => useMinerStore.getState().telemetry;
      store().mergeTelemetry(telemetry);
      const hasErrors = (at: number) => buildModuleRows(topology, store(), [], at)[0].hasErrors;
      store().refreshPsuReadings(now);
      expect(hasErrors(now)).toBe(true);
      store().refreshPsuReadings(NaN);
      expect(hasErrors(NaN)).toBe(false);
      store().refreshPsuReadings(now + 1_000);
      expect(hasErrors(now + 1_000)).toBe(true);
      store().refreshPsuReadings(now + 120_000);
      expect(hasErrors(now + 120_000)).toBe(false);
    } finally {
      useMinerStore.getState().resetDeviceData();
    }
  });

  test("retains known faults and issues when a board position is missing", () => {
    const { topology, telemetry } = tanksFixture(1, 1);
    const module = [...topology.modules.values()][0];
    const boardId = module.hashboardIds[0];
    topology.hashboards.get(boardId)!.location = undefined;
    telemetry.hashboards.get(boardId)!.health = "fault";
    telemetry.hashboards.get(boardId)!.reportedIssueCount = 4;

    expect(buildModuleRows(topology, telemetry)[0]).toMatchObject({
      status: "attention",
      hasErrors: true,
      issues: "present",
      issueCount: 4,
      issuesComplete: false,
    });
  });

  test("uses actual tank positions for names and sorts numerically across tanks", () => {
    const { topology, telemetry } = tanksFixture(2, 12);
    const rows = buildModuleRows(topology, telemetry).sort((a, b) => compareModuleRows(a, b, "name", "asc"));
    expect(rows.slice(0, 3).map((row) => row.name)).toEqual(["T1-P1", "T1-P2", "T1-P3"]);
    expect(rows[9].name).toBe("T1-P10");
    expect(rows[12].name).toBe("T2-P1");
    expect(new Set(rows.map((row) => row.id)).size).toBe(24);
    const module = [...topology.modules.values()][0];
    module.location = undefined;
    expect(buildModuleRows(topology, telemetry)[0].name).toBe("T1-P?");
  });

  test("keeps absent health and hashrate distinct from healthy and zero", () => {
    const { topology, telemetry } = tanksFixture(1, 2);
    const [first, second] = [...topology.modules.values()];
    telemetry.rollupsByEntity.set(asEntityKey(first.id), { hashrate: { latest: { value: 0, units: "TH/s" } } });
    telemetry.rollupsByEntity.delete(asEntityKey(second.id));
    first.hashboardIds.forEach((id) => {
      telemetry.hashboards.get(id)!.reportedIssueCount = 0;
    });
    second.hashboardIds.pop();
    const rows = buildModuleRows(topology, telemetry);
    expect(rows[0]).toMatchObject({ hashrate: 0, issueCount: 0, issues: "none", status: "healthy" });
    expect(rows[1]).toMatchObject({ hashrate: null, issueCount: null, issues: "unknown", status: "unknown" });
  });

  test("marks a module offline only when every board is offline", () => {
    const { topology, telemetry } = tanksFixture(1, 1);
    const module = [...topology.modules.values()][0];
    const [first, second, third] = module.hashboardIds;
    const disconnect = (id: typeof first) =>
      Object.assign(telemetry.hashboards.get(id)!, { health: "offline", miningStatus: "unknown", disconnected: true });
    const status = () => buildModuleRows(topology, telemetry)[0].status;

    disconnect(first);
    expect(status()).toBe("attention");
    disconnect(second);
    disconnect(third);
    expect(status()).toBe("offline");
    telemetry.hashboards.delete(third);
    expect(status()).toBe("unknown");
  });

  test("keeps a module with a power supply fault under Needs attention when all boards disconnect", () => {
    const { topology, telemetry } = tanksFixture(1, 1);
    const module = [...topology.modules.values()][0];
    for (const id of module.hashboardIds)
      Object.assign(telemetry.hashboards.get(id)!, { disconnected: true, health: "offline", miningStatus: "unknown" });
    const owner = { kind: "module" as const, id: module.id };
    const fault: MinerError = {
      id: "psu-fault",
      code: "OVERTEMP",
      message: "Power supply temperature is too high",
      owner,
      component: { kind: "psu", id: module.psuIds[0], owner },
      severity: "critical",
    };

    expect(buildModuleRows(topology, telemetry, [fault])[0]).toMatchObject({ status: "attention", hasErrors: true });
    expect(buildModuleRows(topology, telemetry, [{ ...fault, severity: "info" }])[0]).toMatchObject({
      status: "offline",
      hasErrors: false,
    });
  });

  test("shows an offline power supply as needing attention while a board is hashing", () => {
    const { topology, telemetry } = tanksFixture(1, 1);
    const module = [...topology.modules.values()][0];
    const now = 100_000;
    Object.assign(telemetry.psus.get(module.psuIds[0])!, { health: "offline", observedAt: { thermalState: now } });
    const status = (at: number) => buildModuleRows(topology, telemetry, [], at)[0].status;
    expect(status(now)).toBe("attention");
    expect(status(now + 120_000)).toBe("unknown");
    for (const board of module.hashboardIds) telemetry.hashboards.get(board)!.miningStatus = "stopped";
    expect(status(now)).toBe("sleeping");
  });

  test("excludes explicit empty slots from module status and keeps omitted slots unknown", () => {
    const { topology, telemetry } = tanksFixture(1, 1);
    const module = [...topology.modules.values()][0];
    const [mapped, ...removed] = module.hashboardIds;
    for (const id of removed) {
      topology.hashboards.delete(id);
      telemetry.hashboards.delete(id);
    }
    module.hashboardIds = [mapped];
    Object.assign(telemetry.hashboards.get(mapped)!, {
      health: "offline",
      miningStatus: "unknown",
      disconnected: true,
      reportedIssueCount: 0,
    });
    module.unmappedHashboardSlots = [2];

    expect(buildModuleRows(topology, telemetry)[0]).toMatchObject({ status: "unknown", issuesComplete: false });
    module.unmappedHashboardSlots = [2, 3];
    expect(buildModuleRows(topology, telemetry)[0]).toMatchObject({
      status: "offline",
      issues: "none",
      issueCount: 0,
      issuesComplete: true,
    });
    telemetry.hashboards.delete(mapped);
    expect(buildModuleRows(topology, telemetry)[0]).toMatchObject({ issues: "unknown", issuesComplete: false });
  });

  test("reports zero board issues only when every position is confirmed empty on a module with no boards", () => {
    const { topology, telemetry } = tanksFixture(1, 1);
    const module = [...topology.modules.values()][0];
    module.hashboardIds = [];
    module.unmappedHashboardSlots = [1, 2];
    expect(buildModuleRows(topology, telemetry)[0]).toMatchObject({
      issues: "unknown",
      issueCount: null,
      issuesComplete: false,
    });

    module.unmappedHashboardSlots = [1, 2, 3];
    expect(buildModuleRows(topology, telemetry)[0]).toMatchObject({
      issues: "none",
      issueCount: 0,
      issuesComplete: true,
    });
  });

  test("keeps known issues visible when another board has no health reading", () => {
    const { topology, telemetry } = tanksFixture(1, 1);
    const module = [...topology.modules.values()][0];
    telemetry.hashboards.get(module.hashboardIds[0])!.reportedIssueCount = 2;
    telemetry.hashboards.get(module.hashboardIds[0])!.health = "fault";
    telemetry.hashboards.delete(module.hashboardIds[1]);
    expect(buildModuleRows(topology, telemetry)[0]).toMatchObject({
      issues: "present",
      issueCount: 2,
      issuesComplete: false,
      status: "attention",
    });
  });
  test("counts known errors on a partial report without double counting the board totals", () => {
    const { hardware, topology, telemetry } = tanksFixture(1, 1);
    const [module] = [...topology.modules.values()];
    const [first, missing, third] = module.hashboardIds;
    telemetry.hashboards.delete(missing);
    const error: MinerError = {
      id: "hot",
      message: "High temperature",
      code: "hot",
      severity: "warning",
      component: hardware.hashboards.get(first)!.ref,
      owner: { kind: "hashboard", id: first },
    };
    const row = () => buildModuleRows(topology, telemetry, [error])[0];
    expect(row()).toMatchObject({ status: "attention", issueCount: 1, issues: "present", issuesComplete: false });
    telemetry.hashboards.get(first)!.reportedIssueCount = 1;
    expect(row().issueCount).toBe(1);
    telemetry.hashboards.get(third)!.reportedIssueCount = 1;
    expect(row().issueCount).toBe(2);
    telemetry.hashboards.delete(first);
    expect(row().issueCount).toBe(2);
  });

  test("only matches a board total to a module report with a hashboard source", () => {
    const { topology, telemetry } = tanksFixture(1, 1);
    const [module] = topology.modules.values();
    const error: MinerError = {
      id: "hot",
      code: "hot",
      message: "High temperature",
      severity: "warning",
      owner: { kind: "module", id: module.id },
    };
    const count = () => buildModuleRows(topology, telemetry, [error])[0].issueCount;
    telemetry.hashboards.get(module.hashboardIds[0])!.reportedIssueCount = 1;
    expect(count()).toBe(2);
    error.source = { kind: "hashboard" };
    expect(count()).toBe(1);
    telemetry.hashboards.get(module.hashboardIds[1])!.reportedIssueCount = 1;
    expect(count()).toBe(2);
  });

  test("counts a shared power supply fault once across reporting boards", () => {
    const { hardware, topology, telemetry } = tanksFixture(1, 1);
    const [module] = [...topology.modules.values()];
    const psu = hardware.psus.get(module.psuIds[0])!.ref;
    const reportedBy = module.hashboardIds.map((id) => {
      telemetry.hashboards.get(id)!.reportedIssueCount = 1;
      return { component: hardware.hashboards.get(id)!.ref, label: id };
    });
    const fault: MinerError = {
      id: "power",
      code: "power",
      message: "Power supply fault",
      severity: "critical",
      component: psu,
      owner: psu.owner,
      reportedBy,
    };
    expect(buildModuleRows(topology, telemetry, [fault])[0]).toMatchObject({ issueCount: 1, issuesComplete: true });
  });

  test("attributes a retained fault only to the module that currently contains the board", () => {
    const { hardware, topology, telemetry } = tanksFixture(1, 2);
    const [previous, current] = [...topology.modules.values()];
    const board = hardware.hashboards.get(current.hashboardIds[0])!.ref;
    const owner = { kind: "module" as const, id: previous.id };
    const fault: MinerError = {
      id: "hot",
      code: "hot",
      message: "High temperature",
      severity: "warning",
      owner,
      component: { ...board, owner },
    };
    const rows = buildModuleRows(topology, telemetry, [fault]);
    expect(rows.map((row) => row.status)).toEqual(["healthy", "attention"]);
  });

  test("reads module metrics without treating missing or invalid readings as zero", () => {
    const { topology, telemetry } = tanksFixture(1, 4);
    const modules = [...topology.modules.values()];
    telemetry.rollupsByEntity.set(asEntityKey(modules[0].id), {
      temperature: { latest: { value: 65, units: "°C" } },
      power: { latest: { value: 4500, units: "W" } },
      efficiency: { latest: { value: 15, units: "J/TH" } },
    });
    telemetry.rollupsByEntity.set(asEntityKey(modules[1].id), {
      temperature: { latest: { value: 0, units: "°C" } },
      power: { latest: { value: 0, units: "W" } },
      efficiency: { latest: { value: 0, units: "J/TH" } },
    });
    telemetry.rollupsByEntity.delete(asEntityKey(modules[2].id));
    telemetry.rollupsByEntity.set(asEntityKey(modules[3].id), {
      temperature: { latest: { value: NaN, units: "°C" } },
      power: { latest: { value: Infinity, units: "W" } },
      efficiency: { latest: { value: null, units: "J/TH" } },
    });
    const rows = buildModuleRows(topology, telemetry);
    expect(rows[0]).toMatchObject({ temperature: 65, power: 4500, efficiency: 15 });
    expect(rows[1]).toMatchObject({ temperature: 0, power: 0, efficiency: 0 });
    expect(rows[2]).toMatchObject({ temperature: null, power: null, efficiency: null });
    expect(rows[3]).toMatchObject({ temperature: null, power: null, efficiency: null });
    for (const field of ["temperature", "power", "efficiency"] as const) {
      expect([...rows].sort((a, b) => compareModuleRows(a, b, field, "asc")).map((row) => row.name)).toEqual([
        "T1-P2",
        "T1-P1",
        "T1-P3",
        "T1-P4",
      ]);
      expect([...rows].sort((a, b) => compareModuleRows(a, b, field, "desc")).map((row) => row.name)).toEqual([
        "T1-P1",
        "T1-P2",
        "T1-P3",
        "T1-P4",
      ]);
    }
  });
});
