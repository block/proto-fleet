import { useMemo, useRef, useState } from "react";
import clsx from "clsx";
import { includesPoolSwitches, type PoolSwitchEvent, poolSwitchEvents, poolSwitchReason } from "./poolSwitchEvents";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import { controllerRecordsSource } from "@/protoOS/features/controllerLogs/controllerRecordsSource";
import { useAuthRetry } from "@/protoOS/store/hooks/useAuthRetry";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { formatControllerTime, logCoverageNotice } from "@/shared/features/controllerLogs/coverage";
import { RefreshControl } from "@/shared/features/controllerLogs/ReadControls";
import ReadNotices from "@/shared/features/controllerLogs/ReadNotices";
import {
  CONTROLLER_LOG_LIMIT,
  type ControllerLogSnapshot,
  type ControllerRecordsSource,
} from "@/shared/features/controllerLogs/types";
import { usePolledRead } from "@/shared/features/controllerLogs/usePolledRead";

type ReadLogs = NonNullable<ControllerRecordsSource["readLogs"]>;
type SwitchHistory = ControllerLogSnapshot & { events: PoolSwitchEvent[]; previousControllerId?: string };

function switchTitle(event: PoolSwitchEvent) {
  if (event.kind === "failover") return event.pool ? `Stopped using ${event.pool}` : "Stopped using a pool";
  return event.route ? `Switched from ${event.route.from} to ${event.route.to}` : "Switched pools";
}

function PoolSwitchList({ snapshot }: { snapshot: SwitchHistory }) {
  const { events } = snapshot;
  if (events.length === 0) {
    if (snapshot.entries.some((entry) => entry.truncated))
      return <p>No pool switches could be identified. Some log entries were cut short.</p>;
    if (snapshot.coverage.state === "no-response" || snapshot.coverage.state === "interrupted") return null;
    return <p>No pool switches in the available log.</p>;
  }
  return (
    <>
      <p>
        This log can include any pool configuration. A return shows when the controller connected to a higher-priority
        pool. The exact recovery time is unknown.
      </p>
      <ol aria-label="Recorded pool switches" className="divide-y divide-border-10">
        {events.map((event, index) => (
          <li key={index} className="space-y-1 py-3 break-words">
            <p className="text-emphasis-300">{switchTitle(event)}</p>
            <p>
              <time dateTime={event.time}>{formatControllerTime(event.time) || "Time unknown"}</time>
            </p>
            <p>{poolSwitchReason(event.reason)}</p>
          </li>
        ))}
      </ol>
    </>
  );
}

function refreshError(previous: SwitchHistory, next: SwitchHistory) {
  const { coverage } = next;
  if (coverage.state !== "interrupted" && coverage.state !== "no-response") return;
  if (next.controllerId && previous.controllerId !== next.controllerId) return;
  if (previous.coverage.state === "no-response") return;
  if (coverage.state === "interrupted" && includesPoolSwitches(next.events, previous.events)) return;
  if (coverage.state === "no-response") {
    return previous.controllerId && !next.controllerId
      ? "The controller did not send any log entries or report its ID."
      : "The controller did not send any log entries.";
  }
  const reason = `The log read stopped early: ${coverage.reason}`;
  return previous.controllerId && !next.controllerId
    ? `The controller ID could not be confirmed for the latest read. ${reason}`
    : reason;
}

function Records({ readLogs }: { readLogs: ReadLogs }) {
  const lastController = useRef<{ source: ReadLogs; id: string } | undefined>(undefined);
  const { data, loading, reading, refresh, error } = usePolledRead(
    readLogs,
    async (read, signal): Promise<SwitchHistory> => {
      const snapshot = await read({ component: "frigate", minSeverity: "info", limit: CONTROLLER_LOG_LIMIT }, signal);
      signal.throwIfAborted();
      const previous = lastController.current;
      const previousControllerId = previous?.source === read ? previous.id : undefined;
      if (snapshot.controllerId) lastController.current = { source: read, id: snapshot.controllerId };
      return { ...snapshot, events: poolSwitchEvents(snapshot.entries), previousControllerId };
    },
    { refreshError },
  );
  return (
    <div className="space-y-3 pb-4">
      {data && !data.controllerId ? <p role="status">The controller did not report its ID for this read.</p> : null}
      {data?.controllerId && data.previousControllerId && data.previousControllerId !== data.controllerId ? (
        <p role="status">
          The log source changed from {data.previousControllerId} to {data.controllerId}.
        </p>
      ) : null}
      <ReadNotices
        className=""
        staleTitle="Could not refresh pool switch history"
        unavailableTitle="Could not read pool switch history"
        fetchedAt={data?.fetchedAt}
        error={error}
        coverage={data ? logCoverageNotice(data, undefined) : undefined}
        testIdPrefix="pool-switch-history"
      />
      {loading ? <p role="status">Reading pool switch history…</p> : null}
      {data ? <PoolSwitchList snapshot={data} /> : null}
      <RefreshControl
        fetchedAt={data?.fetchedAt}
        controllerId={data?.controllerId}
        reading={reading || loading}
        onRefresh={refresh}
        testId="pool-switch-history-refresh"
      />
    </div>
  );
}

export default function PoolSwitchHistory({ className }: { className?: string }) {
  const { adapter } = useMinerHosting();
  const authRetry = useAuthRetry();
  const generation = useMinerStore((state) => state.connectionGeneration);
  const readLogs = useMemo(() => adapter && controllerRecordsSource(adapter, authRetry).readLogs, [adapter, authRetry]);
  const [open, setOpen] = useState(false);
  return (
    <details
      className={clsx("border-b border-border-10 text-300", className)}
      onToggle={(event) => setOpen(event.currentTarget.open)}
    >
      <summary className="min-h-11 cursor-pointer py-3 text-emphasis-300">Pool switch history</summary>
      {open && readLogs ? <Records key={generation} readLogs={readLogs} /> : null}
      {open && !adapter ? (
        <p role="status" className="pb-4">
          Connecting to the controller…
        </p>
      ) : null}
      {open && adapter && !readLogs ? (
        <p className="pb-4">
          This connection does not provide controller logs. Each pool shows its last reported switch when available.
        </p>
      ) : null}
    </details>
  );
}
