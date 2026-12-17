import { useMemo } from "react";
import { useShallow } from "zustand/react/shallow";
import { type ComponentRef, type MinerError as NormalizedMinerError, ROOT_MODULE_KEY } from "../contract";
import { containerModuleInventoryKey } from "../slices/hardwareSlice";
import type { ErrorSource, MinerError } from "../types";
import useMinerStore from "../useMinerStore";
import { resolveComponentAddress } from "../utils/componentSelection";
import { resolveReportedPsu } from "../utils/visibleMinerErrors";

const selectOperationalStatus = (state: ReturnType<typeof useMinerStore.getState>) =>
  state.minerStatus.operationalByOwner.get(ROOT_MODULE_KEY);

const componentSlot = (error: NormalizedMinerError) => {
  if (error.source?.slot !== undefined) return error.source.slot;
  const match = error.component?.id.toString().match(/(?:slot:|:)(\d+)$/);
  return match ? Number(match[1]) : undefined;
};

const errorSource = (error: NormalizedMinerError): ErrorSource => {
  const kind = error.source?.kind ?? error.component?.kind ?? "rig";
  return kind === "hashboard" ? "HASHBOARD" : kind === "psu" ? "PSU" : kind === "fan" ? "FAN" : "RIG";
};

/**
 * A container-wide error with no component or source is a plant alarm from the cooling
 * controller, not a control board fault. Status summaries group it as its own issue.
 */
export const isPlantAlarmError = (error: NormalizedMinerError) =>
  error.owner.kind === "container" && !error.component && !error.source;

const toLegacyError = (error: NormalizedMinerError): MinerError => ({
  errorCode: error.code,
  timestamp: error.timestampMs === undefined ? undefined : error.timestampMs / 1_000,
  source: errorSource(error),
  slot: componentSlot(error),
  message: error.message,
});

// =============================================================================
// Granular Hooks for Specific Data
// =============================================================================

export const useMiningStatus = () => {
  return useMinerStore((state) => selectOperationalStatus(state)?.miningStatus);
};

// Derived flag hooks - compute from state
export const useIsWarmingUp = () => {
  return useMinerStore((state) => {
    const operational = selectOperationalStatus(state);
    const status = operational?.miningStatus;
    const miningUptimeS = operational?.miningUptime?.value || 0;
    const rebootUptimeS = operational?.rebootUptime?.value || 0;

    return (status === "uninitialized" || status === "poweringOn") && (miningUptimeS < 60 || rebootUptimeS < 60);
  });
};

export const useIsSleeping = () => {
  return useMinerStore((state) => {
    const status = selectOperationalStatus(state)?.miningStatus;
    return status === "poweringOff" || status === "stopped";
  });
};

export const useIsMining = () => {
  return useMinerStore((state) => {
    const status = selectOperationalStatus(state)?.miningStatus;
    return status === "mining" || status === "degradedMining";
  });
};

export const useIsAwake = () => {
  return useMinerStore((state) => {
    const status = selectOperationalStatus(state)?.miningStatus;
    // Curtailed counts as awake: the rig is powered and responsive, mining is
    // just paused by the curtailment service. Offering "Wake up" would be
    // immediately overridden by curtailment, while "Sleep" (manual stop) is
    // meaningful under the respect_manual_stop restore policy.
    return ["poweringOn", "mining", "degradedMining", "curtailed", "noPools", "error"].includes(status ?? "");
  });
};

export const useMinerErrors = () => {
  const errors = useErrors();
  return useMemo(() => ({ errors }), [errors]);
};

export const useOnboarded = () => {
  return useMinerStore((state) => state.minerStatus.lifecycle.onboarded);
};

export const usePasswordSet = () => {
  return useMinerStore((state) => state.minerStatus.lifecycle.passwordSet);
};

export const useDefaultPasswordActive = () => {
  return useMinerStore((state) => state.minerStatus.lifecycle.defaultPasswordActive);
};

export const useWakeDialog = () => {
  return useMinerStore(useShallow((state) => state.ui.wakeDialog));
};

// =============================================================================
// Action Hooks
// =============================================================================

export const useSetMiningStatus = () => {
  return useMinerStore((state) => state.minerStatus.setMiningStatus);
};

export const useSetErrors = () => {
  return useMinerStore((state) => state.minerStatus.setErrors);
};

export const useSetOnboarded = () => {
  return useMinerStore((state) => state.minerStatus.setOnboarded);
};

export const useSetPasswordSet = () => {
  return useMinerStore((state) => state.minerStatus.setPasswordSet);
};

export const useSetDefaultPasswordActive = () => {
  return useMinerStore((state) => state.minerStatus.setDefaultPasswordActive);
};

export const useShowWakeDialog = () => {
  return useMinerStore((state) => state.ui.showWakeDialog);
};

export const useHideWakeDialog = () => {
  return useMinerStore((state) => state.ui.hideWakeDialog);
};

// =============================================================================
// Error Selector Hooks
// =============================================================================

/**
 * Groups errors by source for UI display: `hashboard`, `psu`, and `fan`.
 * RIG-source errors go to `pool` (codes NoPoolConfigured and PoolConnectionLost)
 * or to `system`. Container plant alarms go to `plant`. A source kind other than
 * hashboard, psu, or fan is treated as RIG.
 * @returns Object with group names as keys and arrays of errors as values
 */
export const useGroupedErrors = (mode: "all" | "issues" = "all") => {
  const detailedErrors = useStatusReports(mode);

  return useMemo(() => {
    // Pool-related errors are RIG source errors with pool-specific error codes
    const poolErrorCodes = ["NoPoolConfigured", "PoolConnectionLost"];
    const allErrors = detailedErrors.filter((error) => !isPlantAlarmError(error)).map(toLegacyError);

    return {
      hashboard: allErrors.filter((error) => error.source === "HASHBOARD"),
      psu: allErrors.filter((error) => error.source === "PSU"),
      fan: allErrors.filter((error) => error.source === "FAN"),
      pool: allErrors.filter((error) => error.source === "RIG" && poolErrorCodes.includes(error.errorCode)),
      system: allErrors.filter((error) => error.source === "RIG" && !poolErrorCodes.includes(error.errorCode)),
      plant: detailedErrors.filter(isPlantAlarmError).map(toLegacyError),
    };
  }, [detailedErrors]);
};

/**
 * Returns errors for a specific component
 * @param source - The error source (e.g., "FAN", "PSU")
 * @param slot - The 1-based component slot
 * @returns Array of errors for that specific component
 */
export const useErrorsByComponent = (source: ErrorSource, slot: number): MinerError[] => {
  const errors = useErrors();
  return useMemo(
    () => errors.filter((error) => error.source === source && error.slot === slot),
    [errors, slot, source],
  );
};

/**
 * Returns all errors from the store
 */
export const useErrors = (): MinerError[] => {
  const errors = useDetailedErrors();
  return useMemo(() => errors.map(toLegacyError), [errors]);
};

/** Current detailed errors across every owner; preserve canonical component refs. */
export const useDetailedErrors = () => {
  const byOwner = useMinerStore((state) => state.minerStatus.errorsByOwner);
  const newerReport = useMinerStore(({ hardware, telemetry, minerStatus }) => {
    const topology = hardware.topology;
    if (topology?.kind !== "container" || minerStatus.errorRequestId === undefined) return false;
    const inventory = telemetry.lastAppliedRequestByEntity.get(containerModuleInventoryKey(topology.containerId));
    return inventory === undefined || minerStatus.errorRequestId > inventory;
  });
  const hardware = useMinerStore((state) => state.hardware);
  return useMemo(
    () =>
      [...byOwner.values()].flat().flatMap((error) => {
        if (error.component) return resolveReportedPsu(error, hardware, newerReport) ?? [];
        let component: ComponentRef | undefined;
        if (error.owner.kind === "hashboard" && (!error.source || error.source.kind === "hashboard")) {
          component = hardware.hashboards.get(error.owner.id)?.ref;
        } else if (error.source) {
          component = resolveComponentAddress(
            {
              source: errorSource(error),
              slot: error.source.slot,
              moduleId: error.owner.kind === "module" ? error.owner.id : undefined,
            },
            hardware,
          );
        }
        return component ? { ...error, component } : error;
      }),
    [byOwner, hardware, newerReport],
  );
};

// Keep informational alarms in diagnostics, but exclude them from CT1 fault counts and alerts.
function useStatusReports(mode: "all" | "issues") {
  const reports = useDetailedErrors();
  const container = useMinerStore((state) => state.hardware.topology?.kind === "container");
  return useMemo(
    () => (container && mode === "issues" ? reports.filter((report) => report.severity !== "info") : reports),
    [container, mode, reports],
  );
}

export const useHasIssues = () => useStatusReports("issues").length > 0;

export const useErrorsByRef = (component: ComponentRef | undefined) => {
  const errors = useDetailedErrors();
  return useMemo(
    () =>
      component
        ? errors.filter(
            (error) =>
              (error.component?.kind === component.kind && error.component.id === component.id) ||
              error.reportedBy?.some(
                (reporter) => reporter.component.kind === component.kind && reporter.component.id === component.id,
              ),
          )
        : [],
    [errors, component],
  );
};
