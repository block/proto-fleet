import { useMemo } from "react";
import { useHasIssues, useMiningStatus } from "@/protoOS/store";
import { statuses } from "@/shared/components/StatusCircle";
import type { StatusCircleProps } from "@/shared/components/StatusCircle";

/**
 * Returns the status circle configuration based on current state
 */
export const useMinerStatusCircle = (): StatusCircleProps["status"] => {
  const miningStatus = useMiningStatus();
  const hasIssues = useHasIssues();
  const isSleeping = miningStatus === "poweringOff" || miningStatus === "stopped";
  const isCurtailed = miningStatus === "curtailed";
  const isMining = miningStatus === "mining" || miningStatus === "degradedMining";

  return useMemo(() => {
    if (isSleeping) {
      return statuses.sleeping;
    }

    // Curtailed: mining paused by the curtailment service — not an error,
    // not hashing. Mirror sleeping's priority over errors.
    if (isCurtailed) {
      return statuses.inactive;
    }

    if (hasIssues) {
      return statuses.error;
    }

    if (isMining) {
      return statuses.normal;
    }

    // Use 'inactive' for idle state (not mining, no errors)
    return statuses.inactive;
  }, [hasIssues, isSleeping, isCurtailed, isMining]);
};
