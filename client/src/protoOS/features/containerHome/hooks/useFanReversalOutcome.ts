import { create } from "zustand";
import type { ContainerSettings, DryCoolerFanReversalStatus } from "@/protoOS/api/adapters/types";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { pushToast, removeToast } from "@/shared/features/toaster";

export type FanReversalOutcome =
  /** The request is open; the controller answers only when the PLC procedure ends. */
  { phase: "running"; durationMinutes: number } | FanReversalResult;

export type FanReversalResult =
  | { phase: "completed"; message: string; tone: "neutral" | "warning" }
  /** `refused`: nothing started. `stopped`: the procedure started but ended without finishing. */
  | { phase: "failed"; kind: "refused" | "stopped"; message: string }
  /** An uncertain run still requires a new reading after the operator closes the toast. */
  | { phase: "unknown"; message: string; settledAtMs: number };

/** The latest controller readback of the procedure, and when ProtoOS asked for it. */
export interface FanReversalReadback {
  status?: DryCoolerFanReversalStatus;
  readAtMs: number;
}

// The outcome outlives the Cooling section: a run lasts minutes, and leaving the section must
// not hide it or abort the request. Both are scoped to the controller connection they came from.
const useFanReversalStore = create<{
  generation?: number;
  outcome?: FanReversalOutcome;
  readback?: FanReversalReadback;
  /** The controller read taken after the last run settled; `settings` is unset when it failed. */
  postRun?: { settings?: ContainerSettings; requestedAtMs?: number };
}>(() => ({}));

let resultToastId: number | null = null;

const clearResultToast = () => {
  if (resultToastId !== null) removeToast(resultToastId);
  resultToastId = null;
};

export const setFanReversalOutcome = (generation: number, outcome: FanReversalOutcome | undefined) => {
  clearResultToast();
  useFanReversalStore.setState((state) => ({
    generation,
    outcome,
    readback: state.generation === generation ? state.readback : undefined,
    postRun: state.generation === generation ? state.postRun : undefined,
  }));
};

/** Records a run's outcome with the controller read taken after it. */
export const settleFanReversal = (
  generation: number,
  outcome: FanReversalResult,
  postRun: { settings?: ContainerSettings; requestedAtMs?: number } = {},
) => {
  setFanReversalOutcome(generation, outcome);
  useFanReversalStore.setState({ postRun });

  // Notify once, even if the operator left the Cooling section during the run.
  const success = outcome.phase === "completed" && outcome.tone === "neutral";
  resultToastId = pushToast({
    message: outcome.message,
    status: success ? "success" : "error",
    ttl: success ? 5_000 : false,
  });
};

/** Keeps the readback requested last; an older read finishing late never replaces a newer one. */
export const recordFanReversalReadback = (generation: number, readback: FanReversalReadback) =>
  useFanReversalStore.setState((state) => {
    if (state.generation !== generation) return { generation, outcome: undefined, readback, postRun: undefined };
    if (state.readback && state.readback.readAtMs > readback.readAtMs) return state;
    return { readback };
  });

export const resetFanReversalOutcome = () => {
  clearResultToast();
  useFanReversalStore.setState({ generation: undefined, outcome: undefined, readback: undefined, postRun: undefined });
};

useMinerStore.subscribe((state) => state.connectionGeneration, resetFanReversalOutcome);

export const isFanReversalActive = (status?: DryCoolerFanReversalStatus) =>
  status?.state === "starting" || status?.state === "inProgress";

export function useFanReversalOutcome() {
  const generation = useMinerStore((state) => state.connectionGeneration);
  const outcome = useFanReversalStore((state) => (state.generation === generation ? state.outcome : undefined));
  const readback = useFanReversalStore((state) => (state.generation === generation ? state.readback : undefined));
  const postRun = useFanReversalStore((state) => (state.generation === generation ? state.postRun : undefined));
  return { generation, outcome, readback, postRun };
}

/** Wait for a successful settings read requested after an uncertain run. */
export const fanReversalAwaitsReading = (outcome?: FanReversalOutcome, readback?: FanReversalReadback) =>
  outcome?.phase === "unknown" && (!readback || readback.readAtMs <= outcome.settledAtMs);

/**
 * A new settings read releases the controls unless the procedure is active.
 * Starting another reversal also requires a known standby state.
 */
export const dryCoolerHoldReason = (outcome?: FanReversalOutcome, readback?: FanReversalReadback) => {
  if (outcome?.phase === "running" || isFanReversalActive(readback?.status))
    return "Dry cooler settings are locked while the fan reversal runs.";
  if (fanReversalAwaitsReading(outcome, readback))
    return "Dry cooler settings are locked until the controller sends a new reading.";
  return undefined;
};

/** The hold reason for the connected controller, read at the moment a write is about to be sent. */
export const dryCoolerWriteHold = (name: string) => {
  if (!name.startsWith("dry_cooler")) return undefined;
  const state = useFanReversalStore.getState();
  if (state.generation !== useMinerStore.getState().connectionGeneration) return undefined;
  return dryCoolerHoldReason(state.outcome, state.readback);
};
