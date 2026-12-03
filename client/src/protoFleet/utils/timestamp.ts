import type { Timestamp } from "@bufbuild/protobuf/wkt";

/**
 * The part of a proto `Timestamp` that a conversion keeps.
 *
 * - `"seconds"` drops the nanoseconds. This is the default.
 * - `"milliseconds"` rounds to the nearest millisecond, as `timestampMs` of
 *   the protobuf library does.
 * - `"exact"` keeps the nanoseconds as a fraction of a millisecond.
 */
type TimestampPrecision = "seconds" | "milliseconds" | "exact";

type TimestampFields = Pick<Timestamp, "seconds" | "nanos">;

const NANOSECONDS_PER_MILLISECOND = 1_000_000;

/** The Unix time of a proto `Timestamp` in whole seconds. */
export const timestampToSeconds = (timestamp: Pick<Timestamp, "seconds">): number => Number(timestamp.seconds);

/**
 * The Unix time of a proto `Timestamp` in milliseconds. Use this function, or
 * `timestampToSeconds` or `timestampToDate`, for each conversion of a
 * `Timestamp`, so that one module has the rounding rules.
 */
export const timestampToMilliseconds = (
  timestamp: TimestampFields,
  precision: TimestampPrecision = "seconds",
): number => {
  const milliseconds = Number(timestamp.seconds) * 1000;
  switch (precision) {
    case "seconds":
      return milliseconds;
    case "milliseconds":
      return milliseconds + Math.round(timestamp.nanos / NANOSECONDS_PER_MILLISECOND);
    case "exact":
      return milliseconds + timestamp.nanos / NANOSECONDS_PER_MILLISECOND;
  }
};

/**
 * A proto `Timestamp` as a `Date`. A `Date` holds whole milliseconds, so the
 * `"exact"` precision floors to the millisecond.
 */
export const timestampToDate = (timestamp: TimestampFields, precision: TimestampPrecision = "seconds"): Date =>
  new Date(
    precision === "exact"
      ? Number(timestamp.seconds) * 1000 + Math.floor(timestamp.nanos / NANOSECONDS_PER_MILLISECOND)
      : timestampToMilliseconds(timestamp, precision),
  );
