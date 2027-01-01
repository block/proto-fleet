import { useEffect, useMemo, useRef, useState } from "react";
import { create, toJsonString } from "@bufbuild/protobuf";

import { curtailmentClient } from "@/protoFleet/api/clients";
import { formatCurtailmentDuration, formatCurtailmentPlanScopeLabel } from "@/protoFleet/api/curtailmentDisplayUtils";
import { describeContainersThatDoNotStop } from "@/protoFleet/api/curtailmentMappers";
import { curtailmentNumericFieldLimits } from "@/protoFleet/api/curtailmentNumericFields";
import {
  isResponseProfileExecutionConflict,
  notifyCurtailmentProfilesStale,
  responseProfileExecutionConflictMessage,
} from "@/protoFleet/api/curtailmentProfileErrors";
import {
  buildForceInclusionFields,
  curtailmentExecutionSchemaVersion,
  getResponseProfileExecutionFields,
} from "@/protoFleet/api/curtailmentRequestBuilders";
import { buildCurtailmentScopes, curtailmentScopeSchemaVersion } from "@/protoFleet/api/curtailmentScopes";
import type { CurtailmentFormValues, CurtailmentPlanPreview } from "@/protoFleet/api/curtailmentTypes";
import { toApiCurtailmentPriority } from "@/protoFleet/api/curtailmentUtils";
import {
  CurtailmentMode,
  FixedKwParamsSchema,
  type PreviewCurtailmentPlanRequest,
  PreviewCurtailmentPlanRequestSchema,
  type PreviewCurtailmentPlanResponse,
} from "@/protoFleet/api/generated/curtailment/v1/curtailment_pb";
import { getErrorMessage } from "@/protoFleet/api/getErrorMessage";
import { useAuthErrors } from "@/protoFleet/store";

interface UseCurtailmentPlanPreviewOptions {
  open: boolean;
  values: CurtailmentFormValues;
  disabled?: boolean;
  debounceMs?: number;
  refreshIntervalMs?: number;
}

type CurtailmentPlanPreviewRequestValues = Pick<
  CurtailmentFormValues,
  | "scopeType"
  | "scopeId"
  | "siteSelection"
  | "siteId"
  | "siteIds"
  | "buildingTargetIds"
  | "rackTargetIds"
  | "groupTargetIds"
  | "deviceIdentifiers"
  | "minerSelectionMode"
  | "responseProfileId"
  | "responseProfileRevision"
  | "curtailmentMode"
  | "targetKw"
  | "toleranceKw"
  | "priority"
  | "postEventCooldownSec"
  | "includeMaintenance"
  | "forceIncludeAllPairedMiners"
>;

interface CurtailmentPlanPreviewResult {
  preview?: CurtailmentPlanPreview;
  previewError?: string;
  // The request succeeded, but nothing can stop. `previewError` tells why.
  isPreviewEmpty?: boolean;
  isPreviewLoading: boolean;
}

interface CurtailmentPlanPreviewState {
  response?: PreviewCurtailmentPlanResponse;
  responseRequestKey?: string;
  responseRequestValues?: CurtailmentPlanPreviewRequestValues;
  previewError?: string;
  isPreviewEmpty?: boolean;
  isPreviewLoading: boolean;
  requestKey?: string;
}

const emptyPreviewResult: CurtailmentPlanPreviewResult = {
  preview: undefined,
  previewError: undefined,
  isPreviewLoading: false,
};

const emptyPreviewState: CurtailmentPlanPreviewState = {
  response: undefined,
  responseRequestKey: undefined,
  responseRequestValues: undefined,
  previewError: undefined,
  isPreviewLoading: false,
  requestKey: undefined,
};

interface CurtailmentPlanPreviewSource {
  selectedMinerCount: number;
  facilityFanDeviceCount?: number;
  unavailableMinerCount?: number;
  containerNotes?: string[];
  targetKw?: number;
  estimatedReductionKw: number;
}

function getEmptyPreviewError(response: PreviewCurtailmentPlanResponse): string {
  return ["No miners match this curtailment", ...describeContainersThatDoNotStop(response)]
    .map((sentence) => `${sentence}.`)
    .join(" ");
}

function parseNumber(value: string | undefined, isValid: (value: number) => boolean): number | undefined {
  const trimmed = value?.trim() ?? "";
  if (trimmed === "") {
    return undefined;
  }

  const parsed = Number(trimmed);
  return Number.isFinite(parsed) && isValid(parsed) ? parsed : undefined;
}

function parsePositiveNumber(value: string): number | undefined {
  return parseNumber(value, (parsed) => parsed > 0);
}

function parseNonNegativeNumber(value: string): number | undefined {
  return parseNumber(value, (parsed) => parsed >= 0);
}

function parsePositiveInteger(value: string): number | undefined {
  return parseNumber(value, (parsed) => parsed > 0 && Number.isInteger(parsed));
}

function parseNonNegativeInteger(value: string): number | undefined {
  return parseNumber(value, (parsed) => parsed >= 0 && Number.isInteger(parsed));
}

function cloneRequestValues(values: CurtailmentPlanPreviewRequestValues): CurtailmentPlanPreviewRequestValues {
  return {
    ...values,
    siteIds: values.siteIds ? [...values.siteIds] : undefined,
    buildingTargetIds: values.buildingTargetIds ? [...values.buildingTargetIds] : undefined,
    rackTargetIds: values.rackTargetIds ? [...values.rackTargetIds] : undefined,
    groupTargetIds: values.groupTargetIds ? [...values.groupTargetIds] : undefined,
    deviceIdentifiers: [...values.deviceIdentifiers],
  };
}

function hasPreviewTargets(response: PreviewCurtailmentPlanResponse): boolean {
  return response.candidates.length > 0 || response.policyTargetCount > 0;
}

export function buildPreviewCurtailmentPlanRequest(
  values: CurtailmentPlanPreviewRequestValues,
): PreviewCurtailmentPlanRequest | undefined {
  const scopes = buildCurtailmentScopes(values);
  const responseProfileExecutionFields = getResponseProfileExecutionFields(values);

  if (scopes === undefined || responseProfileExecutionFields === undefined) {
    return undefined;
  }
  const postEventCooldownSec = parseNonNegativeInteger(values.postEventCooldownSec ?? "");
  if (postEventCooldownSec !== undefined && postEventCooldownSec > curtailmentNumericFieldLimits.postEventCooldownSec) {
    return undefined;
  }
  if (values.curtailmentMode === "fullFleet") {
    // Mirror the Start request builder so preview counts match what a
    // subsequent Start will actually target.
    return create(PreviewCurtailmentPlanRequestSchema, {
      scopes,
      scopeSchemaVersion: curtailmentScopeSchemaVersion,
      executionSchemaVersion: curtailmentExecutionSchemaVersion,
      ...responseProfileExecutionFields,
      mode: CurtailmentMode.FULL_FLEET,
      priority: toApiCurtailmentPriority(values.priority),
      postEventCooldownSec,
      ...buildForceInclusionFields(values),
    });
  }

  const targetKw = parsePositiveNumber(values.targetKw);

  if (targetKw === undefined) {
    return undefined;
  }

  return create(PreviewCurtailmentPlanRequestSchema, {
    scopes,
    scopeSchemaVersion: curtailmentScopeSchemaVersion,
    executionSchemaVersion: curtailmentExecutionSchemaVersion,
    ...responseProfileExecutionFields,
    mode: CurtailmentMode.FIXED_KW,
    priority: toApiCurtailmentPriority(values.priority),
    postEventCooldownSec,
    modeParams: {
      case: "fixedKw",
      value: create(FixedKwParamsSchema, {
        targetKw,
        toleranceKw: parseNonNegativeNumber(values.toleranceKw),
      }),
    },
    ...buildForceInclusionFields(values),
  });
}

function formatDurationWithInfrastructureDelay(
  minerDurationSec: number | undefined,
  infrastructureDelaySec: number,
): string {
  if (minerDurationSec !== undefined) {
    return formatCurtailmentDuration(minerDurationSec + infrastructureDelaySec, { style: "estimate" });
  }

  if (infrastructureDelaySec === 0) {
    return "Server default";
  }

  return `Server default + ${formatCurtailmentDuration(infrastructureDelaySec, { style: "estimate", approximate: false })}`;
}

function facilityFanDelaySeconds(
  facilityFanDeviceIds: CurtailmentFormValues["facilityFanDeviceIds"],
  delaySecValue: string | undefined,
): number {
  if ((facilityFanDeviceIds?.length ?? 0) === 0) {
    return 0;
  }

  return parseNonNegativeInteger(delaySecValue ?? "") ?? 0;
}

function estimateConfiguredBatchDurationSeconds(
  batchSizeValue: string,
  intervalSecValue: string,
  selectedMinerCount: number,
): number | undefined {
  const batchSize = parsePositiveInteger(batchSizeValue);
  const intervalSec = parseNonNegativeInteger(intervalSecValue);

  if (batchSize === undefined || intervalSec === undefined) {
    return undefined;
  }

  return estimateBatchDurationSeconds(batchSize, intervalSec, selectedMinerCount);
}

function estimateBatchDurationSeconds(batchSize: number, intervalSec: number, selectedMinerCount: number): number {
  const batchCount = Math.ceil(selectedMinerCount / batchSize);
  return Math.max(batchCount - 1, 0) * intervalSec;
}

function estimateCurtailDuration(values: CurtailmentFormValues, selectedMinerCount: number): string {
  const minerDurationSec = estimateConfiguredBatchDurationSeconds(
    values.curtailBatchSize,
    values.curtailBatchIntervalSec,
    selectedMinerCount,
  );
  const infrastructureDelaySec = facilityFanDelaySeconds(values.facilityFanDeviceIds, values.fanOffDelaySec);

  return formatDurationWithInfrastructureDelay(minerDurationSec, infrastructureDelaySec);
}

function estimateRestoreDuration(values: CurtailmentFormValues, selectedMinerCount: number): string {
  const batchSize = parseNonNegativeInteger(values.restoreBatchSize) ?? 0;
  const intervalSec = parseNonNegativeInteger(values.restoreIntervalSec) ?? 0;
  const infrastructureDelaySec = facilityFanDelaySeconds(values.facilityFanDeviceIds, values.fanRestoreDelaySec);
  if (intervalSec === 0) {
    return formatCurtailmentDuration(infrastructureDelaySec, { style: "estimate" });
  }
  const effectiveBatchSize = batchSize === 0 ? curtailmentNumericFieldLimits.restoreBatchSize : batchSize;
  const minerDurationSec = estimateBatchDurationSeconds(effectiveBatchSize, intervalSec, selectedMinerCount);
  return formatCurtailmentDuration(minerDurationSec + infrastructureDelaySec, { style: "estimate" });
}

export function createCurtailmentPlanPreview(
  values: CurtailmentFormValues,
  source: CurtailmentPlanPreviewSource,
): CurtailmentPlanPreview {
  const selectedMinerCount = Number.isFinite(source.selectedMinerCount) ? source.selectedMinerCount : 0;
  const facilityFanDeviceCount =
    source.facilityFanDeviceCount !== undefined && Number.isFinite(source.facilityFanDeviceCount)
      ? source.facilityFanDeviceCount
      : (values.facilityFanDeviceIds?.length ?? 0);
  const fallbackTargetKw =
    values.curtailmentMode === "fullFleet" && Number.isFinite(source.estimatedReductionKw)
      ? source.estimatedReductionKw
      : (parsePositiveNumber(values.targetKw) ?? 0);
  const targetKw =
    source.targetKw !== undefined && Number.isFinite(source.targetKw) ? source.targetKw : fallbackTargetKw;
  const estimatedReductionKw = Number.isFinite(source.estimatedReductionKw) ? source.estimatedReductionKw : targetKw;

  return {
    selectedMinerCount,
    facilityFanDeviceCount,
    unavailableMinerCount:
      source.unavailableMinerCount !== undefined && Number.isFinite(source.unavailableMinerCount)
        ? source.unavailableMinerCount
        : undefined,
    containerNotes: source.containerNotes,
    targetKw,
    estimatedReductionKw,
    curtailEstimate: estimateCurtailDuration(values, selectedMinerCount),
    restoreEstimate: estimateRestoreDuration(values, selectedMinerCount),
    scopeLabel: formatCurtailmentPlanScopeLabel(values),
  };
}

function toCurtailmentPlanPreview(
  response: PreviewCurtailmentPlanResponse,
  values: CurtailmentFormValues,
): CurtailmentPlanPreview {
  const fixedKw = response.modeParams.case === "fixedKw" ? response.modeParams.value : undefined;
  const targetKw =
    fixedKw?.targetKw ??
    (values.curtailmentMode === "fullFleet" && Number.isFinite(response.estimatedReductionKw)
      ? response.estimatedReductionKw
      : undefined);

  return createCurtailmentPlanPreview(values, {
    selectedMinerCount: response.policyTargetCount > 0 ? response.policyTargetCount : response.candidates.length,
    unavailableMinerCount: response.unavailableTargetCount,
    containerNotes: describeContainersThatDoNotStop(response),
    targetKw,
    estimatedReductionKw: response.estimatedReductionKw,
  });
}

export function useCurtailmentPlanPreview({
  open,
  values,
  disabled = false,
  debounceMs = 300,
  refreshIntervalMs = 10_000,
}: UseCurtailmentPlanPreviewOptions): CurtailmentPlanPreviewResult {
  const { handleAuthErrors } = useAuthErrors();
  const [state, setState] = useState<CurtailmentPlanPreviewState>(emptyPreviewState);
  const requestGenerationRef = useRef(0);
  const requestValues = useMemo<CurtailmentPlanPreviewRequestValues>(
    () => ({
      scopeType: values.scopeType,
      scopeId: values.scopeId,
      siteSelection: values.siteSelection,
      siteId: values.siteId,
      siteIds: values.siteIds,
      buildingTargetIds: values.buildingTargetIds,
      rackTargetIds: values.rackTargetIds,
      groupTargetIds: values.groupTargetIds,
      deviceIdentifiers: values.deviceIdentifiers,
      minerSelectionMode: values.minerSelectionMode,
      responseProfileId: values.responseProfileId,
      responseProfileRevision: values.responseProfileRevision,
      curtailmentMode: values.curtailmentMode,
      targetKw: values.targetKw,
      toleranceKw: values.toleranceKw,
      priority: values.priority,
      postEventCooldownSec: values.postEventCooldownSec,
      includeMaintenance: values.includeMaintenance,
      forceIncludeAllPairedMiners: values.forceIncludeAllPairedMiners,
    }),
    [
      values.buildingTargetIds,
      values.deviceIdentifiers,
      values.groupTargetIds,
      values.minerSelectionMode,
      values.responseProfileId,
      values.responseProfileRevision,
      values.curtailmentMode,
      values.includeMaintenance,
      values.forceIncludeAllPairedMiners,
      values.priority,
      values.postEventCooldownSec,
      values.rackTargetIds,
      values.scopeId,
      values.siteSelection,
      values.siteId,
      values.siteIds,
      values.scopeType,
      values.targetKw,
      values.toleranceKw,
    ],
  );
  const requestState = useMemo(() => {
    const request = buildPreviewCurtailmentPlanRequest(requestValues);

    return request === undefined
      ? undefined
      : {
          request,
          requestKey: toJsonString(PreviewCurtailmentPlanRequestSchema, request),
        };
  }, [requestValues]);

  useEffect(() => {
    if (!open || disabled) {
      return;
    }

    if (requestState === undefined) {
      return;
    }

    let isActive = true;
    const abortController = new AbortController();
    const timeoutId = setTimeout(() => {
      const requestGeneration = requestGenerationRef.current + 1;
      requestGenerationRef.current = requestGeneration;
      setState((current) => ({
        ...current,
        previewError: undefined,
        isPreviewEmpty: undefined,
        isPreviewLoading: true,
        requestKey: requestState.requestKey,
      }));

      void curtailmentClient
        .previewCurtailmentPlan(requestState.request, { signal: abortController.signal })
        .then((response) => {
          if (!isActive || requestGeneration !== requestGenerationRef.current) {
            return;
          }

          if (!hasPreviewTargets(response)) {
            setState({
              response: undefined,
              responseRequestKey: undefined,
              responseRequestValues: undefined,
              previewError: getEmptyPreviewError(response),
              isPreviewEmpty: true,
              isPreviewLoading: false,
              requestKey: requestState.requestKey,
            });
            return;
          }

          setState({
            response,
            responseRequestKey: requestState.requestKey,
            responseRequestValues: cloneRequestValues(requestValues),
            previewError: undefined,
            isPreviewLoading: false,
            requestKey: requestState.requestKey,
          });
        })
        .catch((error) => {
          if (!isActive || requestGeneration !== requestGenerationRef.current) {
            return;
          }

          if (isResponseProfileExecutionConflict(error)) notifyCurtailmentProfilesStale();
          handleAuthErrors({
            error,
            onError: (err) => {
              if (!isActive || requestGeneration !== requestGenerationRef.current) {
                return;
              }

              setState({
                response: undefined,
                responseRequestKey: undefined,
                responseRequestValues: undefined,
                previewError: isResponseProfileExecutionConflict(error)
                  ? responseProfileExecutionConflictMessage
                  : getErrorMessage(err, "Preview is unavailable."),
                isPreviewLoading: false,
                requestKey: requestState.requestKey,
              });
            },
          });
        });
    }, debounceMs);

    return () => {
      isActive = false;
      clearTimeout(timeoutId);
      abortController.abort();
    };
  }, [debounceMs, disabled, handleAuthErrors, open, requestState, requestValues]);

  useEffect(() => {
    if (!open || disabled || refreshIntervalMs <= 0 || requestState === undefined) {
      return;
    }

    let isActive = true;
    let refreshInFlight = false;
    const abortControllers = new Set<AbortController>();
    const intervalId = setInterval(() => {
      if (refreshInFlight) {
        return;
      }

      refreshInFlight = true;
      const requestGeneration = requestGenerationRef.current + 1;
      requestGenerationRef.current = requestGeneration;
      const abortController = new AbortController();
      abortControllers.add(abortController);

      void curtailmentClient
        .previewCurtailmentPlan(requestState.request, { signal: abortController.signal })
        .then((response) => {
          if (!isActive || requestGeneration !== requestGenerationRef.current) {
            return;
          }

          if (!hasPreviewTargets(response)) {
            setState({
              response: undefined,
              responseRequestKey: undefined,
              responseRequestValues: undefined,
              previewError: getEmptyPreviewError(response),
              isPreviewEmpty: true,
              isPreviewLoading: false,
              requestKey: requestState.requestKey,
            });
            return;
          }

          setState({
            response,
            responseRequestKey: requestState.requestKey,
            responseRequestValues: cloneRequestValues(requestValues),
            previewError: undefined,
            isPreviewLoading: false,
            requestKey: requestState.requestKey,
          });
        })
        .catch((error) => {
          if (!isActive || requestGeneration !== requestGenerationRef.current) {
            return;
          }

          if (isResponseProfileExecutionConflict(error)) notifyCurtailmentProfilesStale();
          handleAuthErrors({
            error,
            onError: (err) => {
              if (!isActive || requestGeneration !== requestGenerationRef.current) {
                return;
              }

              setState({
                response: undefined,
                responseRequestKey: undefined,
                responseRequestValues: undefined,
                previewError: isResponseProfileExecutionConflict(error)
                  ? responseProfileExecutionConflictMessage
                  : getErrorMessage(err, "Preview is unavailable."),
                isPreviewLoading: false,
                requestKey: requestState.requestKey,
              });
            },
          });
        })
        .finally(() => {
          refreshInFlight = false;
          abortControllers.delete(abortController);
        });
    }, refreshIntervalMs);

    return () => {
      isActive = false;
      clearInterval(intervalId);
      abortControllers.forEach((abortController) => abortController.abort());
      abortControllers.clear();
    };
  }, [disabled, handleAuthErrors, open, refreshIntervalMs, requestState, requestValues]);

  if (!open || disabled) {
    return emptyPreviewResult;
  }

  const hasCurrentResponse = requestState !== undefined && state.responseRequestKey === requestState.requestKey;
  const hasCurrentPreviewState = requestState !== undefined && state.requestKey === requestState.requestKey;
  const isCurrentPreviewLoading = requestState !== undefined && (!hasCurrentPreviewState || state.isPreviewLoading);
  const renderableResponse = hasCurrentResponse ? state.response : undefined;
  const previewValues =
    hasCurrentResponse || state.responseRequestValues === undefined
      ? values
      : { ...values, ...state.responseRequestValues };

  return {
    preview: renderableResponse !== undefined ? toCurtailmentPlanPreview(renderableResponse, previewValues) : undefined,
    previewError: hasCurrentPreviewState ? state.previewError : undefined,
    isPreviewEmpty: hasCurrentPreviewState ? state.isPreviewEmpty : undefined,
    isPreviewLoading: isCurrentPreviewLoading,
  };
}
