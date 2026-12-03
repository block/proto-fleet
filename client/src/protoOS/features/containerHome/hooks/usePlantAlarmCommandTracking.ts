import { useEffect } from "react";
import { ALARM_READBACK_WINDOW_MS } from "../utils/plantAlarms";
import {
  clearPlantAlarmOutcome,
  outcomeMessage,
  progressMessage,
  usePlantAlarmOutcome,
  usePlantAlarmReadback,
} from "./usePlantAlarmOutcome";
import { useTelemetry } from "@/protoOS/api/hooks/useTelemetry";
import { pushToast, removeToast, updateToast } from "@/shared/features/toaster";
import { useNow } from "@/shared/hooks/useNow";

const READBACK_POLL_MS = 3_000;
const READBACK_LEVELS = ["miner" as const];
const OUTCOME_TOAST_TTL_MS = 5_000;

// One toast follows a command from sending to its result. It is module-level so a remount while a
// command is in flight does not add another.
let outcomeToastId: number | undefined;
// Whether the toast shows a result (dismissable) or the command's progress (only hideable).
let outcomeToastShowsResult = false;
// Set when the operator closes a progress toast; the command's result still gets its own toast.
let progressToastHidden = false;

/**
 * Follows an alarm command wherever the operator goes: re-reads the controller quickly until it
 * reports, latches the result, and keeps one toast current from sending to result. Mounted once at
 * the app root, so leaving the Alarms section or the Systems page cannot strand a command behind a
 * progress toast that never resolves.
 */
export function usePlantAlarmCommandTracking() {
  const { outcome: pending } = usePlantAlarmOutcome();
  // The clock only matters while a sent command waits on a newer reading.
  const nowMs = useNow(1_000, pending?.phase === "sent");
  const { generation, outcome, readback } = usePlantAlarmReadback(nowMs);
  // Re-read quickly while the result is open, instead of waiting for the next page poll.
  useTelemetry({
    level: READBACK_LEVELS,
    enabled: outcome?.phase === "sent" && nowMs - outcome.acknowledgedAtMs < ALARM_READBACK_WINDOW_MS,
    poll: true,
    pollIntervalMs: READBACK_POLL_MS,
  });

  const result = outcomeMessage(outcome, readback);
  const resultMessage = result?.message;
  const resultTone = result?.tone;
  useEffect(() => {
    if (!outcome) {
      if (outcomeToastId !== undefined) removeToast(outcomeToastId);
      outcomeToastId = undefined;
      progressToastHidden = false;
      return;
    }
    if (!resultMessage && progressToastHidden) return;
    outcomeToastShowsResult = Boolean(resultMessage);
    const toast = resultMessage
      ? {
          message: resultMessage,
          status: resultTone === "neutral" ? ("success" as const) : ("error" as const),
          // A confirmed result can time out; anything the operator may need to act on stays.
          ttl: resultTone === "neutral" ? OUTCOME_TOAST_TTL_MS : (false as const),
        }
      : {
          message: progressMessage(outcome),
          status: "loading" as const,
          ttl: false as const,
        };
    if (outcomeToastId !== undefined) {
      updateToast(outcomeToastId, toast);
      return;
    }
    progressToastHidden = false;
    outcomeToastId = pushToast({
      ...toast,
      // Closing a result, by hand or by timeout, is the dismissal the inline notice offers. The
      // shared toaster also lets a progress toast be dismissed; that only hides it, since the
      // command is still in flight and its readback must keep running.
      onClose: () => {
        outcomeToastId = undefined;
        if (outcomeToastShowsResult) clearPlantAlarmOutcome(generation);
        else progressToastHidden = true;
      },
    });
  }, [outcome, resultMessage, resultTone, generation]);
}
