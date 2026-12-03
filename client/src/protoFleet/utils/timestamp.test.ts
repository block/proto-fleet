import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampDate, timestampMs, TimestampSchema } from "@bufbuild/protobuf/wkt";

import { timestampToDate, timestampToMilliseconds, timestampToSeconds } from "./timestamp";

const at = (seconds: bigint, nanos: number) => create(TimestampSchema, { seconds, nanos });

describe("timestampToSeconds", () => {
  it("returns the whole seconds and drops the nanoseconds", () => {
    expect(timestampToSeconds(at(1_700_000_000n, 0))).toBe(1_700_000_000);
    expect(timestampToSeconds(at(1_700_000_000n, 999_999_999))).toBe(1_700_000_000);
  });

  it("accepts an object that has only the seconds", () => {
    expect(timestampToSeconds({ seconds: 42n })).toBe(42);
  });
});

describe("timestampToMilliseconds", () => {
  it("floors to the second by default", () => {
    expect(timestampToMilliseconds(at(1_700_000_000n, 0))).toBe(1_700_000_000_000);
    expect(timestampToMilliseconds(at(1_700_000_000n, 999_999_999))).toBe(1_700_000_000_000);
    expect(timestampToMilliseconds(at(1_700_000_000n, 999_999_999), "seconds")).toBe(1_700_000_000_000);
  });

  it.each([
    [0, 0],
    [123_000_000, 123],
    [123_499_999, 123],
    [123_500_000, 124],
    [999_499_999, 999],
    [999_500_000, 1000],
  ])("rounds %i nanoseconds to %i milliseconds, as the protobuf library does", (nanos, milliseconds) => {
    const timestamp = at(1_700_000_000n, nanos);
    expect(timestampToMilliseconds(timestamp, "milliseconds")).toBe(1_700_000_000_000 + milliseconds);
    expect(timestampToMilliseconds(timestamp, "milliseconds")).toBe(timestampMs(timestamp));
  });

  it("keeps the nanoseconds as a fraction with the exact precision", () => {
    expect(timestampToMilliseconds(at(10n, 1_500_000), "exact")).toBe(10_001.5);
    expect(timestampToMilliseconds(at(10n, 250_000), "exact")).toBe(10_000.25);
  });
});

describe("timestampToDate", () => {
  it("floors to the second by default", () => {
    expect(timestampToDate(at(1_700_000_000n, 987_654_321)).toISOString()).toBe("2023-11-14T22:13:20.000Z");
  });

  it("gives the same date as the protobuf library with the milliseconds precision", () => {
    const timestamp = at(1_700_000_000n, 987_654_321);
    expect(timestampToDate(timestamp, "milliseconds")).toEqual(timestampDate(timestamp));
    expect(timestampToDate(timestamp, "milliseconds").toISOString()).toBe("2023-11-14T22:13:20.988Z");
  });

  it("floors to the millisecond with the exact precision", () => {
    expect(timestampToDate(at(1_700_000_000n, 987_654_321), "exact").toISOString()).toBe("2023-11-14T22:13:20.987Z");
    expect(timestampToDate(at(1_700_000_000n, 987_999_999), "exact").getTime()).toBe(1_700_000_000_987);
    expect(timestampToDate(at(1_700_000_000n, 999_999_999), "exact").getTime()).toBe(1_700_000_000_999);
  });
});
