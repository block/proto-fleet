import type { Timestamp } from "@bufbuild/protobuf/wkt";

import {
  formatCurtailmentDeviceNames,
  getActiveCurtailmentDisplayState,
  getCurtailmentEventEstimatedReductionKw,
  getCurtailmentEventLiveTargetCount,
  getCurtailmentEventObservedReductionKw,
  getCurtailmentEventScopeLabel,
  getCurtailmentEventSelectedMinerCount,
  getCurtailmentTargetRollups,
  isActiveCurtailmentEventState,
  mapCurtailmentEventState,
} from "@/protoFleet/api/curtailmentDisplayUtils";
import {
  curtailmentScopeSchemaVersion,
  getCurtailmentScopeFormFields,
  getCurtailmentScopeSummary,
  parseCurtailmentTerminalScopes,
} from "@/protoFleet/api/curtailmentScopes";
import {
  type ActiveCurtailmentEvent,
  type ActiveCurtailmentTargetSiteCoverage,
  type ActiveCurtailmentUnavailableReasonCount,
  type CurtailmentFailures,
  type CurtailmentHistoryEvent,
  type CurtailmentMode,
  type CurtailmentSubmitValues,
} from "@/protoFleet/api/curtailmentTypes";

import {
  estimatedReductionKwSnapshotKeys,
  hasSnapshotNumber,
  mapCurtailmentPriority,
  mapEditableCurtailmentPriority,
  selectedCountSnapshotKeys,
  wattsPerKilowatt,
} from "@/protoFleet/api/curtailmentUtils";
import {
  CurtailmentSourceActorType,
  CurtailmentTargetPhase,
  type PreviewCurtailmentPlanResponse,
  type CurtailmentEvent as ProtoCurtailmentEvent,
  CurtailmentMode as ProtoCurtailmentMode,
  type SkippedCandidate,
} from "@/protoFleet/api/generated/curtailment/v1/curtailment_pb";
import { getSiteDisplayName, type SiteNameById } from "@/protoFleet/api/siteNames";
import { timestampToDate } from "@/protoFleet/utils/timestamp";

const automationExternalSource = "curtailment_automation";
const automationSourceLabel = "Curtailment automation";
const scheduleSourceLabel = "Schedule";
const failureReasonLabels: Record<string, string> = {
  "curtail telemetry timeout": "no confirmation from telemetry",
  "restore telemetry timeout": "no confirmation from telemetry",
  "transient curtail failure": "connection or command error",
  other: "other reasons",
  unknown: "reason unknown",
};
const unavailableReasonLabels: Record<string, string> = {
  active_event: "in another event",
  authentication_needed: "needs authentication",
  below_candidate_min_power_w: "below power threshold",
  cooldown: "in cooldown",
  curtail_full_unsupported: "full curtailment unsupported",
  maintenance: "in maintenance",
  missing_status: "missing status",
  non_actionable_status: "not ready",
  offline: "offline",
  pairing: "not paired",
  phantom_load_no_hash: "not hashing",
  power_telemetry_unreliable: "unreliable power telemetry",
  reboot_required: "reboot required",
  stale_telemetry: "stale telemetry",
  unreachable_residual_load: "offline",
  unknown: "reason unknown",
  updating: "updating",
};

const skippedContainerReasonLabels: Record<string, string> = {
  container_needs_full_shutdown: "only a full shutdown stops containers",
  // A preview skips only inactive miners with this code.
  non_actionable_status: "already stopped",
};
const maxContainerNames = 3;

interface ObservedPowerSummary {
  observedReductionKw: number;
  remainingPowerKw?: number;
}

interface CurtailmentMapperOptions {
  siteNameById?: SiteNameById;
}

export function timestampToIsoString(timestamp?: Timestamp): string | undefined {
  if (!timestamp) {
    return undefined;
  }

  const date = timestampToDate(timestamp, "exact");
  return Number.isNaN(date.getTime()) ? undefined : date.toISOString();
}

export function getFixedKwTarget(event: ProtoCurtailmentEvent): number | undefined {
  return event.modeParams.case === "fixedKw" ? event.modeParams.value.targetKw : undefined;
}

export function getFixedKwTolerance(event: ProtoCurtailmentEvent): number | undefined {
  return event.modeParams.case === "fixedKw" ? event.modeParams.value.toleranceKw : undefined;
}

function formatPositiveNumberField(value: number | undefined): string {
  if (value === undefined || value <= 0) {
    return "";
  }

  return String(value);
}

function formatNonNegativeNumberField(value: number | undefined): string {
  if (value === undefined || value < 0) {
    return "";
  }

  return String(value);
}

function mapCurtailmentModeToFormValue(event: ProtoCurtailmentEvent): CurtailmentMode {
  return event.mode === ProtoCurtailmentMode.FULL_FLEET ? "fullFleet" : "fixedKwReduction";
}

function mapCurtailmentEventScopeToFormValues(
  event: ProtoCurtailmentEvent,
  options: CurtailmentMapperOptions = {},
):
  | Pick<
      CurtailmentSubmitValues,
      | "scopeType"
      | "scopeId"
      | "siteSelection"
      | "siteId"
      | "siteIds"
      | "siteNamesById"
      | "buildingTargetIds"
      | "rackTargetIds"
      | "groupTargetIds"
      | "deviceIdentifiers"
    >
  | undefined {
  if (event.scopes.length > 0) {
    if (event.scopeSchemaVersion !== curtailmentScopeSchemaVersion) {
      return undefined;
    }

    let scope;
    try {
      scope = parseCurtailmentTerminalScopes(event.scopes);
    } catch {
      return undefined;
    }
    if (scope.type === "building" || scope.type === "rack" || scope.type === "group") {
      return undefined;
    }
    const scopeFields = getCurtailmentScopeFormFields(scope);
    const siteId = scopeFields.siteIds[0] ?? "";
    const siteNamesById = Object.fromEntries(
      scopeFields.siteIds.map((currentSiteId) => [
        currentSiteId,
        getSiteDisplayName(currentSiteId, options.siteNameById),
      ]),
    );
    return {
      ...scopeFields,
      scopeId:
        scope.type === "wholeOrg"
          ? "whole-org"
          : scope.type === "site" && scope.siteIds.length === 1
            ? siteNamesById[siteId]
            : getCurtailmentScopeSummary(scope, { fallbackLabel: "Unknown scope" }),
      siteSelection: scope.type === "wholeOrg" ? "allSites" : scope.type === "site" ? "site" : "none",
      siteId,
      siteNamesById,
    };
  }

  switch (event.scope.case) {
    case "site": {
      const siteId = event.scope.value.siteId.toString();
      return {
        scopeType: "site",
        scopeId: getSiteDisplayName(siteId, options.siteNameById),
        siteSelection: "site",
        siteId,
        siteIds: [siteId],
        siteNamesById: { [siteId]: getSiteDisplayName(siteId, options.siteNameById) },
        buildingTargetIds: [],
        rackTargetIds: [],
        groupTargetIds: [],
        deviceIdentifiers: [],
      };
    }
    case "deviceIdentifiers":
      return {
        scopeType: "explicitMiners",
        scopeId: "explicit-miners",
        siteSelection: "none",
        siteId: "",
        siteIds: [],
        siteNamesById: {},
        buildingTargetIds: [],
        rackTargetIds: [],
        groupTargetIds: [],
        deviceIdentifiers: [...event.scope.value.deviceIdentifiers],
      };
    case "wholeOrg":
    default:
      return {
        scopeType: "wholeOrg",
        scopeId: "whole-org",
        siteSelection: "allSites",
        siteId: "",
        siteIds: [],
        siteNamesById: {},
        buildingTargetIds: [],
        rackTargetIds: [],
        groupTargetIds: [],
        deviceIdentifiers: [],
      };
  }
}

export function mapCurtailmentEventToFormValues(
  event: ProtoCurtailmentEvent,
  options: CurtailmentMapperOptions = {},
): CurtailmentSubmitValues | undefined {
  const fixedKwTarget = getFixedKwTarget(event);
  const fixedKwTolerance = getFixedKwTolerance(event);
  const hasCurtailBatchSize = (event.curtailBatchSize ?? 0) > 0;
  const scopeValues = mapCurtailmentEventScopeToFormValues(event, options);
  if (!scopeValues) {
    return undefined;
  }

  return {
    ...scopeValues,
    responseProfileId: "customPlan",
    curtailmentMode: mapCurtailmentModeToFormValue(event),
    minerSelectionStrategy: "leastEfficientFirst",
    targetKw: fixedKwTarget !== undefined ? String(fixedKwTarget) : "",
    toleranceKw: fixedKwTolerance !== undefined ? String(fixedKwTolerance) : "",
    priority: mapEditableCurtailmentPriority(event.priority),
    minDurationSec: formatPositiveNumberField(event.minCurtailedDurationSec),
    maxDurationSec: formatPositiveNumberField(event.maxDurationSeconds),
    curtailBatchSize: hasCurtailBatchSize ? formatPositiveNumberField(event.curtailBatchSize) : "",
    curtailBatchIntervalSec: hasCurtailBatchSize ? formatNonNegativeNumberField(event.curtailBatchIntervalSec) : "",
    restoreBatchSize: formatPositiveNumberField(event.restoreBatchSize),
    restoreIntervalSec: formatPositiveNumberField(event.restoreBatchIntervalSec),
    facilityFanDeviceIds: event.facilityFanDeviceIds.map((id) => id.toString()),
    fanOffDelaySec: formatNonNegativeNumberField(event.fanOffDelaySec),
    fanRestoreDelaySec: formatNonNegativeNumberField(event.fanRestoreDelaySec),
    reason: event.reason || "Curtailment",
    includeMaintenance: event.includeMaintenance,
    forceIncludeAllPairedMiners: event.forceIncludeAllPairedMiners,
  };
}

function isAutomationExternalSource(externalSource: string): boolean {
  return externalSource === automationExternalSource;
}

// History lists omit external_source, so the actor type is what identifies
// automation and scheduled events there.
function getSourceLabel(event: ProtoCurtailmentEvent): string {
  if (event.sourceActorType === CurtailmentSourceActorType.SCHEDULER) {
    return scheduleSourceLabel;
  }
  const externalSource = event.externalSource.trim();
  if (event.sourceActorType === CurtailmentSourceActorType.AUTOMATION || isAutomationExternalSource(externalSource)) {
    return automationSourceLabel;
  }

  return externalSource || "Manual";
}

function mapTargetSiteCoverage(event: ProtoCurtailmentEvent): ActiveCurtailmentTargetSiteCoverage | undefined {
  const coverage = event.targetSiteCoverage;
  if (!coverage) {
    return undefined;
  }

  return {
    complete: coverage.complete,
    targetCount: coverage.targetCount,
    mappedTargetCount: coverage.mappedTargetCount,
    unknownTargetCount: coverage.unknownTargetCount,
  };
}

export function hasCurtailmentTargetMetrics(event: ProtoCurtailmentEvent): boolean {
  return (
    Boolean(event.targetRollup) ||
    event.targets.length > 0 ||
    hasSnapshotNumber(event, estimatedReductionKwSnapshotKeys) ||
    hasSnapshotNumber(event, selectedCountSnapshotKeys)
  );
}

// A live rollup proves target counts but not estimated kW: active-list rows
// carry rollups while their decision snapshot stays scrubbed, so kW estimates
// need a snapshot number or hydrated target baselines. Target rows alone are
// not enough — baseline_power_w is optional (telemetry gaps at selection), so
// baseline-less targets would sum to a fabricated 0.0 kW estimate.
export function hasCurtailmentEstimatedReductionKw(event: ProtoCurtailmentEvent): boolean {
  return (
    hasSnapshotNumber(event, estimatedReductionKwSnapshotKeys) ||
    event.targets.some((target) => target.baselinePowerW !== undefined)
  );
}

function getObservedPowerSummary(event: ProtoCurtailmentEvent, estimatedReductionKw: number): ObservedPowerSummary {
  let observedPowerTotalW = 0;
  let hasObservedPower = false;

  for (const { observedPowerW } of event.targets) {
    if (observedPowerW !== undefined) {
      hasObservedPower = true;
      observedPowerTotalW += observedPowerW;
    }
  }

  return {
    observedReductionKw: getCurtailmentEventObservedReductionKw(event, estimatedReductionKw),
    remainingPowerKw: hasObservedPower ? observedPowerTotalW / wattsPerKilowatt : undefined,
  };
}

function getUnavailableReasonLabel(reason: string): string {
  const normalizedReason = reason.trim().toLowerCase();
  if (!normalizedReason) {
    return "reason unknown";
  }

  return unavailableReasonLabels[normalizedReason] ?? normalizedReason.replace(/[_-]+/g, " ");
}

function getUnavailableReasonCounts(
  event: ProtoCurtailmentEvent,
): ActiveCurtailmentUnavailableReasonCount[] | undefined {
  const unavailableReasons = event.targetRollup?.unavailableReasons;
  if (!unavailableReasons?.length) {
    return undefined;
  }

  return unavailableReasons
    .filter((reason) => reason.count > 0)
    .map(({ reason, count }) => ({
      label: getUnavailableReasonLabel(reason),
      count,
    }))
    .sort((left, right) => right.count - left.count || left.label.localeCompare(right.label));
}

export function getCurtailmentFailures(event: ProtoCurtailmentEvent): CurtailmentFailures | undefined {
  const rollup = event.targetRollup;
  if (!rollup?.failureCount) {
    return undefined;
  }

  return {
    count: rollup.failureCount,
    reasons: rollup.failureReasons.map(({ phase, reason, count, deviceNames }) => ({
      phase: phase === CurtailmentTargetPhase.RESTORE ? "restore" : "curtail",
      reason: failureReasonLabels[reason] ?? reason,
      count,
      deviceNames,
    })),
  };
}

// Many containers can have the same reason, for example an old controller version.
function listContainersByReason(
  candidates: SkippedCandidate[],
  getReason: (candidate: SkippedCandidate) => string,
): string[] {
  const namesByReason = new Map<string, string[]>();
  for (const candidate of candidates) {
    if (candidate.containerName === "") continue;
    const reason = getReason(candidate);
    namesByReason.set(reason, [...(namesByReason.get(reason) ?? []), candidate.containerName]);
  }
  return Array.from(namesByReason, ([reason, names]) => {
    const containers = formatCurtailmentDeviceNames(names.slice(0, maxContainerNames), names.length);
    return `${containers}: ${reason}`;
  });
}

// One container can use about 1 MW, so a preview names those that do not stop.
export function describeContainersThatDoNotStop({
  skippedCandidates,
  unavailableContainers,
}: PreviewCurtailmentPlanResponse): string[] {
  // These come directly below the count of unavailable miners, which includes them.
  const unavailable = listContainersByReason(unavailableContainers, ({ reason }) => getUnavailableReasonLabel(reason));
  const skipped = listContainersByReason(
    skippedCandidates,
    ({ description, reason }) =>
      description || (skippedContainerReasonLabels[reason] ?? getUnavailableReasonLabel(reason)),
  );
  return [...unavailable, ...skipped.map((text) => `Excludes ${text}`)];
}

export function mapActiveCurtailmentEvent(
  event: ProtoCurtailmentEvent,
  options: CurtailmentMapperOptions = {},
): ActiveCurtailmentEvent {
  const estimatedReductionKw = getCurtailmentEventEstimatedReductionKw(event);
  const observedPowerSummary = getObservedPowerSummary(event, estimatedReductionKw);
  const isAutomationOwned = isAutomationExternalSource(event.externalSource.trim());

  return {
    reason: event.reason || "Curtailment",
    state: mapCurtailmentEventState(event.state),
    scopeLabel: getCurtailmentEventScopeLabel(event, options.siteNameById),
    sourceLabel: getSourceLabel(event),
    isAutomationOwned,
    isScheduleOwned: isAutomationOwned && event.sourceActorType === CurtailmentSourceActorType.SCHEDULER,
    targetSiteCoverage: mapTargetSiteCoverage(event),
    createdAt: timestampToIsoString(event.createdAt),
    scheduledStartAt: timestampToIsoString(event.scheduledStartAt),
    startedAt: timestampToIsoString(event.startedAt),
    endedAt: timestampToIsoString(event.endedAt),
    selectedMiners: getCurtailmentEventLiveTargetCount(event),
    estimatedReductionKw,
    targetKw: getFixedKwTarget(event),
    hasTargetMetrics: hasCurtailmentTargetMetrics(event),
    observedReductionKw: observedPowerSummary.observedReductionKw,
    remainingPowerKw: observedPowerSummary.remainingPowerKw,
    facilityFanDeviceCount: event.facilityFanDeviceIds.length,
    fanOffSentAt: timestampToIsoString(event.fanOffSentAt),
    fanOnSentAt: timestampToIsoString(event.fanOnSentAt),
    fanAirflowReopenedAt: timestampToIsoString(event.fanAirflowReopenedAt),
    fanLastError: event.fanLastError,
    curtailBatchSize: event.curtailBatchSize,
    curtailBatchIntervalSec: event.curtailBatchIntervalSec,
    // Restore displays follow the configured restore_batch_size, which is
    // what the reconciler's restore claims obey (0 = up to the safety limit
    // per wave). effective_batch_size is a start-time stamp of the selected
    // count; all-paired and closed-loop growth leaves it stale, so it must
    // not masquerade as the restore wave size.
    restoreBatchSize: event.restoreBatchSize,
    restoreBatchIntervalSec: event.restoreBatchIntervalSec,
    rollups: getCurtailmentTargetRollups(event),
    unavailableReasonCounts: getUnavailableReasonCounts(event),
    failures: getCurtailmentFailures(event),
  };
}

export function mapCurtailmentHistoryEvent(
  event: ProtoCurtailmentEvent,
  options: CurtailmentMapperOptions = {},
): CurtailmentHistoryEvent {
  return {
    id: event.eventUuid,
    isManageable: mapCurtailmentEventToFormValues(event, options) !== undefined,
    reason: event.reason || "Curtailment",
    state: mapCurtailmentEventState(event.state),
    priority: mapCurtailmentPriority(event.priority),
    scopeLabel: getCurtailmentEventScopeLabel(event, options.siteNameById),
    selectedMiners: getCurtailmentEventSelectedMinerCount(event),
    facilityFanDeviceCount: event.facilityFanDeviceIds.length,
    estimatedReductionKw: getCurtailmentEventEstimatedReductionKw(event),
    targetMetricsAvailable: hasCurtailmentTargetMetrics(event),
    estimatedReductionAvailable: hasCurtailmentEstimatedReductionKw(event),
    targetKw: getFixedKwTarget(event),
    sourceLabel: getSourceLabel(event),
    startedAt: timestampToIsoString(event.startedAt),
    endedAt: timestampToIsoString(event.endedAt),
    scheduledAt: timestampToIsoString(event.scheduledStartAt),
    createdAt: timestampToIsoString(event.createdAt),
  };
}

export function mapActiveCurtailmentHistoryEvent(
  event: ProtoCurtailmentEvent,
  options: CurtailmentMapperOptions = {},
): CurtailmentHistoryEvent {
  const historyEvent = mapCurtailmentHistoryEvent(event, options);

  if (!isActiveCurtailmentEventState(historyEvent.state)) {
    return historyEvent;
  }

  // Injected active rows represent live events, so they share the active
  // card's live target count instead of the snapshot count.
  const activeEvent = mapActiveCurtailmentEvent(event, options);
  return {
    ...historyEvent,
    selectedMiners: activeEvent.selectedMiners,
    displayState: getActiveCurtailmentDisplayState(activeEvent, {
      dispatchStartedAsCurtailing: true,
    }),
  };
}
