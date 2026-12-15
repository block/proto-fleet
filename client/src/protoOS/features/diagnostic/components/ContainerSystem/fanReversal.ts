import {
  FAN_REVERSAL_MAX_MINUTES,
  FAN_REVERSAL_MIN_MINUTES,
  FAN_REVERSAL_OUTCOME_UNKNOWN,
} from "@/protoOS/api/adapters/fanReversalMessages";
import type {
  DryCoolerFanReversalResult,
  DryCoolerFanReversalStatus,
  MinerAdapter,
} from "@/protoOS/api/adapters/types";
import type {
  FanReversalOutcome,
  FanReversalReadback,
  FanReversalResult,
} from "@/protoOS/features/containerHome/hooks/useFanReversalOutcome";
import {
  fanReversalAwaitsReading,
  isFanReversalActive,
} from "@/protoOS/features/containerHome/hooks/useFanReversalOutcome";

export const FAN_REVERSAL_DURATIONS = Array.from(
  { length: FAN_REVERSAL_MAX_MINUTES - FAN_REVERSAL_MIN_MINUTES + 1 },
  (_, index) => FAN_REVERSAL_MIN_MINUTES + index,
);
export const DEFAULT_FAN_REVERSAL_MINUTES = 5;

// Fleet adds one minute for plugin and node delivery. Allow another 45 seconds for admission and the reply.
export const fanReversalDeadlineMs = (durationMinutes: number, isFleetHosted = false) =>
  15_000 + Math.min(durationMinutes + 2, 12) * 60_000 + 30_000 + (isFleetHosted ? 105_000 : 0);

const minutes = (count: number) => `${count} minute${count === 1 ? "" : "s"}`;

export const FAN_REVERSAL_STATE_LABELS: Record<DryCoolerFanReversalStatus["state"], string> = {
  stopped: "Stopped",
  starting: "Starting",
  inProgress: "Running",
  finished: "Finished, on standby",
  unknown: "Unknown",
};

export type FanReversalAvailability = { available: true } | { available: false; reason?: string };

export const fanReversalAvailability = ({
  adapter,
  outcome,
  readback,
  settingsPending,
}: {
  adapter?: Pick<MinerAdapter, "runDryCoolerFanReversal"> | null;
  /** True while a plant controls change is still being saved. */
  settingsPending?: boolean;
  outcome?: FanReversalOutcome;
  readback?: FanReversalReadback;
}): FanReversalAvailability => {
  if (!adapter?.runDryCoolerFanReversal)
    return { available: false, reason: "This connection cannot run a fan reversal." };
  // The live state is shown beside the button while this run is open.
  if (outcome?.phase === "running") return { available: false };
  // A change still being saved could reach the PLC during the procedure.
  if (settingsPending) return { available: false, reason: "Wait for the current setting to save." };
  const status = readback?.status;
  if (!status) return { available: false, reason: "Waiting for the controller to report the fan reversal state." };
  if (isFanReversalActive(status))
    return { available: false, reason: "The controller reports a fan reversal running." };
  if (status.state === "unknown")
    return { available: false, reason: "Unavailable until the controller reports the fan reversal on standby." };
  // An uncertain run is never repeated on stale evidence: wait for a reading requested after it.
  if (fanReversalAwaitsReading(outcome, readback))
    return { available: false, reason: "Waiting for a new controller reading before another run." };
  return { available: true };
};

type FailedWrite =
  { message?: string; writeOutcome?: "refused" | "unknown"; status?: number; error?: { code?: number } } | undefined;

const modeLabel = (auto: boolean) => (auto ? "Auto" : "Manual");

/**
 * Decides the outcome from the controller's answer alone; the request is never repeated. The
 * dry cooler's mode is compared with a reading taken after the run, since ProtoOS never writes it.
 */
export const fanReversalOutcome = ({
  durationMinutes,
  result,
  error,
  modeBefore,
  modeAfter,
  nowMs,
}: {
  durationMinutes: number;
  result?: DryCoolerFanReversalResult;
  error?: unknown;
  /** `dry_cooler_auto` before the run, unset when unknown. */
  modeBefore?: boolean;
  /** `dry_cooler_auto` read after the run; `null` when that read failed. */
  modeAfter?: boolean | null;
  nowMs: number;
}): FanReversalResult => {
  if (error !== undefined || !result) {
    const failed = error as FailedWrite;
    if (failed?.writeOutcome === "refused" && failed.message)
      return { phase: "failed", kind: "refused", message: failed.message };
    // Authentication failed before the controller processed anything.
    if (failed?.status === 401 || failed?.error?.code === 16)
      return {
        phase: "failed",
        kind: "refused",
        message: "The fan reversal did not start. Sign in and try again.",
      };
    return { phase: "unknown", message: FAN_REVERSAL_OUTCOME_UNKNOWN, settledAtMs: nowMs };
  }
  if (result.state === "stopped") {
    return {
      phase: "failed",
      kind: "stopped",
      message: "Fan reversal stopped early. Check the dry cooler and its alarms before you try again.",
    };
  }
  if (result.state !== "finished") {
    const message = result.recoveryRequired
      ? "Fleet could not confirm the fan reversal. Ask a Fleet administrator to resolve the request before another run."
      : FAN_REVERSAL_OUTCOME_UNKNOWN;
    return { phase: "unknown", message, settledAtMs: nowMs };
  }
  const ran = result.durationMinutes ?? durationMinutes;
  const finished = `Fan reversal finished after ${minutes(ran)}.`;
  if (modeBefore === undefined) return { phase: "completed", message: finished, tone: "neutral" };
  if (modeAfter === null)
    return {
      phase: "completed",
      message: `${finished} Check that the dry cooler is still in ${modeLabel(modeBefore)} mode.`,
      tone: "warning",
    };
  if (modeAfter !== undefined && modeAfter !== modeBefore)
    return {
      phase: "completed",
      message: `${finished} Dry cooler mode changed from ${modeLabel(modeBefore)} to ${modeLabel(modeAfter)}.`,
      tone: "warning",
    };
  return { phase: "completed", message: finished, tone: "neutral" };
};
