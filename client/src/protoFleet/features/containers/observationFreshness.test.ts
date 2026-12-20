// @vitest-environment node
import { describe, expect, it } from "vitest";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { isCurrentObservation } from "./observationFreshness";

describe("observation freshness", () => {
  it("does not treat missing, old, or future timestamps as current", () => {
    const now = Date.now();
    expect(isCurrentObservation(timestampFromMs(now), now)).toBe(true);
    expect(isCurrentObservation(undefined, now)).toBe(false);
    expect(isCurrentObservation(timestampFromMs(now - 120_000), now)).toBe(false);
    expect(isCurrentObservation(timestampFromMs(now + 6_000), now)).toBe(false);
  });
});
