import { useState } from "react";
import type {
  ControllerRollout,
  ControllerRolloutPhase,
  ControllerUpdate,
  ControllerUpdateRecord,
} from "@/protoOS/api/adapters/controllerUpdate";
import {
  type ControllerUpdateMessage,
  describeControllerUpdateProblem,
} from "@/protoOS/api/adapters/controllerUpdateMessages";
import { type ControllerUpdateActivity, useControllerUpdate } from "@/protoOS/api/hooks/useControllerUpdate";
import { Alert } from "@/shared/assets/icons";
import Button from "@/shared/components/Button";
import { ButtonProps } from "@/shared/components/ButtonGroup/types";
import Callout from "@/shared/components/Callout";
import Dialog from "@/shared/components/Dialog";
import ReleaseFilePicker from "@/shared/features/frigateUpdate/ReleaseFilePicker";
import { RELEASE_PACKAGE_FILE_KINDS } from "@/shared/features/frigateUpdate/releaseFiles";

type UpdateState = ReturnType<typeof useControllerUpdate>;

const phaseText: Record<ControllerRolloutPhase, string> = {
  verifying: "Verifying the package",
  stopping: "Stopping controller software",
  installing: "Installing",
  migrating: "Migrating the database",
  starting: "Starting controller software",
  succeeded: "Update complete",
  failed: "Update failed",
  cancelled: "Update cancelled",
  verified: "Package verified, nothing was stopped",
  abandoned: "Abandoned on the controller",
  unknown: "Checking update status…",
};

const activityText: Record<ControllerUpdateActivity, string> = {
  checking: "Checking the controllers…",
  reading: "Reading the release…",
  staging: "Copying the package to the controllers",
  starting: "Starting the update…",
  retrying: "Retrying the update…",
  cancelling: "Cancelling the update…",
  discarding: "Discarding the copied package…",
};

/** What the dialog is doing right now, if anything. */
const progressText = ({ activity, stagePercent }: UpdateState) =>
  activity === "staging"
    ? `${activityText.staging}: ${stagePercent}%. Keep this page open.`
    : activity && activityText[activity];

const time = (value: Date) => value.toLocaleTimeString();

/** A blocker, refusal or failure. It stays beside the action it explains until that state changes. */
function Problem({ message }: { message: ControllerUpdateMessage }) {
  return (
    <div role="alert">
      <Callout
        intent="danger"
        prefixIcon={<Alert />}
        title={message.title}
        subtitle={
          message.detail || message.code ? (
            <>
              {message.detail ? <span className="block">{message.detail}</span> : null}
              {message.code ? <span className="block text-200">{message.code}</span> : null}
            </>
          ) : undefined
        }
      />
    </div>
  );
}

function Problems({ messages }: { messages: ControllerUpdateMessage[] }) {
  return messages.map((message) => <Problem key={message.title} message={message} />);
}

function ControllerProgress({ rollout }: { rollout: ControllerRollout }) {
  return (
    <ul className="space-y-3" aria-label="Controller update progress">
      {rollout.instances.map((instance) => (
        <li key={instance.instanceId}>
          <p>{instance.instanceId}</p>
          <p className="text-text-primary-70">
            {[
              instance.phase,
              instance.runningVersion && `version ${instance.runningVersion}`,
              instance.lastContact && `last report ${time(instance.lastContact)}`,
              instance.contactStale && "no recent report",
            ]
              .filter(Boolean)
              .join(" · ")}
          </p>
          {instance.problem ? (
            <p className="text-text-critical">
              {describeControllerUpdateProblem(instance.problem.code, instance.problem.message).title}
            </p>
          ) : null}
        </li>
      ))}
    </ul>
  );
}

/** An update the controllers have, or one whose Start is being confirmed. */
function RolloutProgress({ state }: { state: UpdateState }) {
  const { rollout, record } = state;
  const waiting = state.lost
    ? "The controllers no longer have a record of this update."
    : "Checking whether the update started…";
  return (
    <>
      <p>
        Controller software {rollout?.fromVersion || "—"} → {rollout?.targetVersion || record?.targetVersion || "—"}
      </p>
      <p role="status">{progressText(state) ?? (rollout ? phaseText[rollout.phase] : waiting)}</p>
      {state.servedByMaintenance ? (
        <p>
          The controller software is stopped for the update, and the controller's maintenance service is answering. Keep
          this page open: it can't load again until the controller software restarts.
        </p>
      ) : null}
      {state.unanswered ? (
        <p role="status" className="text-text-primary-70">
          The controller isn't answering ({state.unanswered}). The controller software restarts during the update, so
          this can take a few minutes.
          {state.lastAnswer ? ` Last answer at ${time(state.lastAnswer)}.` : ""}
        </p>
      ) : null}
      {rollout?.problem ? (
        <Problem message={describeControllerUpdateProblem(rollout.problem.code, rollout.problem.message)} />
      ) : null}
      {rollout?.nextStep ? <p>{rollout.nextStep}</p> : null}
      <Problems messages={state.alerts} />
      {rollout?.instances.length ? <ControllerProgress rollout={rollout} /> : null}
      {rollout ? (
        <p className="text-200 break-all text-text-primary-70">
          {[
            rollout.actor && `Started by ${rollout.actor}`,
            rollout.releaseKeyId && `Signed by key ${rollout.releaseKeyId}`,
          ]
            .filter(Boolean)
            .join(" · ")}
        </p>
      ) : null}
    </>
  );
}

function CopyStatus({ state }: { state: UpdateState }) {
  const progress = progressText(state);
  if (progress) return <p role="status">{progress}</p>;
  const copied = state.record?.step === "staged";
  if (state.fromAnotherTab)
    return (
      <div role="alert">
        <Callout
          intent="warning"
          prefixIcon={<Alert />}
          title={copied ? "Another tab copied this package." : "Another tab started this copy."}
          subtitle={
            copied
              ? "Check the version before you start the update."
              : "Wait for the copy to finish. If it stopped, select Discard."
          }
        />
      </div>
    );
  if (copied) return <p role="status">The controllers have the package. The update has not started.</p>;
  if (state.resumable) return <p role="status">The copy stopped. Select Copy again to resume.</p>;
  return (
    <p role="status">
      The copy is incomplete. If another tab is copying the package, wait. Otherwise, select Discard and choose the
      files again.
    </p>
  );
}

function CopiedPackage({ state, record }: { state: UpdateState; record: ControllerUpdateRecord }) {
  return (
    <>
      <p className="break-all">
        Version {record.targetVersion} · {record.packageName}
      </p>
      <CopyStatus state={state} />
      {record.notStarted ? <Problem message={record.notStarted} /> : null}
      <Problems messages={state.alerts} />
    </>
  );
}

/** Choosing a release and seeing what it would change on each controller. */
function ReleaseChoice({ state }: { state: UpdateState }) {
  const { pkg, plan } = state;
  const progress = progressText(state);
  return (
    <>
      <Problems messages={state.alerts} />
      <p>The update restarts the software on each controller.</p>
      <ReleaseFilePicker
        kinds={RELEASE_PACKAGE_FILE_KINDS}
        files={state.files}
        onChange={(files) => void state.choose(files)}
        onReject={state.reject}
        emptyHint="Select the .deb, release statement and signature."
        inputLabel="Controller software release files"
        disabled={state.busy}
      />
      {pkg ? (
        <div className="break-all">
          <p>
            Version {pkg.version} · {pkg.architecture}
            {pkg.issuedAt ? ` · released ${pkg.issuedAt.slice(0, 10)}` : ""}
          </p>
          <p className="text-200 text-text-primary-70">SHA-256 {pkg.sha256}</p>
        </div>
      ) : null}
      {plan?.controllers.length ? (
        <ul className="space-y-1" aria-label="Controllers">
          {plan.controllers.map((controller) => (
            <li key={controller.instanceId} className="flex justify-between gap-4">
              <span>{controller.instanceId}</span>
              <span className="text-text-primary-70">
                Version {controller.runningVersion || "—"}
                {pkg ? ` → ${pkg.version}` : ""}
              </span>
            </li>
          ))}
        </ul>
      ) : null}
      {progress ? <p role="status">{progress}</p> : null}
      <Problems messages={(plan?.blockers ?? []).map((title) => ({ title }))} />
    </>
  );
}

export default function ControllerSoftwareUpdate({
  update,
  deviceId,
  duringDowntime = false,
}: {
  update: ControllerUpdate;
  deviceId: string;
  /** During downtime, show only the tracked update and open its dialog. */
  duringDowntime?: boolean;
}) {
  const state = useControllerUpdate(update, deviceId);
  const [open, setOpen] = useState(duringDowntime);
  const [confirmingRelease, setConfirmingRelease] = useState(false);
  const { record, rollout, pkg, plan } = state;
  const close = () => {
    if (!state.busy) setOpen(false);
  };
  const tracking = !!state.following;
  const hasUpdate = tracking || !!record;
  const title = hasUpdate ? "Controller software update" : "Update controller software";
  const ready = !!pkg && !!plan && !plan.blockers.length && !record;
  const releasing = confirmingRelease && hasUpdate;

  const dialogBody = () => {
    if (tracking) return <RolloutProgress state={state} />;
    if (record) return <CopiedPackage state={state} record={record} />;
    return <ReleaseChoice state={state} />;
  };

  const buttons: ButtonProps[] = [{ text: "Close", variant: "secondary", disabled: state.busy, onClick: close }];
  const stopTrackingButton: ButtonProps = {
    text: "Stop tracking",
    variant: "secondary",
    disabled: state.busy,
    onClick: () => setConfirmingRelease(true),
  };
  if (state.activity === "staging") buttons.push({ text: "Stop copying", variant: "primary", onClick: state.abort });
  else if (tracking) {
    if (rollout?.ended && !rollout.retryable)
      buttons.push({
        text: "Done",
        variant: "primary",
        onClick: () => {
          state.release();
          setOpen(false);
        },
      });
    else {
      // During downtime, a poll can go unanswered. Keep tracking so the operator can still retry or cancel.
      if (!duringDowntime && (state.lost || state.unanswered)) buttons.push(stopTrackingButton);
      if (rollout?.cancellable)
        buttons.push({ text: "Cancel update", variant: "secondary", disabled: state.busy, onClick: state.cancel });
      if (rollout?.retryable)
        buttons.push({ text: "Retry", variant: "primary", disabled: state.busy, onClick: state.retry });
    }
  } else if (record) {
    // A controller that stays unreachable can never confirm the discard, and the copy would block every later update.
    if (state.discardFailed) buttons.push(stopTrackingButton);
    buttons.push({ text: "Discard", variant: "secondary", disabled: state.busy, onClick: state.discard });
    if (record.step === "staged")
      buttons.push({ text: "Start update", variant: "primary", disabled: state.busy, onClick: state.start });
    else if (state.resumable)
      buttons.push({ text: "Copy again", variant: "primary", disabled: state.busy, onClick: state.install });
  } else buttons.push({ text: "Update", variant: "primary", disabled: state.busy || !ready, onClick: state.install });

  if (duringDowntime && !tracking) return null;
  return (
    <div className="mt-6 flex justify-center">
      <Button
        variant="secondary"
        size="compact"
        onClick={() => {
          setOpen(true);
          if (!hasUpdate) void state.check();
        }}
      >
        {hasUpdate ? "Controller software update status" : "Update controller software"}
      </Button>
      {open ? (
        <Dialog title={title} manageFocus inert={releasing} onDismiss={close} buttons={buttons}>
          <div className="space-y-4 text-300">{dialogBody()}</div>
        </Dialog>
      ) : null}
      {open && releasing ? (
        <Dialog
          title="Stop tracking this update?"
          subtitle={
            tracking
              ? "This browser will no longer show it. Nothing changes on the controllers."
              : "This browser will no longer show it. The copied package may stay on the controllers, and it can't be discarded from here afterwards."
          }
          subtitleSize="text-300"
          manageFocus
          onDismiss={() => setConfirmingRelease(false)}
          buttons={[
            { text: "Keep tracking", variant: "secondary", onClick: () => setConfirmingRelease(false) },
            {
              text: "Stop tracking",
              variant: "primary",
              onClick: () => {
                state.release();
                setConfirmingRelease(false);
              },
            },
          ]}
        />
      ) : null}
    </div>
  );
}
