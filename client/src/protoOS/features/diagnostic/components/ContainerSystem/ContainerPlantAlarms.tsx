import { useState } from "react";
import clsx from "clsx";
import { ALARM_MUTE_OUTCOME_UNKNOWN, ALARM_RESET_OUTCOME_UNKNOWN } from "@/protoOS/api/adapters/alarmMessages";
import type { AdapterRequestOptions, ContainerSettings } from "@/protoOS/api/adapters/types";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import {
  acknowledgedOutcome,
  type PlantAlarmOutcome,
  setPlantAlarmOutcome,
  usePlantAlarmReadback,
} from "@/protoOS/features/containerHome/hooks/usePlantAlarmOutcome";
import { alarmKey, useAlarmFirstSeen } from "@/protoOS/features/containerHome/utils/alarmFirstSeen";
import {
  type AlarmAction,
  alarmActionAvailability,
  hasAlarmEvidence,
  PLANT_OBSERVATION_STALE_MS,
} from "@/protoOS/features/containerHome/utils/plantAlarms";
import { observationState } from "@/protoOS/features/diagnostic/components/DiagnosticView/controllerObservation";
import type { PlantAlarm } from "@/protoOS/store/contract";
import { useAuthRetry } from "@/protoOS/store/hooks/useAuthRetry";
import useMinerStore from "@/protoOS/store/useMinerStore";
import Button, { variants } from "@/shared/components/Button";
import Dialog from "@/shared/components/Dialog";
import StatusCircle, { type StatusCircleProps } from "@/shared/components/StatusCircle";
import { useNow } from "@/shared/hooks/useNow";
import { getRelativeTimeFromEpoch } from "@/shared/utils/datetime";
import { withDeadline } from "@/shared/utils/withDeadline";

const WRITE_TIMEOUT_MS = 30_000;

const COPY: Record<AlarmAction, { button: string; title: string; subtitle: string; unknown: string; sent: string }> = {
  mute: {
    button: "Mute buzzer",
    title: "Mute alarm buzzer?",
    subtitle:
      "Silences the alarm buzzer. Alarms stay active until their cause clears. Muting does not fix or clear a hardware fault.",
    unknown: ALARM_MUTE_OUTCOME_UNKNOWN,
    sent: "Mute",
  },
  reset: {
    button: "Reset alarms",
    title: "Reset alarms?",
    subtitle:
      "Asks the controller to clear latched alarms. An alarm whose cause is still present stays active. Resetting does not fix or clear a hardware fault.",
    unknown: ALARM_RESET_OUTCOME_UNKNOWN,
    sent: "Reset",
  },
};

const SEVERITY: Record<
  PlantAlarm["severity"],
  { label: string; status: StatusCircleProps["status"]; className: string }
> = {
  critical: { label: "Critical", status: "error", className: "text-text-critical" },
  error: { label: "Error", status: "error", className: "text-text-critical" },
  warning: { label: "Warning", status: "warning", className: "text-intent-warning-fill" },
  info: { label: "Info", status: "pending", className: "text-text-primary" },
  unknown: { label: "Severity unknown", status: "inactive", className: "text-text-primary-70" },
};

const BUZZER_OFF_LABEL = "Buzzer off";
const formatSeenAt = (atMs: number) =>
  new Date(atMs).toLocaleString(undefined, {
    month: "short",
    day: "numeric",
    hour: "numeric",
    minute: "2-digit",
    second: "2-digit",
  });

const failure = (action: AlarmAction, error: unknown): Extract<PlantAlarmOutcome, { phase: "failed" }> => {
  const failed = error as
    { message?: string; writeOutcome?: "refused" | "unknown"; status?: number; error?: { code?: number } } | undefined;
  if (failed?.writeOutcome === "refused" && failed.message) {
    return { phase: "failed", action, kind: "refused", message: failed.message };
  }
  // The request never reached the controller: authentication failed before any command was processed.
  if (failed?.status === 401 || failed?.error?.code === 16) {
    return {
      phase: "failed",
      action,
      kind: "refused",
      message: "Sign in again before trying again. The alarm state was not changed.",
    };
  }
  // Anything else (timeout, dropped connection) may have reached the PLC.
  return { phase: "failed", action, kind: "unknown", message: COPY[action].unknown };
};

interface ContainerPlantAlarmsProps {
  settings: Pick<ContainerSettings, "alarmMute" | "alarmReset">;
}

/**
 * The Systems page Alarms section: the active plant alarms and the mute and reset commands. A
 * command's progress and result are the app-level toast's; this section only shows the state.
 */
export default function ContainerPlantAlarms({ settings }: ContainerPlantAlarmsProps) {
  const { adapter, isFleetHosted } = useMinerHosting();
  const authRetry = useAuthRetry();
  // Keeps the alarm ages and the readback window current between polls.
  const nowMs = useNow(1_000);
  const [confirming, setConfirming] = useState<{ action: AlarmAction; generation: number }>();
  // The outcome outlives this section, and an in-flight write is never aborted, so its result is
  // still recorded after the section closes. The app-level command tracking re-reads the controller,
  // settles the result, and reports progress in a toast; this section only shows the state.
  const { outcome, readback, plant } = usePlantAlarmReadback(nowMs);
  const waiting = readback?.state === "waiting";
  const sendingAction = outcome?.phase === "sending" ? outcome.action : undefined;
  const sending = sendingAction !== undefined;

  const send = async (action: AlarmAction, generation: number) => {
    if (useMinerStore.getState().connectionGeneration !== generation) return;
    const write = action === "mute" ? adapter?.muteContainerAlarm : adapter?.resetContainerAlarm;
    if (!adapter || !write) return;
    const controller = new AbortController();
    setPlantAlarmOutcome(generation, { phase: "sending", action });
    const isCurrent = () => useMinerStore.getState().connectionGeneration === generation;
    let failed: unknown;
    let accepted = false;
    try {
      // One command. Only an authentication rejection, which the controller never processed, is
      // re-sent after the token refresh; a timeout or any other failure is an unknown outcome.
      await withDeadline(
        () =>
          authRetry({
            signal: controller.signal,
            shouldRetry: () => isCurrent() && !controller.signal.aborted,
            request: (params: AdapterRequestOptions) => write.call(adapter, params),
            onSuccess: () => {
              accepted = true;
            },
            onError: (error) => {
              failed = error;
            },
          }),
        controller,
        WRITE_TIMEOUT_MS,
      );
    } catch (error) {
      failed = error;
    }
    if (!isCurrent()) return;
    setPlantAlarmOutcome(
      generation,
      // The readback baseline is taken at acknowledgement, not when the operator confirmed.
      accepted && !failed ? acknowledgedOutcome(action) : failure(action, failed),
    );
  };

  const evidence = hasAlarmEvidence(plant);
  const observed = observationState(
    { freshness: "fresh", observedAtMs: plant?.observedAtMs },
    nowMs,
    PLANT_OBSERVATION_STALE_MS,
  );
  const alarms = plant?.alarms ?? [];
  const deviceId = useMinerStore((state) => state.systemInfo.data?.identity.deviceId);
  const firstSeen = useAlarmFirstSeen(deviceId, plant?.alarms);
  // Mute is a pulse on the controller; there is no unmute. Once the buzzer is silent the action is spent.
  const buzzerOff = plant?.buzzerActive === false;
  // A controller that cannot reset alarms (real CT1 hardware) simply has no Reset button.
  const offered = settings.alarmReset === true ? (["mute", "reset"] as const) : (["mute"] as const);
  const actions = offered.map((action) => ({
    action,
    availability: alarmActionAvailability(action, { settings, plant, adapter, isFleetHosted }),
  }));
  // Reasons sit under the whole button row, so a reason shared by both actions shows once.
  const unavailableReasons = [
    ...new Set(actions.flatMap(({ availability }) => (availability.available ? [] : [availability.reason]))),
  ];

  const dialog = confirming ? (
    <Dialog
      title={COPY[confirming.action].title}
      subtitle={COPY[confirming.action].subtitle}
      manageFocus
      preventScroll
      onDismiss={() => setConfirming(undefined)}
      buttons={[
        { text: "Cancel", variant: variants.secondary, onClick: () => setConfirming(undefined) },
        {
          text: COPY[confirming.action].button,
          variant: variants.primary,
          onClick: () => {
            const { action, generation } = confirming;
            setConfirming(undefined);
            void send(action, generation);
          },
        },
      ]}
    />
  ) : null;

  const emptyMessage =
    alarms.length > 0
      ? undefined
      : plant?.alarmActive === true || plant?.criticalAlarmActive === true
        ? "The controller reports an active alarm but does not list it."
        : plant?.alarmActive === false
          ? "No active alarms."
          : "Alarm state not reported.";
  const actionButtons = evidence ? (
    <div className="space-y-2">
      <div className="flex flex-wrap gap-2">
        {actions.map(({ action, availability }) => (
          <Button
            key={action}
            variant="secondary"
            size="compact"
            text={action === "mute" && buzzerOff ? BUZZER_OFF_LABEL : COPY[action].button}
            loading={sendingAction === action}
            disabled={!availability.available || sending || waiting || (action === "mute" && buzzerOff)}
            onClick={() => setConfirming({ action, generation: useMinerStore.getState().connectionGeneration })}
          />
        ))}
      </div>
      {unavailableReasons.map((reason) => (
        <p key={reason} className="text-200 text-text-primary-70">
          {reason}
        </p>
      ))}
    </div>
  ) : null;

  // A clear state is only as current as the sample behind it: a poll can succeed with an old
  // observation, or one with no usable time, so the qualifier stays in every state.
  const freshnessNote =
    observed === "stale"
      ? "The latest report is stale."
      : observed === "unknown"
        ? "The latest report's age is unknown."
        : undefined;
  // With nothing active and nothing to act on, the card is just the quiet state.
  if (alarms.length === 0 && !evidence) {
    return (
      <section
        aria-label="Container alarms"
        className="flex min-h-24 flex-col items-center justify-center gap-2 text-center"
      >
        <p className="text-emphasis-300 text-text-primary">{emptyMessage?.replace(/\.$/, "")}</p>
        {freshnessNote ? (
          <p className="text-300 text-text-primary-70" data-observation={observed}>
            {freshnessNote}
          </p>
        ) : null}
        {dialog}
      </section>
    );
  }
  const headerCell = "px-3 py-2 text-left font-normal text-text-primary-70";
  const cell = "px-3 py-3 align-middle";
  return (
    <section aria-label="Container alarms" className="space-y-4">
      <div className="flex flex-col gap-4 laptop:flex-row laptop:items-start laptop:justify-between">
        <div className="min-w-0">
          <h3 className="text-emphasis-300">Active plant alarms</h3>
          <p className="text-300 text-text-primary-70" data-observation={observed}>
            An alarm clears here only after a fresh observation reports its condition ended.
            {freshnessNote ? ` ${freshnessNote}` : ""}
          </p>
        </div>
        <div className="flex shrink-0 flex-wrap items-center gap-x-6 gap-y-3">{actionButtons}</div>
      </div>
      {alarms.length > 0 ? (
        <div className="-mx-3 overflow-x-auto">
          <table className="w-full text-300">
            <thead>
              <tr className="border-b border-border-10">
                <th scope="col" className={clsx(headerCell, "tablet:w-40")}>
                  Severity
                </th>
                <th scope="col" className={headerCell}>
                  Alarm
                </th>
                <th scope="col" className={headerCell}>
                  Component
                </th>
                <th scope="col" className={clsx(headerCell, "hidden tablet:table-cell")}>
                  First seen
                </th>
              </tr>
            </thead>
            <tbody>
              {alarms.map((alarm, index) => (
                <tr
                  key={`${alarm.id ?? alarm.name}:${alarm.componentId ?? ""}:${index}`}
                  className="border-b border-border-5 last:border-b-0"
                >
                  <td className={clsx(cell, "whitespace-nowrap")}>
                    <span className={clsx("flex items-center gap-2", SEVERITY[alarm.severity].className)}>
                      <StatusCircle
                        status={SEVERITY[alarm.severity].status}
                        variant="simple"
                        width="w-2"
                        removeMargin
                      />
                      {SEVERITY[alarm.severity].label}
                    </span>
                  </td>
                  <td className={cell}>{alarm.name}</td>
                  <td className={cell}>{alarm.componentId ?? "—"}</td>
                  <td className={clsx(cell, "hidden whitespace-nowrap tablet:table-cell")}>
                    {firstSeen[alarmKey(alarm)] !== undefined ? (
                      <>
                        <span className="block">{getRelativeTimeFromEpoch(firstSeen[alarmKey(alarm)])}</span>
                        <span className="block text-text-primary-70">{formatSeenAt(firstSeen[alarmKey(alarm)])}</span>
                      </>
                    ) : (
                      "—"
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : (
        <p className="text-200 text-text-primary-70">{emptyMessage}</p>
      )}
      {dialog}
    </section>
  );
}
