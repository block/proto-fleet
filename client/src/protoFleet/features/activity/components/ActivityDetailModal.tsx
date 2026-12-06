import { useEffect } from "react";

import type { ActivityEntry } from "@/protoFleet/api/generated/activity/v1/activity_pb";
import type {
  CommandBatchDeviceResult,
  GetCommandBatchDeviceResultsResponse,
} from "@/protoFleet/api/generated/minercommand/v1/command_pb";
import { useCommandBatchDeviceResults } from "@/protoFleet/api/useCommandBatchDeviceResults";
import { POLL_INTERVAL_MS } from "@/protoFleet/constants/polling";
import {
  ALERT_FIRING_EVENT_TYPE,
  alertEntryMetadata,
  isAlertEntry,
} from "@/protoFleet/features/activity/utils/alertEntries";
import { isCompletedEvent } from "@/protoFleet/features/activity/utils/eventType";
import {
  formatActivityDescription,
  formatActivityErrorMessage,
  formatActivityErrorSummary,
} from "@/protoFleet/features/activity/utils/formatActivityDescription";
import { formatActivityActor } from "@/protoFleet/features/activity/utils/formatActor";
import { formatScope } from "@/protoFleet/features/activity/utils/formatScope";
import { timestampToSeconds } from "@/protoFleet/utils/timestamp";
import { Alert, Info } from "@/shared/assets/icons";
import AffectedEquipment from "@/shared/components/AffectedEquipment";
import Modal from "@/shared/components/Modal";
import ProgressCircular from "@/shared/components/ProgressCircular";
import { StatusLabel } from "@/shared/components/StatusCircle";
import SummaryRow from "@/shared/components/SummaryRow";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";
import { countLabel } from "@/shared/utils/countLabel";
import { formatActivityTimestamp } from "@/shared/utils/formatTimestamp";

interface ActivityDetailModalProps {
  entry: ActivityEntry | null;
  onDismiss: () => void;
}

const batchSourceLabels: Record<string, string> = { session: "User session", api_key: "API key", internal: "Internal" };

function formatBatchSource(origin: GetCommandBatchDeviceResultsResponse["origin"]): string | undefined {
  if (!origin) return;
  const label = batchSourceLabels[origin.kind];
  if (!label) return;
  return origin.identifier ? `${label}: ${origin.identifier}` : label;
}

function ActivityResult({
  entry,
  batchId,
  data,
  scheduleDispatch,
}: {
  entry: ActivityEntry;
  batchId?: string;
  data?: GetCommandBatchDeviceResultsResponse | null;
  scheduleDispatch: boolean;
}) {
  if (data && !data.detailsPruned) {
    if (data.status !== "finished") return <StatusLabel status="pending">In progress</StatusLabel>;
    const total = data.totalCount || data.successCount + data.failureCount;
    return (
      <StatusLabel status={data.failureCount > 0 ? "error" : "normal"}>
        {total
          ? `${data.successCount}/${countLabel(total, "miner")} completed`
          : scheduleDispatch
            ? "No miners"
            : "Completed"}
      </StatusLabel>
    );
  }
  if (scheduleDispatch) {
    if (entry.result === "failure") return <StatusLabel status="error">Couldn't dispatch</StatusLabel>;
    // A linked batch proves dispatch, not completion. Old runs may have no link at all.
    return batchId ? (
      <StatusLabel status="pending">Dispatched</StatusLabel>
    ) : (
      <StatusLabel status="inactive">Miner results unavailable</StatusLabel>
    );
  }
  if (batchId != null && !data && !isCompletedEvent(entry.eventType)) {
    return <StatusLabel status="pending">In progress</StatusLabel>;
  }
  return entry.result === "failure" ? (
    <StatusLabel status="error">Couldn't complete</StatusLabel>
  ) : (
    <StatusLabel status="normal">Completed</StatusLabel>
  );
}

const ActivityDetailModal = ({ entry, onDismiss }: ActivityDetailModalProps) => {
  const scheduleDispatch = entry?.eventType === "schedule_executed" || entry?.eventType === "schedule_window_ended";
  const resultsLink = entry?.metadata?.results_batch_id;
  const batchId = scheduleDispatch
    ? (typeof resultsLink === "string" && resultsLink.trim()) || undefined
    : entry?.batchId;
  const { fetch, getResult } = useCommandBatchDeviceResults({
    activeBatchId: batchId,
    pollIntervalMs: POLL_INTERVAL_MS,
  });

  useEffect(() => {
    if (batchId) {
      void fetch(batchId);
    }
  }, [batchId, fetch]);

  if (!entry) return null;

  if (isAlertEntry(entry)) {
    return <AlertDetail entry={entry} onDismiss={onDismiss} />;
  }

  const batchState = batchId ? getResult(batchId) : null;
  const batchData = batchState?.data;
  const source = formatBatchSource(batchData?.origin);
  const hasErrorMessage = Boolean(entry.errorMessage);

  return (
    <Modal
      title={formatActivityDescription(entry)}
      dialogLabel={formatActivityDescription(entry)}
      manageFocus
      onDismiss={onDismiss}
    >
      <div className="flex flex-col gap-4">
        <div className="flex flex-col">
          <SummaryRow label="Time">{formatActivityTimestamp(Number(entry.createdAt?.seconds))}</SummaryRow>
          <SummaryRow label="Scope">
            {formatScope(entry.scopeType, entry.scopeLabel, entry.scopeCount || undefined)}
          </SummaryRow>
          <SummaryRow label="User">{formatActivityActor(entry)}</SummaryRow>
          {source ? (
            <SummaryRow label="Batch source" className="break-all">
              {source}
            </SummaryRow>
          ) : null}
          <SummaryRow label="Result" divider={hasErrorMessage}>
            <ActivityResult entry={entry} batchId={batchId} data={batchData} scheduleDispatch={scheduleDispatch} />
          </SummaryRow>
          {entry.errorMessage ? (
            <SummaryRow label="Issue" className="break-words" critical divider={false}>
              {formatActivityErrorSummary(entry.errorMessage)}
            </SummaryRow>
          ) : null}
        </div>

        {batchId ? (
          <BatchDeviceResults
            key={batchId}
            isLoading={batchState?.isLoading ?? false}
            error={batchState?.error ?? null}
            data={batchData ?? null}
            showCompletedMiners={scheduleDispatch}
          />
        ) : null}
      </div>
    </Modal>
  );
};

function AlertDetail({ entry, onDismiss }: { entry: ActivityEntry; onDismiss: () => void }) {
  const { severity, summary, mac } = alertEntryMetadata(entry);
  const firing = entry.eventType === ALERT_FIRING_EVENT_TYPE;

  return (
    <Modal title={formatActivityDescription(entry)} onDismiss={onDismiss}>
      <div className="flex flex-col">
        <SummaryRow label="Time">{formatActivityTimestamp(Number(entry.createdAt?.seconds))}</SummaryRow>
        <SummaryRow label="Scope">{formatScope(entry.scopeType, entry.scopeLabel)}</SummaryRow>
        {mac ? <SummaryRow label="MAC Address">{mac}</SummaryRow> : null}
        {severity ? <SummaryRow label="Severity">{severity}</SummaryRow> : null}
        <SummaryRow label="Status" divider={Boolean(summary)}>
          <StatusLabel status={firing ? "error" : "normal"}>{firing ? "Firing" : "Resolved"}</StatusLabel>
        </SummaryRow>
        {summary ? (
          <SummaryRow label="Summary" className="break-words" divider={false}>
            {summary}
          </SummaryRow>
        ) : null}
      </div>
    </Modal>
  );
}

function BatchDeviceResults({
  isLoading,
  error,
  data,
  showCompletedMiners,
}: {
  isLoading: boolean;
  error: string | null;
  data: GetCommandBatchDeviceResultsResponse | null;
  showCompletedMiners: boolean;
}) {
  if (isLoading) {
    return (
      <div className="flex items-center justify-center py-6">
        <ProgressCircular indeterminate />
      </div>
    );
  }

  if (!data) {
    return error ? (
      <div className="text-intent-critical flex items-center gap-2 text-200">
        <Alert width="w-3.5" />
        <span>{error}</span>
      </div>
    ) : null;
  }

  if (data.detailsPruned) {
    return (
      <div className="flex items-center gap-2 text-200 text-text-primary-50">
        <Info width="w-3.5" />
        <span>Per-miner details are no longer available.</span>
      </div>
    );
  }

  const isPending = data.status === "pending" || data.status === "processing";
  if (isPending && data.deviceResults.length === 0) {
    return <div className="text-200 text-text-primary-50">Results will appear as devices complete.</div>;
  }

  const issueResults = data.deviceResults.filter((result) => result.status !== "success" || result.errorMessage);
  const hasHiddenIssues = data.truncated && data.failureCount > 0 && issueResults.length === 0;
  const showIssues = issueResults.length > 0 || hasHiddenIssues;
  const completedMiners = showCompletedMiners
    ? data.deviceResults
        .filter((result) => result.status === "success")
        .map((result) => {
          const address = [result.macAddress, result.ipAddress].filter(Boolean).join(", ") || result.deviceIdentifier;
          return { id: result.deviceIdentifier, label: [result.deviceName, address].filter(Boolean).join(" · ") };
        })
    : [];

  return (
    <>
      {completedMiners.length > 0 ? (
        <AffectedEquipment
          title={data.truncated ? "Completed miners shown" : "Completed miners"}
          itemName="miners"
          items={completedMiners}
        />
      ) : null}
      {showIssues ? (
        <div className="flex flex-col gap-2">
          <div className="text-heading-200 text-text-primary">Issues</div>
          <div className="flex flex-col divide-y divide-border-5 border-y border-border-5">
            {issueResults.length > 0 ? (
              issueResults.map((result) => <BatchDeviceResultRow key={result.deviceIdentifier} result={result} />)
            ) : (
              <div className="py-3 text-200 text-text-primary-70">Issue details may be outside the results shown.</div>
            )}
          </div>
        </div>
      ) : null}

      {data.truncated ? (
        <div className="text-200 text-text-primary-50">Some miner details may not be shown.</div>
      ) : null}
    </>
  );
}

function getDeviceResultDescription(result: CommandBatchDeviceResult) {
  return result.errorMessage ? formatActivityErrorMessage(result.errorMessage) : null;
}

function BatchDeviceResultRow({ result }: { result: CommandBatchDeviceResult }) {
  const identifiers = [result.macAddress, result.ipAddress].filter(Boolean);
  const description = getDeviceResultDescription(result) ?? "Couldn't complete";
  const timestamp = result.updatedAt
    ? formatActivityTimestamp(timestampToSeconds(result.updatedAt))
    : INACTIVE_PLACEHOLDER;

  return (
    <section className="py-3">
      <div className="flex w-full items-start justify-between gap-4 text-left">
        <div className="flex min-w-0 flex-col gap-2">
          <div className="min-w-0">
            <div className="text-300 break-words text-text-primary">{result.deviceName || result.deviceIdentifier}</div>
            {identifiers.length > 0 ? (
              <div className="font-mono text-200 break-words text-text-primary-50">{identifiers.join(", ")}</div>
            ) : null}
          </div>
        </div>
        <span className="flex shrink-0 items-center gap-2">
          <span className="text-right text-200 whitespace-nowrap text-text-primary-50">{timestamp}</span>
        </span>
      </div>

      <div className="mt-2 text-200 break-words text-text-primary-70">{description}</div>
    </section>
  );
}
export default ActivityDetailModal;
