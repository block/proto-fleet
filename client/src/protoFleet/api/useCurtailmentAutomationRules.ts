import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { notifyCurtailmentProfilesStale } from "./curtailmentProfileErrors";

import { AutomationResponseProfileRevisionConflictError } from "@/protoFleet/api/automationResponseProfileRevisionConflict";
import { curtailmentClient } from "@/protoFleet/api/clients";
import {
  curtailmentScheduleFromApi,
  curtailmentScheduleToApi,
  describeCurtailmentSchedule,
} from "@/protoFleet/api/curtailmentSchedules";
import type {
  AutomationRule,
  AutomationRuleFormValues,
  ResponseProfile,
  ScheduleRuleFormValues,
} from "@/protoFleet/api/curtailmentTypes";
import {
  type CurtailmentAutomationRule as ApiCurtailmentAutomationRule,
  CreateCurtailmentAutomationRuleRequestSchema,
  CurtailmentAutomationTriggerType,
  DeleteCurtailmentAutomationRuleRequestSchema,
  ListCurtailmentAutomationRulesRequestSchema,
  SetCurtailmentAutomationRuleEnabledRequestSchema,
  UpdateCurtailmentAutomationRuleRequestSchema,
} from "@/protoFleet/api/generated/curtailment/v1/curtailment_pb";
import { assertNotAborted, toError } from "@/protoFleet/api/requestErrors";
import { useAuthErrors } from "@/protoFleet/store";
import { timestampToDate } from "@/protoFleet/utils/timestamp";
import { isAbortError } from "@/shared/utils/abort";

const responseProfileRevisionConflictMessage =
  "curtailment response profile changed before automation rule save; retry";

type UseCurtailmentAutomationRulesOptions = {
  refreshResponseProfiles?: () => Promise<ResponseProfile[]>;
};

export type UseCurtailmentAutomationRulesResult = {
  automationRules: AutomationRule[];
  isLoading: boolean;
  isCreating: boolean;
  updatingRuleIds: ReadonlySet<string>;
  loadError: string | null;
  createError: string | null;
  listAutomationRules: (signal?: AbortSignal) => Promise<AutomationRule[]>;
  createAutomationRule: (values: AutomationRuleFormValues) => Promise<AutomationRule>;
  updateAutomationRule: (ruleId: string, values: AutomationRuleFormValues) => Promise<AutomationRule>;
  createScheduleRule: (values: ScheduleRuleFormValues) => Promise<AutomationRule>;
  updateScheduleRule: (ruleId: string, values: ScheduleRuleFormValues) => Promise<AutomationRule>;
  setAutomationRuleEnabled: (
    ruleId: string,
    enabled: boolean,
    expectedResponseProfileRevision?: string,
  ) => Promise<AutomationRule>;
  deleteAutomationRule: (ruleId: string) => Promise<void>;
};

function getAutomationConditionSummary(sourceName: string): string {
  return sourceName ? `${sourceName} grid signal changes to 0` : "Grid signal changes to 0";
}

function mapApiAutomationRule(rule: ApiCurtailmentAutomationRule, priority: number): AutomationRule {
  const common = {
    id: rule.ruleId.toString(),
    priority,
    name: rule.ruleName,
    responseProfileId: rule.responseProfileId.toString(),
    responseProfileName: rule.responseProfileName,
    enabled: rule.enabled,
    lastError: rule.lastError || undefined,
    bindingStatus: rule.bindingStatus || undefined,
    executionStatus: rule.executionStatus || undefined,
  };
  if (rule.triggerType === CurtailmentAutomationTriggerType.SCHEDULE && rule.schedule) {
    const schedule = curtailmentScheduleFromApi(rule.schedule);
    return {
      ...common,
      conditionType: "schedule",
      conditionSummary: describeCurtailmentSchedule(schedule),
      schedule,
      windowStartAt: rule.windowStartAt ? timestampToDate(rule.windowStartAt, "milliseconds") : undefined,
      windowEndAt: rule.windowEndAt ? timestampToDate(rule.windowEndAt, "milliseconds") : undefined,
    };
  }
  return {
    ...common,
    conditionType: "mqttTriggerTargetOff",
    conditionSummary: getAutomationConditionSummary(rule.mqttSourceName),
    sourceId: rule.mqttSourceId.toString(),
  };
}

function assignRulePriorities(rules: AutomationRule[]): AutomationRule[] {
  return rules.map((rule, index) => ({ ...rule, priority: index + 1 }));
}

function parsePositiveBigIntId(value: string, label: string): bigint {
  const trimmedValue = value.trim();
  if (!/^[1-9]\d*$/.test(trimmedValue)) {
    throw new Error(`Select a valid ${label}.`);
  }

  return BigInt(trimmedValue);
}

function requireResponseProfileRevision(value: string | undefined): string {
  const revision = value?.trim();
  if (!revision) {
    throw new Error("Reload response profiles before saving the automation rule.");
  }
  return revision;
}

function isResponseProfileRevisionConflict(error: unknown): boolean {
  return (
    error instanceof ConnectError &&
    error.code === Code.FailedPrecondition &&
    error.rawMessage === responseProfileRevisionConflictMessage
  );
}

function buildAutomationRulePayload(values: AutomationRuleFormValues) {
  return {
    ruleName: values.name.trim(),
    triggerType: CurtailmentAutomationTriggerType.MQTT,
    mqttSourceId: parsePositiveBigIntId(values.sourceId, "source"),
    responseProfileId: parsePositiveBigIntId(values.responseProfileId, "response profile"),
    expectedResponseProfileRevision: requireResponseProfileRevision(values.responseProfileRevision),
  };
}

function buildScheduleRulePayload(values: ScheduleRuleFormValues) {
  return {
    ruleName: values.name.trim(),
    triggerType: CurtailmentAutomationTriggerType.SCHEDULE,
    schedule: curtailmentScheduleToApi(values.schedule),
    responseProfileId: parsePositiveBigIntId(values.responseProfileId, "response profile"),
    expectedResponseProfileRevision: requireResponseProfileRevision(values.responseProfileRevision),
  };
}

type AutomationRulePayload = ReturnType<typeof buildAutomationRulePayload | typeof buildScheduleRulePayload>;

export default function useCurtailmentAutomationRules(
  enabled = true,
  { refreshResponseProfiles }: UseCurtailmentAutomationRulesOptions = {},
): UseCurtailmentAutomationRulesResult {
  const { handleAuthErrors } = useAuthErrors();
  const [apiRules, setApiRules] = useState<ApiCurtailmentAutomationRule[]>([]);
  const [isLoading, setIsLoading] = useState(enabled);
  const [isCreating, setIsCreating] = useState(false);
  const [updatingRuleIds, setUpdatingRuleIds] = useState<Set<string>>(() => new Set());
  const [loadError, setLoadError] = useState<string | null>(null);
  const [createError, setCreateError] = useState<string | null>(null);
  const hasLoadedRulesRef = useRef(false);

  const automationRules = useMemo(
    () => apiRules.map((rule, index) => mapApiAutomationRule(rule, index + 1)),
    [apiRules],
  );

  const handleFailure = useCallback(
    (error: unknown, fallbackMessage: string): Error => {
      const resolvedError = toError(error, fallbackMessage);
      handleAuthErrors({ error });
      return resolvedError;
    },
    [handleAuthErrors],
  );

  const handleMutationFailure = useCallback(
    async (error: unknown, fallbackMessage: string): Promise<Error> => {
      const resolvedError = handleFailure(error, fallbackMessage);
      if (!isResponseProfileRevisionConflict(error)) {
        return resolvedError;
      }

      let responseProfiles: ResponseProfile[] = [];
      let conflictMessage =
        "This response profile changed in another session. The latest values have been loaded; review the automation before trying again.";
      try {
        if (!refreshResponseProfiles) {
          throw new Error("Response profile refresh is unavailable.");
        }
        responseProfiles = await refreshResponseProfiles();
      } catch {
        conflictMessage = "This response profile changed in another session. Reload the page before trying again.";
      }
      return new AutomationResponseProfileRevisionConflictError(conflictMessage, responseProfiles, error);
    },
    [handleFailure, refreshResponseProfiles],
  );

  const listAutomationRules = useCallback(
    async (signal?: AbortSignal): Promise<AutomationRule[]> => {
      const shouldShowLoading = !hasLoadedRulesRef.current;
      if (shouldShowLoading) {
        setIsLoading(true);
      }

      try {
        assertNotAborted(signal);
        const response = await curtailmentClient.listCurtailmentAutomationRules(
          create(ListCurtailmentAutomationRulesRequestSchema, {}),
          signal ? { signal } : undefined,
        );
        assertNotAborted(signal);

        setApiRules(response.rules);
        hasLoadedRulesRef.current = true;
        setLoadError(null);
        return response.rules.map((rule, index) => mapApiAutomationRule(rule, index + 1));
      } catch (error) {
        if (isAbortError(error, signal)) {
          throw error;
        }

        const resolvedError = handleFailure(error, "Failed to load automation rules.");
        setLoadError(resolvedError.message);
        throw resolvedError;
      } finally {
        if (shouldShowLoading) {
          setIsLoading(false);
        }
      }
    },
    [handleFailure],
  );

  useEffect(() => {
    if (!enabled) {
      return;
    }

    const abortController = new AbortController();
    // eslint-disable-next-line react-hooks/set-state-in-effect -- initial fetch on mount; setState inside async fetch is the external-sync pattern
    void listAutomationRules(abortController.signal).catch(() => {});

    return () => {
      abortController.abort();
    };
  }, [enabled, listAutomationRules]);

  const createRule = useCallback(
    async (buildPayload: () => AutomationRulePayload): Promise<AutomationRule> => {
      setIsCreating(true);
      setCreateError(null);

      try {
        const response = await curtailmentClient.createCurtailmentAutomationRule(
          create(CreateCurtailmentAutomationRuleRequestSchema, {
            ...buildPayload(),
            enabled: true,
          }),
        );
        if (!response.rule) {
          throw new Error("Created automation rule response was missing a rule.");
        }

        const createdRule = response.rule;
        setApiRules((currentRules) => [
          ...currentRules.filter((currentRule) => currentRule.ruleId !== createdRule.ruleId),
          createdRule,
        ]);
        notifyCurtailmentProfilesStale();
        return mapApiAutomationRule(createdRule, apiRules.length + 1);
      } catch (error) {
        const resolvedError = await handleMutationFailure(error, "Failed to create automation rule.");
        setCreateError(resolvedError.message);
        throw resolvedError;
      } finally {
        setIsCreating(false);
      }
    },
    [apiRules.length, handleMutationFailure],
  );

  const updateRule = useCallback(
    async (ruleId: string, buildPayload: () => AutomationRulePayload): Promise<AutomationRule> => {
      setUpdatingRuleIds((currentIds) => new Set(currentIds).add(ruleId));

      try {
        const response = await curtailmentClient.updateCurtailmentAutomationRule(
          create(UpdateCurtailmentAutomationRuleRequestSchema, {
            ruleId: parsePositiveBigIntId(ruleId, "automation rule"),
            ...buildPayload(),
          }),
        );
        if (!response.rule) {
          throw new Error("Updated automation rule response was missing a rule.");
        }

        const updatedRule = response.rule;
        setApiRules((currentRules) =>
          currentRules.map((currentRule) => (currentRule.ruleId === updatedRule.ruleId ? updatedRule : currentRule)),
        );
        const priority = automationRules.find((rule) => rule.id === ruleId)?.priority ?? 0;
        notifyCurtailmentProfilesStale();
        return mapApiAutomationRule(updatedRule, priority);
      } catch (error) {
        const resolvedError = await handleMutationFailure(error, "Failed to update automation rule.");
        throw resolvedError;
      } finally {
        setUpdatingRuleIds((currentIds) => {
          const nextIds = new Set(currentIds);
          nextIds.delete(ruleId);
          return nextIds;
        });
      }
    },
    [automationRules, handleMutationFailure],
  );

  const createAutomationRule = useCallback(
    (values: AutomationRuleFormValues) => createRule(() => buildAutomationRulePayload(values)),
    [createRule],
  );

  const updateAutomationRule = useCallback(
    (ruleId: string, values: AutomationRuleFormValues) => updateRule(ruleId, () => buildAutomationRulePayload(values)),
    [updateRule],
  );

  const createScheduleRule = useCallback(
    (values: ScheduleRuleFormValues) => createRule(() => buildScheduleRulePayload(values)),
    [createRule],
  );

  const updateScheduleRule = useCallback(
    (ruleId: string, values: ScheduleRuleFormValues) => updateRule(ruleId, () => buildScheduleRulePayload(values)),
    [updateRule],
  );

  const setAutomationRuleEnabled = useCallback(
    async (ruleId: string, enabled: boolean, expectedResponseProfileRevision?: string): Promise<AutomationRule> => {
      setUpdatingRuleIds((currentIds) => new Set(currentIds).add(ruleId));

      try {
        const response = await curtailmentClient.setCurtailmentAutomationRuleEnabled(
          create(SetCurtailmentAutomationRuleEnabledRequestSchema, {
            ruleId: parsePositiveBigIntId(ruleId, "automation rule"),
            enabled,
            expectedResponseProfileRevision: enabled
              ? requireResponseProfileRevision(expectedResponseProfileRevision)
              : "",
          }),
        );
        if (!response.rule) {
          throw new Error("Updated automation rule response was missing a rule.");
        }

        const updatedRule = response.rule;
        setApiRules((currentRules) =>
          currentRules.map((currentRule) => (currentRule.ruleId === updatedRule.ruleId ? updatedRule : currentRule)),
        );
        const priority = automationRules.find((rule) => rule.id === ruleId)?.priority ?? 0;
        notifyCurtailmentProfilesStale();
        return mapApiAutomationRule(updatedRule, priority);
      } catch (error) {
        const resolvedError = await handleMutationFailure(error, "Failed to update automation rule.");
        throw resolvedError;
      } finally {
        setUpdatingRuleIds((currentIds) => {
          const nextIds = new Set(currentIds);
          nextIds.delete(ruleId);
          return nextIds;
        });
      }
    },
    [automationRules, handleMutationFailure],
  );

  const deleteAutomationRule = useCallback(
    async (ruleId: string): Promise<void> => {
      setUpdatingRuleIds((currentIds) => new Set(currentIds).add(ruleId));

      try {
        await curtailmentClient.deleteCurtailmentAutomationRule(
          create(DeleteCurtailmentAutomationRuleRequestSchema, {
            ruleId: parsePositiveBigIntId(ruleId, "automation rule"),
          }),
        );
        setApiRules((currentRules) => currentRules.filter((currentRule) => currentRule.ruleId.toString() !== ruleId));
        notifyCurtailmentProfilesStale();
      } catch (error) {
        throw handleFailure(error, "Failed to delete automation rule.");
      } finally {
        setUpdatingRuleIds((currentIds) => {
          const nextIds = new Set(currentIds);
          nextIds.delete(ruleId);
          return nextIds;
        });
      }
    },
    [handleFailure],
  );

  return useMemo(
    () => ({
      automationRules: assignRulePriorities(automationRules),
      isLoading: enabled ? isLoading : false,
      isCreating,
      updatingRuleIds,
      loadError,
      createError,
      listAutomationRules,
      createAutomationRule,
      updateAutomationRule,
      createScheduleRule,
      updateScheduleRule,
      setAutomationRuleEnabled,
      deleteAutomationRule,
    }),
    [
      automationRules,
      enabled,
      isLoading,
      isCreating,
      updatingRuleIds,
      loadError,
      createError,
      listAutomationRules,
      createAutomationRule,
      updateAutomationRule,
      createScheduleRule,
      updateScheduleRule,
      setAutomationRuleEnabled,
      deleteAutomationRule,
    ],
  );
}
