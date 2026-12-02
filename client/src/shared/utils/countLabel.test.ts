import { describe, expect, test } from "vitest";

import { countLabel, pluralize } from "./countLabel";

describe("pluralize", () => {
  test.each([
    [1, "miner"],
    [0, "miners"],
    [2, "miners"],
    [-1, "miners"],
    [1.5, "miners"],
  ])("gives the noun for %s", (count, expected) => {
    expect(pluralize(count, "miner")).toBe(expected);
  });

  test("uses the supplied plural", () => {
    expect(pluralize(1, "entry", "entries")).toBe("entry");
    expect(pluralize(3, "entry", "entries")).toBe("entries");
  });

  test.each([
    [1n, "miner"],
    [0n, "miners"],
    [2n, "miners"],
  ])("gives the noun for the bigint count %s", (count, expected) => {
    expect(pluralize(count, "miner")).toBe(expected);
  });
});

describe("countLabel", () => {
  test.each([
    [0, "0 miners"],
    [1, "1 miner"],
    [2, "2 miners"],
    [5000, "5000 miners"],
  ])("gives the label for %s", (count, expected) => {
    expect(countLabel(count, "miner")).toBe(expected);
  });

  test("uses the supplied plural", () => {
    expect(countLabel(2, "entry", "entries")).toBe("2 entries");
  });

  test("writes a bigint count with no suffix", () => {
    expect(countLabel(1n, "module")).toBe("1 module");
    expect(countLabel(12n, "module")).toBe("12 modules");
  });
});
