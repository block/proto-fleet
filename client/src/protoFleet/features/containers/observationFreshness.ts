import { fromJson } from "@bufbuild/protobuf";
import { type Timestamp, TimestampSchema } from "@bufbuild/protobuf/wkt";
import { timestampToMilliseconds } from "@/protoFleet/utils/timestamp";

export function isCurrentObservation(at: Timestamp | undefined, now = Date.now()) {
  if (!at) return false;
  const age = now - timestampToMilliseconds(at, "exact");
  return age >= -5000 && age < 120_000;
}

export function isCurrentJsonObservation(at: unknown, now = Date.now()) {
  if (typeof at !== "string") return false;
  try {
    return isCurrentObservation(fromJson(TimestampSchema, at), now);
  } catch {
    return false;
  }
}
