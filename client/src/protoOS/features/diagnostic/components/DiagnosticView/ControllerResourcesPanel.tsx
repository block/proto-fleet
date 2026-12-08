import { observationState, STALE_LABELS } from "./controllerObservation";
import { Panel, Stat } from "./diagnosticLayout";
import { SYSTEM_INFO_POLL_INTERVAL_MS } from "@/protoOS/api/hooks/useSystemInfo";
import type { ControllerResources, ResourceState } from "@/protoOS/store/contract";
import { formatFileSize } from "@/shared/components/FileSizeValue";
import { formatActivityTimestamp } from "@/shared/utils/formatTimestamp";

const cpuUsage = (value?: number) =>
  value === undefined ? "Not reported" : `${value.toLocaleString(undefined, { maximumFractionDigits: 1 })}%`;

const capacityUsed = (capacity: ControllerResources["hostMemory"]) =>
  capacity ? `${formatFileSize(capacity.used)} of ${formatFileSize(capacity.total)}` : "Not reported";

function resourceReadingTime(observedAtMs: number | undefined, nowMs: number) {
  if (observedAtMs === undefined) return "Reading time unknown";
  const label = `Last reading ${formatActivityTimestamp(observedAtMs / 1000)}`;
  const state = Number.isFinite(nowMs)
    ? observationState({ freshness: "fresh", observedAtMs }, nowMs, 2 * SYSTEM_INFO_POLL_INTERVAL_MS)
    : "unknown";
  return state === "fresh" ? label : `${label} · ${STALE_LABELS[state]}`;
}

function emptyReadingsMessage(resource: ResourceState) {
  if (resource.status === "error") return "Could not read controller resources.";
  if (resource.status === "idle" || (resource.status === "loading" && resource.updatedAtMs === undefined)) {
    return "Loading controller resources…";
  }
  return "No resource readings available.";
}

export default function ControllerResourcesPanel({
  sample,
  resource,
  retained,
  nowMs,
}: {
  sample?: ControllerResources;
  resource: ResourceState;
  retained: boolean;
  nowMs: number;
}) {
  return (
    <Panel>
      <h3 className="mb-2 text-emphasis-300">Controller resources</h3>
      {sample ? (
        <>
          <p className="mb-6 text-300 text-text-primary-70">
            {retained ? "Latest resource reading unavailable. " : null}
            {sample.controller ? `${sample.controller} · ` : null}
            {resourceReadingTime(sample.observedAtMs, nowMs)}
          </p>
          <dl className="grid grid-cols-1 gap-8 tablet:grid-cols-2 desktop:grid-cols-3">
            <Stat label="Host CPU usage" value={cpuUsage(sample.hostCpuPercent)} />
            <Stat label="Host memory used" value={capacityUsed(sample.hostMemory)} />
            <Stat label="Root disk used" value={capacityUsed(sample.rootDisk)} />
            <Stat label="Firmware CPU usage" value={cpuUsage(sample.processCpuPercent)} />
            <Stat
              label="Firmware memory used"
              value={sample.processMemory === undefined ? "Not reported" : formatFileSize(sample.processMemory)}
            />
          </dl>
        </>
      ) : (
        <p aria-live="polite" className="text-300">
          {emptyReadingsMessage(resource)}
        </p>
      )}
      <p className="mt-4 text-300 text-text-primary-70">
        ProtoOS has no readings for disk read and write speeds, database queries per second, database transfer speed, or
        query response time.
      </p>
    </Panel>
  );
}
