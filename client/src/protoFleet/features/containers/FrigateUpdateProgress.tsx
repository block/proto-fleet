import { useCallback, useRef, useState } from "react";
import {
  describeFrigateError,
  FRIGATE_UPDATE_RUNBOOK_URL,
  frigateRolloutPhaseLabel,
  frigateStateLabel,
  timestampSeconds,
  type UpdatableKindRules,
} from "./frigateUpdate";
import { FrigateUpdateState, type UpdateJob } from "@/protoFleet/api/generated/frigateupdate/v1/frigateupdate_pb";
import { getErrorMessage } from "@/protoFleet/api/getErrorMessage";
import { isFrigateUpdateActive, useFrigateUpdateActions } from "@/protoFleet/api/useFrigateUpdates";
import { useTicketOperationKey } from "@/protoFleet/features/maintenance/idempotency";
import { Alert, Info } from "@/shared/assets/icons";
import Button, { sizes, variants } from "@/shared/components/Button";
import Callout from "@/shared/components/Callout";
import { ConfirmDialog } from "@/shared/components/Dialog";
import ProgressCircular from "@/shared/components/ProgressCircular";
import { pushToast, STATUSES } from "@/shared/features/toaster";
import { formatTimestamp } from "@/shared/utils/formatTimestamp";

type Confirming = "retry" | "cancel" | undefined;

/** The progress of one update job, for the update dialog. */
export default function FrigateUpdateProgress({
  job,
  rules,
  error,
  onChanged,
  onStartAgain,
}: {
  job: UpdateJob;
  rules: UpdatableKindRules;
  /** Why the last read of the job failed. The job shown is the last one read. */
  error?: string;
  onChanged: () => void;
  onStartAgain: () => void;
}) {
  const { retryUpdate, cancelUpdate } = useFrigateUpdateActions();
  const { keyFor, reset } = useTicketOperationKey();
  const [confirming, setConfirming] = useState<Confirming>();
  const [busy, setBusy] = useState(false);
  const [actionError, setActionError] = useState<string>();
  const inFlight = useRef(false);

  const close = useCallback(() => {
    setConfirming(undefined);
    setActionError(undefined);
    reset();
  }, [reset]);

  const confirm = useCallback(async () => {
    if (inFlight.current || !confirming) return;
    inFlight.current = true;
    setBusy(true);
    setActionError(undefined);
    try {
      // The key lives as long as the confirmation, so resubmitting the same
      // action after a failure reuses it.
      const key = keyFor({ action: confirming, jobId: job.jobId });
      let message = `${rules.title} update retry requested.`;
      if (confirming === "cancel") {
        // Only a cancelled job has really stopped: a cancel can wait for a
        // call that is still in flight.
        const updated = await cancelUpdate(job.jobId, key);
        message =
          updated?.state === FrigateUpdateState.CANCELLED ? `${rules.title} update cancelled.` : rules.cancel.pending;
      } else {
        await retryUpdate(job.jobId, key);
      }
      pushToast({ message, status: STATUSES.success });
      close();
      onChanged();
    } catch (cause) {
      setActionError(
        getErrorMessage(cause, confirming === "retry" ? "Couldn't retry the update." : "Couldn't cancel the update."),
      );
    } finally {
      inFlight.current = false;
      setBusy(false);
    }
  }, [cancelUpdate, close, confirming, job.jobId, keyFor, onChanged, retryUpdate, rules]);

  const active = isFrigateUpdateActive(job);
  const phase = frigateRolloutPhaseLabel(job.rolloutPhase);
  const failure = job.errorCode || job.errorMessage ? describeFrigateError(job.errorCode, job.errorMessage) : undefined;
  const unreachableSince = timestampSeconds(job.unreachableSince);
  const stateLine = [
    frigateStateLabel(job.state),
    phase && job.state === FrigateUpdateState.RUNNING ? phase : undefined,
    job.cancelRequestedAt && job.state === FrigateUpdateState.STARTING ? "cancel requested" : undefined,
  ]
    .filter(Boolean)
    .join(": ");
  const canStartAgain =
    rules.startAgain && (job.state === FrigateUpdateState.FAILED || job.state === FrigateUpdateState.CANCELLED);

  return (
    <div className="flex flex-col gap-4" data-testid="frigate-update-progress">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <div
            role="status"
            className="flex items-center gap-2 text-emphasis-300 text-text-primary"
            data-testid="frigate-update-state"
          >
            {active ? <ProgressCircular indeterminate size={16} /> : null}
            {stateLine}
          </div>
          <div className="text-200 text-text-primary-70">
            {job.fromVersion ? `${job.fromVersion} to ${job.targetVersion}` : `To ${job.targetVersion}`}
          </div>
        </div>
        <div className="flex gap-2">
          {job.retryable && rules.retryConfirm ? (
            <Button
              variant={variants.primary}
              size={sizes.compact}
              text="Retry"
              onClick={() => setConfirming("retry")}
            />
          ) : null}
          {job.cancellable ? (
            <Button
              variant={variants.secondary}
              size={sizes.compact}
              text="Cancel update"
              onClick={() => setConfirming("cancel")}
            />
          ) : null}
        </div>
      </div>
      {error ? (
        <p role="alert" className="text-300 text-intent-critical-text">
          {error}
        </p>
      ) : null}
      {job.servedByMaintenance ? (
        <Callout
          intent="information"
          prefixIcon={<Info />}
          title="The controller software is stopped for the install."
          subtitle="The maintenance service is answering for this container. Status keeps updating, and the controller software restarts on its own."
          testId="frigate-update-maintenance"
        />
      ) : null}
      {unreachableSince ? (
        <Callout
          intent="warning"
          prefixIcon={<Alert />}
          title="Fleet can't reach either controller."
          subtitle={`No answer since ${formatTimestamp(unreachableSince, { includeSeconds: true })}. The update continues on the controllers.`}
          testId="frigate-update-unreachable"
        />
      ) : null}
      {failure ? (
        <Callout
          intent="danger"
          prefixIcon={<Alert />}
          title={failure.title}
          subtitle={`${failure.detail ? `${failure.detail} ` : ""}Code: ${failure.code || "unknown"}`}
          testId="frigate-update-error"
        />
      ) : null}
      {job.nextStep ? (
        <p className="text-300 text-text-primary" data-testid="frigate-update-next-step">
          <span className="text-emphasis-300">Next step: </span>
          {job.nextStep}
        </p>
      ) : null}
      {job.instances.length > 0 ? (
        <ul aria-label="Controller progress" className="flex flex-col gap-2">
          {job.instances.map((instance) => {
            const { status, details } = rules.instanceProgress(instance, job);
            const instanceFailure =
              instance.errorCode || instance.errorMessage
                ? describeFrigateError(instance.errorCode, instance.errorMessage)
                : undefined;
            return (
              <li
                key={instance.instanceId}
                className="flex flex-col gap-1 rounded-lg border border-border-5 p-3"
                data-testid={`frigate-instance-${instance.instanceId}`}
              >
                <div className="text-emphasis-300 text-text-primary">{instance.instanceId}</div>
                <div className="text-300 text-text-primary">{status}</div>
                {details.length > 0 ? (
                  <div className="flex flex-wrap gap-x-3 text-200 text-text-primary-70">
                    {details.map((detail) => (
                      <span key={detail}>{detail}</span>
                    ))}
                  </div>
                ) : null}
                {instanceFailure ? (
                  <div role="alert" className="text-200 text-intent-critical-text">
                    {instanceFailure.title}
                    {instanceFailure.detail ? ` ${instanceFailure.detail}` : ""} Code:{" "}
                    {instanceFailure.code || "unknown"}
                  </div>
                ) : null}
              </li>
            );
          })}
        </ul>
      ) : null}
      {failure || job.retryable ? (
        <a
          href={FRIGATE_UPDATE_RUNBOOK_URL}
          target="_blank"
          rel="noopener noreferrer"
          className="text-300 text-core-accent-fill underline"
        >
          {rules.title} update guide
        </a>
      ) : null}
      {canStartAgain ? (
        <div>
          <Button variant={variants.primary} size={sizes.compact} text="Start again" onClick={onStartAgain} />
        </div>
      ) : null}
      {confirming ? (
        <ConfirmDialog
          open
          title={confirming === "retry" ? `Retry the ${rules.noun} update?` : `Cancel the ${rules.noun} update?`}
          testId={`frigate-update-${confirming}-dialog`}
          confirmText={confirming === "retry" ? "Retry update" : "Cancel update"}
          confirmVariant={confirming === "retry" ? variants.primary : variants.danger}
          cancelText={confirming === "retry" ? "Not now" : "Keep update"}
          busy={busy}
          whileBusy="locked"
          onConfirm={() => void confirm()}
          onDismiss={close}
        >
          <p className="text-300 text-text-primary-70">
            {confirming === "retry" ? rules.retryConfirm : rules.cancel.confirm}
          </p>
          {actionError ? (
            <p role="alert" className="mt-3 text-intent-critical-text">
              {actionError}
            </p>
          ) : null}
        </ConfirmDialog>
      ) : null}
    </div>
  );
}
