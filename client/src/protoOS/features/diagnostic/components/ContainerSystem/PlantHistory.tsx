import { useMemo, useState, useSyncExternalStore } from "react";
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
import {
  observationState,
  STALE_LABELS,
} from "@/protoOS/features/diagnostic/components/DiagnosticView/controllerObservation";
import { useAuthRetry } from "@/protoOS/store/hooks/useAuthRetry";
import useMinerStore from "@/protoOS/store/useMinerStore";
import Button from "@/shared/components/Button";
import SegmentedControl from "@/shared/components/SegmentedControl";
import { formatControllerTime } from "@/shared/features/controllerLogs/coverage";
import { usePolledRead } from "@/shared/features/controllerLogs/usePolledRead";
import { formatActivityTimestamp } from "@/shared/utils/formatTimestamp";

const views = [
  { key: "alarms", title: "Alarm history" },
  { key: "faults", title: "Component faults" },
  { key: "events", title: "Plant events" },
];

function timeLabel(iso?: string) {
  return formatControllerTime(iso) || "Time unknown";
}

const readingNumber = new Intl.NumberFormat(undefined, { maximumSignificantDigits: 12, useGrouping: false });

function valueLabel(value: PlantTransition["value"], unit?: string) {
  if (value === undefined || value === "") return "Unknown";
  if (typeof value === "boolean") return value ? "On" : "Off";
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
    <ul className="divide-y divide-core-primary-10">
      {rowsWithKeys(episodes, (episode) => [
        episode.openingEventId,
        episode.id,
        episode.componentId,
        episode.startedAt,
      ]).map(({ row: episode, key }) => (
        <li key={key} className="py-3">
          <p className="text-emphasis-300">{episode.name}</p>
          <p>
            {episode.componentId || "Component unknown"} ·{" "}
            {episode.severity === "unknown" ? "Severity unknown" : episode.severity}
          </p>
          <p>
            {episode.firstSeenTruncated ? "Already active at" : "Started"} {timeLabel(episode.startedAt)}
          </p>
          <p>
            {episode.active
              ? `Active at last read · ${lastReadTime || "Controller time unavailable"}`
              : `Cleared · ${timeLabel(episode.clearedAt)}`}
          </p>
        </li>
      ))}
    </ul>
  );
}

function transitionLabel(event: PlantTransition) {
  const isAlarm = isPlantAlarmEvent(event.category);
  const label = (value: PlantTransition["value"]) => {
    if (isAlarm && typeof value === "boolean") return value ? "Active" : "Cleared";
    return valueLabel(value, event.unit);
  };
  if (event.previous === undefined) return label(event.value);
  const change = `${label(event.previous)} → ${label(event.value)}`;
  if (event.category === "fault" && typeof event.previous === "number" && event.previous !== 0 && event.value === 0) {
    if (event.name === "fault_code") return `${change} (fault code cleared)`;
    if (event.name === "error_bitmap") return `${change} (error bits cleared)`;
  }
  return change;
}

function TransitionRows({ events }: { events: PlantTransition[] }) {
  if (!events.length) return <p>No recorded events.</p>;
  return (
    <ul className="divide-y divide-core-primary-10">
      {rowsWithKeys(events, (event) => [event.id, event.observedAt, event.component, event.category, event.name]).map(
        ({ row: event, key }) => (
          <li key={key} className="py-3">
            <p className="text-emphasis-300">
              {event.name.replaceAll("_", " ")} · {event.component || "Component unknown"}
            </p>
            <p>
              {timeLabel(event.observedAt)}
              {event.category ? ` · ${event.category.replaceAll("_", " ")}` : null}
            </p>
            <p>{transitionLabel(event)}</p>
          </li>
        ),
      )}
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
  if (observedAtMs === undefined) return <p>Observation time unknown.</p>;
  return (
    <p>
      Observed {formatActivityTimestamp(observedAtMs / 1000)}
      {state === "fresh" ? null : ` · ${STALE_LABELS[state]}`}
    </p>
  );
}

function LatestFaults() {
  const plant = usePlant();
  return (
    <div>
      <h4 className="text-emphasis-300">Latest component fault readings</h4>
      <PlantObservationTime observedAtMs={plant?.observedAtMs} />
      {plant?.faults?.length ? (
        <ul>
          {rowsWithKeys(plant.faults, (fault) => [fault.componentId]).map(({ row: fault, key }) => (
            <li key={key}>
              {fault.componentId} · Fault code {fault.code} · Error bitmap{" "}
              {fault.errorBitmap === undefined ? "unavailable" : `0x${fault.errorBitmap.toString(16).toUpperCase()}`}
            </li>
          ))}
        </ul>
      ) : (
        <p>No component fault details reported.</p>
      )}
    </div>
  );
}

function PlantOperatingContext() {
  const plant = usePlant();
  const groups = [
    {
      title: "Control states",
      readings: plant?.controls?.map((control) => ({
        id: control.name,
        label: control.description || control.name.replaceAll("_", " "),
        value: valueLabel(control.stateKnown ? control.enabled : undefined),
      })),
    },
    {
      title: "Setpoints",
      readings: plant?.setpoints?.map((point) => ({
        id: point.name,
        label: point.description || point.name.replaceAll("_", " "),
        value: valueLabel(point.value, point.unit),
      })),
    },
    {
      title: "Operating thresholds",
      readings: plant?.operatingParameters?.map((parameter) => ({
        id: JSON.stringify([parameter.name, parameter.boundary]),
        label: [parameter.name, parameter.boundary].filter(Boolean).join(" · "),
        value: valueLabel(parameter.value, parameter.unit),
      })),
    },
  ];
  return (
    <details>
      <summary className="cursor-pointer text-emphasis-300">Plant operating context</summary>
      <PlantObservationTime observedAtMs={plant?.observedAtMs} />
      {groups.some((group) => group.readings?.length) ? null : <p>No operating settings reported.</p>}
      {groups.map(({ title, readings }) =>
        readings?.length ? (
          <div key={title} className="mt-3">
            <h4 className="text-emphasis-300">{title}</h4>
            <ul>
              {rowsWithKeys(readings, (reading) => [reading.id]).map(({ row, key }) => (
                <li key={key}>
                  {row.label} · {row.value}
                </li>
              ))}
            </ul>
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
  const pageLabel = view === "alarms" ? "alarms" : "events";
  return (
    <div className="space-y-3 text-300 [overflow-wrap:anywhere] text-text-primary">
      {view === "faults" ? <LatestFaults /> : null}
      {view === "events" ? <PlantOperatingContext /> : null}
      {view !== "alarms" ? (
        <h4 className="text-emphasis-300">{view === "faults" ? "Fault event history" : "Plant event history"}</h4>
      ) : null}
      {loading ? <p role="status">Loading history…</p> : null}
      {error ? (
        <p role="alert">
          {page ? "Could not refresh. Showing the last recorded results. " : ""}
          {error}
        </p>
      ) : null}
      {page && "episodes" in page ? <AlarmRows episodes={page.episodes} readAtMs={page.readAtMs} /> : null}
      {page && "events" in page ? <TransitionRows events={page.events} /> : null}
      {page && "events" in page && page.timestampGroupMayContinue ? (
        <p>The controller reached its limit for this timestamp. Additional events at this time may be unavailable.</p>
      ) : null}
      {page && "events" in page && page.eventPagingUnavailable ? (
        <p>Could not confirm whether older events are available.</p>
      ) : null}
      <div className="flex flex-wrap gap-2">
        {tokens.length > 0 ? (
          <Button
            text={`Newer ${pageLabel}`}
            variant="secondary"
            size="compact"
            onClick={() => setTokens(tokens.slice(0, -1))}
          />
        ) : null}
        {next ? (
          <Button
            text={`Older ${pageLabel}`}
            variant="secondary"
            size="compact"
            onClick={() => setTokens([...tokens, next])}
          />
        ) : null}
        <Button
          text={error ? "Retry" : "Refresh"}
          disabled={reading || loading}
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
      className="mt-5 border-t border-core-primary-10 pt-4"
      onToggle={(event) => setOpen(event.currentTarget.open)}
    >
      <summary className="cursor-pointer text-emphasis-300">Plant diagnostics history</summary>
      {open ? (
        <div className="mt-4 space-y-4">
          {historyUnavailable ? (
            <div className="space-y-3 text-300 [overflow-wrap:anywhere] text-text-primary">
              <p role="alert">Plant history is unavailable on this connection.</p>
              <LatestFaults />
              <PlantOperatingContext />
              <Button
                text="Retry"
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
                variant="wrapping"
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
