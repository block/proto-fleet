import { useCallback, useRef, useState } from "react";
import { deviceWriteRecoveryClient } from "@/protoFleet/api/clients";
import type { BlockingOperation, PreviewClearResponse } from "@/protoFleet/api/generated/devicewrite/v1/recovery_pb";
import SettingsPageHeader from "@/protoFleet/components/SettingsPageHeader";
import { captureSession, useHasPermission, useSessionGeneration } from "@/protoFleet/store";
import { Alert } from "@/shared/assets/icons";
import Button from "@/shared/components/Button";
import Callout from "@/shared/components/Callout";
import Dialog from "@/shared/components/Dialog";
import { usePoll } from "@/shared/hooks/usePoll";
import { getRelativeTimeFromEpoch } from "@/shared/utils/datetime";
import { formatTimestamp } from "@/shared/utils/formatTimestamp";

const statusLabels: Record<string, string> = {
  running: "Running or awaiting result",
  unknown: "Delivery or completion unknown",
  complete: "Call completed; pool removal not verified",
};

export function ClearWaitDialog({
  preview,
  busy,
  onClear,
  onDismiss,
}: {
  preview: PreviewClearResponse;
  busy: boolean;
  onClear: () => void;
  onDismiss: () => void;
}) {
  return (
    <Dialog
      open
      manageFocus
      preventScroll
      title="Clear this wait?"
      onDismiss={busy ? undefined : onDismiss}
      buttons={[
        { text: "Cancel", variant: "secondary", disabled: busy, onClick: onDismiss },
        { text: "Clear wait", variant: "danger", loading: busy, disabled: busy, onClick: onClear },
      ]}
    >
      <div className="flex flex-col gap-4">
        <p>
          {preview.operation?.deviceName} · {preview.operation?.description}
        </p>
        <p className="text-300 text-text-primary-70">
          {statusLabels[preview.operation?.status ?? ""] ?? preview.operation?.status}
        </p>
        <p>Last known outcome: {preview.operation?.outcome}</p>
        <Callout
          intent="danger"
          prefixIcon={<Alert />}
          title="The device command can still finish."
          subtitle={preview.operation?.lateCompletionRisk}
        />
        <p>Clearing stops Fleet from waiting. It does not cancel the device command or mark it successful.</p>
        <p>Other unresolved operations can still block new work. Check the device before you submit a new request.</p>
        <details>
          <summary className="cursor-pointer text-emphasis-300">Records affected ({preview.effects.length})</summary>
          <ul className="mt-3 flex flex-col gap-3 text-300">
            {preview.effects.map((effect) => (
              <li key={`${effect.kind}:${effect.recordId}`} className="break-words">
                <div>
                  {effect.kind}: {effect.recordId}
                </div>
                <div className="text-text-primary-70">
                  {effect.priorState} → {effect.resultingState}
                </div>
              </li>
            ))}
          </ul>
        </details>
        <p className="text-300 text-text-primary-70">
          Fence version {String(preview.fenceEpoch)} → {String(preview.fenceEpoch + 1n)}. Ownership remains{" "}
          {preview.fenceState}.
        </p>
        <p className="text-300 text-text-primary-70">
          Your confirmation accepts the risk of late completion. Fleet records your identity and these changes.
        </p>
      </div>
    </Dialog>
  );
}

export function BlockingOperationsContent({
  operations,
  loading,
  busy,
  error,
  notice,
  hasMore,
  onRefresh,
  onMore,
  onReview,
}: {
  operations: BlockingOperation[];
  loading: boolean;
  busy: boolean;
  error: string;
  notice: string;
  hasMore: boolean;
  onRefresh: () => void;
  onMore: () => void;
  onReview: (operation: BlockingOperation) => void;
}) {
  return (
    <div className="flex flex-col gap-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div className="min-w-0 flex-1">
          <SettingsPageHeader title="Blocking operations" />
        </div>
        <Button variant="secondary" text="Refresh" disabled={loading || busy} onClick={onRefresh} />
      </div>
      <p className="text-text-primary-70">
        Review requests that prevent new work. Clear a wait only when you accept that the original command may still
        finish.
      </p>
      {error ? (
        <div role="alert">
          <Callout intent="danger" prefixIcon={<Alert />} title={error} />
        </div>
      ) : null}
      {notice ? <p role="status">{notice}</p> : null}
      {loading && operations.length === 0 ? <p>Loading blocking operations…</p> : null}
      {!loading && !error && operations.length === 0 ? <p>No blocking operations.</p> : null}
      <ul className="flex flex-col divide-y divide-core-primary-10">
        {operations.map((operation) => (
          <li key={operation.attemptId} className="flex flex-col gap-3 py-5 first:pt-0">
            <div className="flex flex-wrap items-start justify-between gap-4">
              <div>
                <h2 className="text-heading-100">{operation.deviceName}</h2>
                <p>{operation.description}</p>
                <p className="text-300 text-text-primary-70">
                  {statusLabels[operation.status] ?? operation.status}
                  {operation.createdAt
                    ? ` · Started ${getRelativeTimeFromEpoch(Number(operation.createdAt.seconds) * 1000).toLowerCase()}`
                    : ""}
                </p>
              </div>
              <Button
                variant="secondaryDanger"
                text="Review and clear"
                disabled={busy || loading}
                onClick={() => onReview(operation)}
              />
            </div>
            <p className="text-text-primary-70">{operation.lateCompletionRisk}</p>
            <details className="text-300 text-text-primary-70">
              <summary className="cursor-pointer">Operation details</summary>
              <dl className="mt-2 grid gap-1 break-words">
                <dt>Device</dt>
                <dd>{operation.deviceIdentifier}</dd>
                <dt>Attempt</dt>
                <dd>{operation.attemptId}</dd>
                <dt>Command</dt>
                <dd>{operation.commandType || "Unclassified"}</dd>
                <dt>Started</dt>
                <dd>{operation.createdAt ? formatTimestamp(Number(operation.createdAt.seconds)) : "Unknown"}</dd>
                <dt>Last known outcome</dt>
                <dd>{operation.outcome}</dd>
              </dl>
            </details>
          </li>
        ))}
      </ul>
      {hasMore ? <Button variant="secondary" text="Load more" disabled={loading || busy} onClick={onMore} /> : null}
    </div>
  );
}

function BlockingOperationsSession() {
  const [operations, setOperations] = useState<BlockingOperation[]>([]);
  const [cursor, setCursor] = useState("");
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [preview, setPreview] = useState<PreviewClearResponse>();
  const requestVersion = useRef(0);
  const load = useCallback(async (after = "", signal?: AbortSignal) => {
    const isCurrentSession = captureSession();
    const version = ++requestVersion.current;
    setLoading(true);
    try {
      const response = await deviceWriteRecoveryClient.listBlockingOperations(
        { afterAttemptId: after, pageSize: 50 },
        { signal },
      );
      if (signal?.aborted || !isCurrentSession() || version !== requestVersion.current) return;
      setOperations((previous) => (after ? [...previous, ...response.operations] : response.operations));
      setCursor(response.nextAfterAttemptId);
      setError("");
    } catch (e) {
      if (!signal?.aborted && isCurrentSession() && version === requestVersion.current)
        setError(e instanceof Error ? e.message : "Could not load blocking operations.");
    } finally {
      if (!signal?.aborted && isCurrentSession() && version === requestVersion.current) setLoading(false);
    }
  }, []);
  const fetchInitial = useCallback((signal: AbortSignal) => load("", signal), [load]);
  const { refetch } = usePoll({ fetchData: fetchInitial, poll: false });
  const review = async (operation: BlockingOperation) => {
    const isCurrentSession = captureSession();
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const response = await deviceWriteRecoveryClient.previewClear({ attemptId: operation.attemptId });
      if (isCurrentSession()) setPreview(response);
    } catch (e) {
      if (isCurrentSession())
        setError(e instanceof Error ? e.message : "Could not preview this operation. Refresh and try again.");
    } finally {
      if (isCurrentSession()) setBusy(false);
    }
  };
  const clear = async () => {
    if (!preview?.operation || busy) return;
    const isCurrentSession = captureSession();
    setBusy(true);
    try {
      await deviceWriteRecoveryClient.clearBlockingOperation({
        attemptId: preview.operation.attemptId,
        previewToken: preview.previewToken,
        acceptLateCompletionRisk: true,
      });
      if (!isCurrentSession()) return;
      setOperations((previous) => previous.filter((operation) => operation.attemptId !== preview.operation?.attemptId));
      setCursor("");
      setPreview(undefined);
      setNotice("Wait cleared. Check the device before submitting a new request.");
      await load();
    } catch (e) {
      if (isCurrentSession()) {
        setPreview(undefined);
        setError(e instanceof Error ? e.message : "Could not clear this operation. Review it again before retrying.");
      }
    } finally {
      if (isCurrentSession()) setBusy(false);
    }
  };
  return (
    <>
      <BlockingOperationsContent
        operations={operations}
        loading={loading}
        busy={busy}
        error={error}
        notice={notice}
        hasMore={Boolean(cursor)}
        onRefresh={() => {
          setNotice("");
          refetch();
        }}
        onMore={() => void load(cursor)}
        onReview={(operation) => void review(operation)}
      />
      {preview ? (
        <ClearWaitDialog
          preview={preview}
          busy={busy}
          onClear={() => void clear()}
          onDismiss={() => setPreview(undefined)}
        />
      ) : null}
    </>
  );
}

export default function BlockingOperationsPage() {
  const canRecover = useHasPermission("devicewrite:recover");
  const generation = useSessionGeneration();
  if (!canRecover) return <p>You do not have permission to inspect or clear blocking operations.</p>;
  return <BlockingOperationsSession key={generation} />;
}
