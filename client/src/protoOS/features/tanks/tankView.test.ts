import { describe, expect, test } from "vitest";

import { tanksFixture } from "./Tanks.fixtures";
import { boardStatus, moduleStatus, tankMiningScope, tankModules } from "./tankView";

describe("tank presentation", () => {
  test("distinguishes isolated boards from offline boards and mixed modules", () => {
    const { telemetry } = tanksFixture();
    const board = [...telemetry.hashboards.values()][0];
    const isolated = { ...board, isolated: true };
    expect(boardStatus(isolated)).toBe("isolated");
    expect(moduleStatus([isolated, isolated, isolated])).toBe("isolated");
    expect(moduleStatus([board, isolated, board])).toBe("attention");
  });
  test("refuses partial, empty and unresolved mining scopes", () => {
    const { topology } = tanksFixture();
    const tank = [...topology.tanks.values()][0];
    const modules = tankModules(tank, topology);
    expect(tankMiningScope(tank, [])).toBeUndefined();
    expect(tankMiningScope(tank, modules.slice(1))).toBeUndefined();
    expect(tankMiningScope({ ...tank, slot: undefined }, modules)).toBeUndefined();
    expect(
      tankMiningScope(
        tank,
        modules.map((module) => ({ ...module, location: undefined })),
      ),
    ).toBeUndefined();
  });

  test("distinguishes sleeping, offline, unknown and mixed module states", () => {
    const { telemetry } = tanksFixture();
    const board = [...telemetry.hashboards.values()][0];
    expect(boardStatus({ ...board, miningStatus: "stopped" })).toBe("sleeping");
    expect(boardStatus({ ...board, health: "offline", miningStatus: "unknown" })).toBe("offline");
    expect(boardStatus(undefined)).toBe("unknown");
    expect(moduleStatus([])).toBe("unknown");
    expect(moduleStatus([board, undefined])).toBe("unknown");
    expect(moduleStatus([board, { ...board, miningStatus: "stopped" }])).toBe("attention");
    expect(moduleStatus([{ ...board, miningStatus: "stopped" }])).toBe("sleeping");
    expect(moduleStatus([board, { ...board, health: "fault" }])).toBe("attention");
  });
});
