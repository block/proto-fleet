// @vitest-environment node
import { describe, expect, it } from "vitest";
import { containerAsicPlacement } from "./containerAsicLayout";

describe("containerAsicPlacement", () => {
  it("turns the controller's 12-by-26 grid counterclockwise", () => {
    const entries = Array.from({ length: 312 }, (_, index) => ({ x: index % 12, y: Math.floor(index / 12) }));
    const place = containerAsicPlacement(entries, 12);
    expect(place({ x: 11, y: 0 })).toEqual({ row: 0, column: 0 });
    expect(place({ x: 11, y: 25 })).toEqual({ row: 0, column: 25 });
    expect(place({ x: 0, y: 0 })).toEqual({ row: 11, column: 0 });
    expect(place({ x: 0, y: 25 })).toEqual({ row: 11, column: 25 });
    expect(place({ x: -1, y: 0 })).toEqual({});
    expect(place(undefined)).toEqual({});
  });

  it("leaves room for missing CU1 stacks at the top", () => {
    const place = containerAsicPlacement([{ x: 9, y: 25 }], 52);
    expect(place({ x: 9, y: 25 })).toEqual({ row: 2, column: 25 });
  });

  it("keeps the CU1 orientation when readings do not reach the last controller row", () => {
    const chip = { x: 11, y: 18, stackId: 5, stackIndex: 18 };
    const place = containerAsicPlacement([chip], 52);
    expect(place(chip)).toEqual({ row: 0, column: 18 });
  });

  it("places F52 directly below F1 when only those two chips report", () => {
    const f1 = { x: 11, y: 0, stackId: 5, stackIndex: 0 };
    const f52 = { x: 10, y: 0, stackId: 5, stackIndex: 51 };
    const place = containerAsicPlacement([f1, f52], 52);
    expect(place(f1)).toEqual({ row: 0, column: 0 });
    expect(place(f52)).toEqual({ row: 1, column: 0 });
  });

  it("ignores an invalid position when detecting the board orientation", () => {
    const corner = { x: 11, y: 25 };
    const invalid = { x: 26, y: 2_147_483_647 };
    const place = containerAsicPlacement([corner, invalid], 52);
    expect(place(corner)).toEqual({ row: 0, column: 25 });
    expect(place(invalid)).toEqual({});
  });

  it("wraps a long stack row to the board's columns", () => {
    const entries = [0, 51].map((x) => ({ stackId: 1, stackIndex: x, x, y: 1 }));
    const place = containerAsicPlacement(entries, 52);
    expect(place(entries[0])).toEqual({ row: 2, column: 0 });
    expect(place(entries[1])).toEqual({ row: 3, column: 25 });
    expect(place({ x: -26, y: 1 })).toEqual({});
  });

  it("keeps a partial long stack wrapped when another coordinate is invalid", () => {
    const chip = { stackId: 1, stackIndex: 0, x: 0, y: 1 };
    const place = containerAsicPlacement([chip, { x: 26, y: 2_147_483_647 }], 78);
    expect(place(chip)).toEqual({ row: 3, column: 0 });
  });

  it("gives no cell to positions outside the grid", () => {
    const valid = { stackId: 0, stackIndex: 0, x: 0, y: 0 };
    const place = containerAsicPlacement([valid, { x: 26, y: 2_147_483_647 }], 26);
    expect(place(valid)).toEqual({ row: 0, column: 0 });
    expect(place({ x: 26, y: 2_147_483_647 })).toEqual({});
    expect(place({ x: -1, y: 0 })).toEqual({});
    expect(place({ x: 0, y: -3 })).toEqual({});
    expect(place(undefined)).toEqual({});
  });
});
