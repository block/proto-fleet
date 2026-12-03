import { useMemo, useState, useSyncExternalStore } from "react";
import PlantAlarmSeverity from "./PlantAlarmSeverity";
import { plantHistoryUnavailable } from "./plantHistoryAvailability";
import {
  isPlantAlarmEvent,
  type PlantAlarmEpisode,
  type PlantHistoryRequest,
  type PlantHistoryView,
  type PlantTransition,
} from "@/protoOS/api/adapters/plantHistory";
import type { MinerAdapter } from "@/protoOS/api/adapters/types";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import { usePlant } from "@/protoOS/features/containerHome/hooks/usePlantAlarmOutcome";
import { PLANT_OBSERVATION_STALE_MS } from "@/protoOS/features/containerHome/utils/plantAlarms";
import { withAuthRetry } from "@/protoOS/features/controllerLogs/controllerRecordsSource";
import { observationState } from "@/protoOS/features/diagnostic/components/DiagnosticView/controllerObservation";
import type { PlantAlarm, PlantTelemetry } from "@/protoOS/store/contract";
import { useAuthRetry } from "@/protoOS/store/hooks/useAuthRetry";
import { useTemperatureUnit } from "@/protoOS/store/hooks/useUI";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { plantComponentLabel, plantControlState, plantName, plantSettingLabel } from "@/protoOS/utils/plantLabels";
import Button from "@/shared/components/Button";
import SegmentedControl from "@/shared/components/SegmentedControl";
import { formatControllerTime } from "@/shared/features/controllerLogs/coverage";
import { usePolledRead } from "@/shared/features/controllerLogs/usePolledRead";
import type { TemperatureUnit } from "@/shared/features/preferences";
import { formatActivityTimestamp } from "@/shared/utils/formatTimestamp";
import { convertCtoF, isCelsiusUnit } from "@/shared/utils/telemetryFormat";

const views = [
  { key: "alarms", title: "Alarms" },
  { key: "faults", title: "Faults" },
  { key: "events", title: "Events" },
];

function alarmStart(episode: PlantAlarmEpisode) {
  const time = formatControllerTime(episode.startedAt);
  if (episode.firstSeenTruncated) return time ? `Already active by ${time}` : "Already active when records began";
  return time ? `Started ${time}` : "Start time unknown";
}

function alarmEnd(episode: PlantAlarmEpisode) {
  if (episode.active) return "Active at last check";
  const time = formatControllerTime(episode.clearedAt);
  return time ? `Cleared ${time}` : "Cleared. End time unknown.";
}

const readingNumber = new Intl.NumberFormat(undefined, { maximumSignificantDigits: 12, useGrouping: false });

function valueLabel(value: PlantTransition["value"], unit?: string, temperatureUnit?: TemperatureUnit) {
  if (value === undefined || value === "") return "Unknown";
  if (typeof value === "boolean") return value ? "On" : "Off";
  if (temperatureUnit && typeof value === "number" && isCelsiusUnit(unit)) {
    const degrees = temperatureUnit === "F" ? convertCtoF(value) : value;
    return `${readingNumber.format(degrees)} °${temperatureUnit}`;
  }
  const text = typeof value === "number" ? readingNumber.format(value) : value;
  return unit ? `${text} ${unit}` : text;
}

// Older or incomplete responses can omit a row ID or repeat one. Keep every reported reading.
function rowsWithKeys<T>(rows: T[], identity: (row: T) => readonly (string | undefined)[]) {
  const occurrences = new Map<string, number>();
  return rows.map((row) => {
    const id = JSON.stringify(identity(row));
    const occurrence = occurrences.get(id) ?? 0;
    occurrences.set(id, occurrence + 1);
    return { row, key: `${id}:${occurrence}` };
  });
}

function AlarmRows({ episodes, readAtMs }: { episodes: PlantAlarmEpisode[]; readAtMs?: number }) {
  if (!episodes.length) return <p>No recorded alarms.</p>;
  const lastReadTime = formatActivityTimestamp(readAtMs === undefined ? undefined : readAtMs / 1000);
  return (
    <>
      {episodes.some((episode) => episode.active) ? (
        <p>{lastReadTime ? `Last checked ${lastReadTime}` : "Last check time unknown."}</p>
      ) : null}
      <ul className="divide-y divide-core-primary-10">
        {rowsWithKeys(episodes, (episode) => [
          episode.openingEventId,
          episode.id,
          episode.componentId,
          episode.startedAt,
        ]).map(({ row: episode, key }) => (
          <li key={key} className="py-3">
            <p className="text-emphasis-300">{plantName(episode.name)}</p>
            <p className="flex flex-wrap items-center gap-x-3">
              <span>{episode.componentId ? plantComponentLabel(episode.componentId) : "Component unknown"}</span>
              <PlantAlarmSeverity severity={episode.severity} />
            </p>
            <p>{alarmStart(episode)}</p>
            <p>{alarmEnd(episode)}</p>
          </li>
        ))}
      </ul>
    </>
  );
}

function flagValue(flags: number) {
  return `0x${flags.toString(16).toUpperCase()}`;
}

function transitionLabel(event: PlantTransition, temperatureUnit: TemperatureUnit) {
  if (isPlantAlarmEvent(event.category) && typeof event.value === "boolean") {
    if (event.previous === false && event.value) return "Alarm started";
    return event.value ? "Alarm active" : "Alarm cleared";
  }
  const current = valueLabel(event.value, event.unit, temperatureUnit);
  if (event.previous === undefined) return current;
  return `Changed from ${valueLabel(event.previous, event.unit, temperatureUnit)} to ${current}`;
}

function isFaultReading(event: PlantTransition) {
  return (
    (!event.category || event.category === "fault") && (event.name === "fault_code" || event.name === "error_bitmap")
  );
}

function groupTransitions(events: PlantTransition[]) {
  const rows: PlantTransition[][] = [];
  const faultGroups = new Map<string, PlantTransition[]>();
  for (const event of events) {
    if (isFaultReading(event) && event.component && event.observedAt && Number.isFinite(Date.parse(event.observedAt))) {
      // Keep the original timestamp precision. Separate changes can occur within one millisecond.
      const key = JSON.stringify([event.component, event.observedAt]);
      const group = faultGroups.get(key);
      if (group) {
        group.push(event);
        continue;
      }
      const readings = [event];
      faultGroups.set(key, readings);
      rows.push(readings);
    } else {
      rows.push([event]);
    }
  }
  return rows;
}

function faultChange(event: PlantTransition) {
  if (typeof event.value !== "number") return "Fault reading updated";
  if (event.value === 0) {
    return typeof event.previous === "number" && event.previous !== 0 ? "Fault cleared" : "No fault in this reading";
  }
  if (typeof event.previous === "number" && event.previous !== 0 && event.previous !== event.value)
    return "Fault changed";
  return "Fault detected";
}

function faultDetail(event: PlantTransition) {
  const format = (value: PlantTransition["value"]) =>
    event.name === "error_bitmap" && typeof value === "number" ? flagValue(value) : valueLabel(value, event.unit);
  const name = event.name === "error_bitmap" ? "Error flags" : "Fault code";
  if (event.previous === undefined) return `${name}: ${format(event.value)}`;
  return `${name}: ${format(event.previous)} to ${format(event.value)}`;
}

function TransitionRows({ events }: { events: PlantTransition[] }) {
  const temperatureUnit = useTemperatureUnit();
  if (!events.length) return <p>No recorded events.</p>;
  return (
    <ul className="divide-y divide-core-primary-10 [&>li:first-child]:pt-0">
      {rowsWithKeys(groupTransitions(events), ([event]) => [
        event.id,
        event.observedAt,
        event.component,
        event.category,
        event.name,
      ]).map(({ row, key }) => {
        const event = row[0];
        const component = event.component ? plantComponentLabel(event.component) : "Component unknown";
        const time = formatControllerTime(event.observedAt) || "Event time unknown";
        if (isFaultReading(event)) {
          const change = faultChange(event);
          const summary = row.every((reading) => faultChange(reading) === change) ? change : "Fault readings changed";
          return (
            <li key={key} className="group/fault">
              <details>
                <summary className="min-h-11 cursor-pointer py-2.5 group-first/fault:pt-0">
                  <span className="text-emphasis-300">
                    {component} · {summary}
                  </span>
                  <span className="block text-200 text-text-primary-70">{time}</span>
                </summary>
                {rowsWithKeys(row, (reading) => [reading.id, reading.name]).map(({ row: reading, key: readingKey }) => (
                  <p key={readingKey}>{faultDetail(reading)}</p>
                ))}
              </details>
            </li>
          );
        }
        return (
          <li key={key} className="py-3">
            <p className="text-emphasis-300">
              {plantSettingLabel(event.name)} · {component}
            </p>
            <p>
              {time}
              {event.category && !isPlantAlarmEvent(event.category) && event.category !== "fault"
                ? ` · ${plantName(event.category)}`
                : null}
            </p>
            <p>{transitionLabel(event, temperatureUnit)}</p>
          </li>
        );
      })}
    </ul>
  );
}

function subscribeToObservationState(check: () => void) {
  // The adapter clock can change between telemetry polls. React updates only when the label changes.
  const timer = window.setInterval(check, 1_000);
  const controller = new AbortController();
  const { signal } = controller;
  document.addEventListener("visibilitychange", check, { signal });
  window.addEventListener("focus", check, { signal });
  window.addEventListener("pageshow", check, { signal });
  return () => {
    window.clearInterval(timer);
    controller.abort();
  };
}

const noObservationSubscription = () => () => {};

function PlantObservationTime({ observedAtMs }: { observedAtMs?: number }) {
  const { adapter } = useMinerHosting();
  const state = useSyncExternalStore(
    observedAtMs !== undefined && adapter?.telemetryNow ? subscribeToObservationState : noObservationSubscription,
    () => {
      const now = adapter?.telemetryNow?.() ?? NaN;
      return observedAtMs !== undefined && Number.isFinite(now)
        ? observationState({ freshness: "fresh", observedAtMs }, now, PLANT_OBSERVATION_STALE_MS)
        : "unknown";
    },
  );
  if (observedAtMs === undefined) return <p>Reading time unknown.</p>;
  return (
    <p>
      Last reading {formatActivityTimestamp(observedAtMs / 1000)}
      {state === "stale" ? ". This reading is out of date." : null}
      {state === "unknown" ? ". The age of this reading is unknown." : null}
    </p>
  );
}

function faultSummary(fault: NonNullable<PlantTelemetry["faults"]>[number], alarms: PlantAlarm[]) {
  if (fault.code === 0 && !fault.errorBitmap) {
    return fault.errorBitmap === 0 ? "No faults reported" : "Fault status unknown";
  }
  const names = alarms
    .filter((alarm) => alarm.componentId === fault.componentId && alarm.name !== alarm.id)
    .map((alarm) => plantName(alarm.name));
  return [...new Set(names)].join(", ") || "Fault detected";
}

function LatestFaults() {
  const plant = usePlant();
  return (
    <div>
      <h4 className="mb-3 text-emphasis-300">Latest fault readings</h4>
      {plant?.faults?.length ? (
        <>
          <PlantObservationTime observedAtMs={plant.observedAtMs} />
          <ul>
            {rowsWithKeys(plant.faults, (fault) => [fault.componentId]).map(({ row: fault, key }) => (
              <li key={key}>
                <details>
                  <summary className="min-h-11 cursor-pointer py-2.5">
                    {plantComponentLabel(fault.componentId)} · {faultSummary(fault, plant.alarms ?? [])}
                  </summary>
                  <p>Fault code: {fault.code}</p>
                  <p>Error flags: {fault.errorBitmap === undefined ? "Unavailable" : flagValue(fault.errorBitmap)}</p>
                </details>
              </li>
            ))}
          </ul>
        </>
      ) : (
        <p>The controller did not report fault readings.</p>
      )}
    </div>
  );
}

function PlantOperatingContext() {
  const temperatureUnit = useTemperatureUnit();
  const plant = usePlant();
  const groups = [
    {
      title: "Controls",
      readings: plant?.controls?.map((control) => ({
        id: control.name,
        label: control.description || plantSettingLabel(control.name),
        value:
          control.stateKnown && control.enabled !== undefined
            ? plantControlState(control.name, control.enabled)
            : "Unknown",
      })),
    },
    {
      title: "Target values",
      readings: plant?.setpoints?.map((point) => ({
        id: point.name,
        label: point.description || plantSettingLabel(point.name),
        value: valueLabel(point.value, point.unit, temperatureUnit),
      })),
    },
    {
      title: "Operating limits",
      readings: plant?.operatingParameters?.map((parameter) => ({
        id: JSON.stringify([parameter.name, parameter.boundary]),
        label: [plantSettingLabel(parameter.name), parameter.boundary && plantName(parameter.boundary)]
          .filter(Boolean)
          .join(" · "),
        value: valueLabel(parameter.value, parameter.unit, temperatureUnit),
      })),
    },
  ];
  return (
    <details>
      <summary className="min-h-11 cursor-pointer py-2.5 text-emphasis-300">Operating settings</summary>
      {groups.some((group) => group.readings?.length) ? (
        <PlantObservationTime observedAtMs={plant?.observedAtMs} />
      ) : (
        <p>The controller did not report operating settings.</p>
      )}
      {groups.map(({ title, readings }) =>
        readings?.length ? (
          <div key={title} className="mt-3">
            <h4 className="text-emphasis-300">{title}</h4>
            <dl className="divide-y divide-border-5">
              {rowsWithKeys(readings, (reading) => [reading.id]).map(({ row, key }) => (
                <div key={key} className="flex items-center justify-between gap-4 py-3 first:pt-0 last:pb-0">
                  <dt className="min-w-0 text-text-primary-70">{row.label}</dt>
                  <dd className="max-w-1/2 text-right text-emphasis-300 tabular-nums">{row.value}</dd>
                </div>
              ))}
            </dl>
          </div>
        ) : null,
      )}
    </details>
  );
}

interface HistoryRecordsProps {
  view: PlantHistoryView;
  getPlantHistory: NonNullable<MinerAdapter["getPlantHistory"]>;
}

function HistoryRecords({ view, getPlantHistory }: HistoryRecordsProps) {
  const { adapter } = useMinerHosting();
  const generation = useMinerStore((state) => state.connectionGeneration);
  const authRetry = useAuthRetry();
  const method = view === "alarms" ? "alarms" : "events";
  const [tokens, setTokens] = useState<string[]>([]);
  const pageToken = tokens[tokens.length - 1];
  const selection = useMemo(() => {
    const request: PlantHistoryRequest = view === "alarms" ? { view, pageToken } : { view, before: pageToken };
    return { getPlantHistory, request, adapter };
  }, [getPlantHistory, view, pageToken, adapter]);
  const read = withAuthRetry(authRetry)(async (query: typeof selection, params) => {
    const systemInfo = useMinerStore.getState().systemInfo;
    const knownFailure = systemInfo.plantHistoryFailures[method];
    if (knownFailure) throw new Error(knownFailure);
    try {
      const page = await query.getPlantHistory(query.request, params);
      const readAtMs = "episodes" in page ? query.adapter?.telemetryNow?.() : undefined;
      return { ...page, readAtMs };
    } catch (error) {
      const unavailable = plantHistoryUnavailable(method, error);
      if (unavailable && !params.signal?.aborted) {
        systemInfo.setPlantHistoryFailures(generation, { [method]: unavailable.message });
        throw unavailable;
      }
      throw error;
    }
  });
  const { data: page, error, reading, loading, refresh } = usePolledRead(selection, read);
  const next = page && ("episodes" in page ? page.nextPageToken : page.nextBefore);

  return (
    <div className="space-y-3 text-300 [overflow-wrap:anywhere] text-text-primary">
      {view === "faults" ? <LatestFaults /> : null}
      {view === "events" ? <PlantOperatingContext /> : null}
      {view !== "alarms" ? (
        <h4 className="text-emphasis-300">{view === "faults" ? "Fault changes" : "Recorded events"}</h4>
      ) : null}
      {loading ? <p role="status">Loading history…</p> : null}
      {error ? (
        <p role="alert">
          {page ? "Showing previous results. " : ""}
          {error}
        </p>
      ) : null}
      {page && "episodes" in page ? <AlarmRows episodes={page.episodes} readAtMs={page.readAtMs} /> : null}
      {page && "events" in page ? <TransitionRows events={page.events} /> : null}
      {page && "events" in page && page.timestampGroupMayContinue ? (
        <p>Some events from the same time may be missing.</p>
      ) : null}
      {page && "events" in page && page.eventPagingUnavailable ? <p>Could not check for older events.</p> : null}
      <div className="flex flex-wrap gap-2">
        {tokens.length > 0 ? (
          <Button
            text={`Newer ${view}`}
            variant="secondary"
            size="compact"
            onClick={() => setTokens(tokens.slice(0, -1))}
          />
        ) : null}
        {next ? (
          <Button
            text={`Older ${view}`}
            variant="secondary"
            size="compact"
            onClick={() => setTokens([...tokens, next])}
          />
        ) : null}
        <Button
          text={error ? "Try again" : "Refresh"}
          loading={reading}
          disabled={loading}
          variant="secondary"
          size="compact"
          onClick={() => {
            if (error) useMinerStore.getState().systemInfo.setPlantHistoryFailures(generation, { [method]: undefined });
            refresh();
          }}
        />
      </div>
    </div>
  );
}

export default function PlantHistory() {
  const { adapter } = useMinerHosting();
  const getPlantHistory = useMemo(() => adapter?.getPlantHistory?.bind(adapter), [adapter]);
  const generation = useMinerStore((state) => state.connectionGeneration);
  const [open, setOpen] = useState(false);
  const [view, setView] = useState<PlantHistoryView>("alarms");
  const historyUnavailable = useMinerStore(({ systemInfo }) =>
    Boolean(systemInfo.plantHistoryFailures.alarms && systemInfo.plantHistoryFailures.events),
  );
  if (!getPlantHistory) return null;
  return (
    <details
      className="mt-5 border-t border-core-primary-10 pt-1.5"
      onToggle={(event) => setOpen(event.currentTarget.open)}
    >
      <summary className="min-h-11 cursor-pointer py-2.5 text-emphasis-300">Plant history</summary>
      {open ? (
        <div className="@container mt-1.5 space-y-4">
          {historyUnavailable ? (
            <div className="space-y-3 text-300 [overflow-wrap:anywhere] text-text-primary">
              <p role="alert">This connection does not provide plant history.</p>
              <LatestFaults />
              <PlantOperatingContext />
              <Button
                text="Try again"
                variant="secondary"
                size="compact"
                onClick={() =>
                  useMinerStore
                    .getState()
                    .systemInfo.setPlantHistoryFailures(generation, { alarms: undefined, events: undefined })
                }
              />
            </div>
          ) : (
            <>
              <SegmentedControl
                ariaLabel="Plant history views"
                variant="wrapping"
                className="@max-sm:w-full @max-sm:flex-nowrap @max-sm:gap-0 @max-sm:[&>button]:min-h-11 @max-sm:[&>button]:flex-auto @max-sm:[&>button[aria-pressed=false]]:text-text-primary-70"
                segmentClassName="@max-sm:whitespace-nowrap @max-sm:px-2"
                segments={views}
                initialSegmentKey={view}
                onSelect={(value) => setView(value as PlantHistoryView)}
              />
              <HistoryRecords key={`${generation}:${view}`} view={view} getPlantHistory={getPlantHistory} />
            </>
          )}
        </div>
      ) : null}
    </details>
  );
}
