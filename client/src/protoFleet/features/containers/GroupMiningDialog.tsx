import { useEffect, useRef, useState } from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import { miningGroupsClient } from "@/protoFleet/api/clients";
import type { MiningReview } from "@/protoFleet/api/generated/mininggroups/v1/mininggroups_pb";
import { getErrorMessage } from "@/protoFleet/api/getErrorMessage";
import { useFleetStore } from "@/protoFleet/store";
import Modal from "@/shared/components/Modal";
import { newUUID } from "@/shared/utils/uuid";

type Props = {
  moduleIds?: bigint[];
  hashboardIds?: bigint[];
  mining: boolean;
  onClose: () => void;
  onComplete?: () => void;
};

export default function GroupMiningDialog({ moduleIds, hashboardIds, mining, onClose, onComplete }: Props) {
  const [reviews, setReviews] = useState<MiningReview[]>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [invalid, setInvalid] = useState(false);
  const [complete, setComplete] = useState(false);
  const [messages, setMessages] = useState<Record<string, string>>({});
  const [refresh, setRefresh] = useState(0);
  const submissions = useRef(new Map<string, { requestId: string; complete?: boolean }>());
  const mounted = useRef(true);
  const submitting = useRef(false);
  const generation = useRef(useFleetStore.getState().auth.sessionGeneration);
  const current = () => mounted.current && generation.current === useFleetStore.getState().auth.sessionGeneration;
  const selection = JSON.stringify({ moduleIds: moduleIds?.map(String), hashboardIds: hashboardIds?.map(String) });
  useEffect(() => {
    mounted.current = true;
    const abort = new AbortController();
    const ids = JSON.parse(selection) as { moduleIds?: string[]; hashboardIds?: string[] };
    void miningGroupsClient
      .reviewMining(
        { moduleIds: ids.moduleIds?.map(BigInt), hashboardIds: ids.hashboardIds?.map(BigInt), mining },
        { signal: abort.signal, timeoutMs: 15_000 },
      )
      .then((result) => {
        if (current() && !abort.signal.aborted) setReviews(result.groups);
      })
      .catch((cause) => {
        if (current() && !abort.signal.aborted) setError(getErrorMessage(cause));
      });
    return () => {
      mounted.current = false;
      abort.abort();
    };
  }, [selection, mining, refresh]);
  const action = mining ? "Start mining group" : "Stop mining group";
  const submit = async () => {
    if (!reviews?.length || submitting.current || !current()) return;
    submitting.current = true;
    setBusy(true);
    setError("");
    try {
      // One durable operation per group. Complete a container's current operation
      // before sending the next; retries retain the reviewed payload and request ID.
      for (const review of reviews) {
        if (!current()) return;
        const key = `${review.deviceIdentifier}:${review.groupId}`;
        let saved = submissions.current.get(key);
        if (saved?.complete) continue;
        saved ??= { requestId: newUUID() };
        submissions.current.set(key, saved);
        const response = await miningGroupsClient.setMining(
          {
            deviceIdentifier: review.deviceIdentifier,
            groupId: review.groupId,
            hashboardIds: review.boards.map((board) => board.hashboardId),
            reviewToken: review.reviewToken,
            requestId: saved.requestId,
            mining,
          },
          { timeoutMs: 15_000 },
        );
        let settled = false;
        for (let attempt = 0; attempt < 15; attempt++) {
          if (!current()) return;
          const state = await miningGroupsClient.getState(
            { deviceIdentifier: review.deviceIdentifier },
            { timeoutMs: 10_000 },
          );
          if (!current()) return;
          if (state.operationId !== response.operationId)
            throw new ConnectError(
              "Another container change started. Review the hashboards again.",
              Code.FailedPrecondition,
            );
          setMessages((previous) => ({ ...previous, [key]: state.message }));
          if (state.status === "failed") throw new ConnectError(state.message, Code.FailedPrecondition);
          if (state.status === "complete") {
            saved.complete = true;
            settled = true;
            break;
          }
          if (state.status === "blocked") throw new Error(state.message);
          await new Promise((resolve) => window.setTimeout(resolve, 2000));
        }
        if (!settled)
          throw new Error("The request is still pending. Check again to continue with the remaining groups.");
      }
      if (current()) {
        setComplete(true);
        onComplete?.();
      }
    } catch (cause) {
      if (current()) {
        setError(getErrorMessage(cause));
        setInvalid(
          [Code.FailedPrecondition, Code.Aborted, Code.PermissionDenied, Code.InvalidArgument].includes(
            ConnectError.from(cause).code,
          ),
        );
      }
    } finally {
      submitting.current = false;
      if (current()) setBusy(false);
    }
  };
  const reviewAgain = () => {
    setReviews(undefined);
    setError("");
    setInvalid(false);
    setMessages({});
    submissions.current.clear();
    setRefresh((value) => value + 1);
  };
  return (
    <Modal
      open
      manageFocus
      title={`${action}?`}
      dialogLabel={`${action}?`}
      onDismiss={busy ? undefined : onClose}
      buttons={[
        {
          text: complete ? "Done" : submissions.current.size ? "Close" : "Cancel",
          variant: "secondary",
          disabled: busy,
          dismissModalOnClick: false,
          onClick: onClose,
        },
        ...(!complete
          ? [
              {
                text:
                  invalid || (!reviews && error)
                    ? "Review again"
                    : busy
                      ? "Sending request…"
                      : submissions.current.size
                        ? "Check again"
                        : action,
                variant: "primary" as const,
                disabled: busy || (!reviews && !error),
                dismissModalOnClick: false,
                onClick: invalid || (!reviews && error) ? reviewAgain : () => void submit(),
              },
            ]
          : []),
      ]}
    >
      <div className="flex flex-col gap-4">
        {!complete ? (
          <p>
            Starting or stopping mining applies to all hashboards in the same mining group. These hashboards share a
            pool configuration.
          </p>
        ) : null}
        {!reviews && !error ? <p role="status">Checking affected hashboards…</p> : null}
        {reviews?.map((review) => {
          const key = `${review.deviceIdentifier}:${review.groupId}`;
          return (
            <div key={key} className="flex flex-col gap-2">
              <p>
                {review.deviceIdentifier} · {review.boards.length} affected hashboards
              </p>
              <ul aria-label="Affected hashboards" className="max-h-48 list-disc overflow-y-auto pl-5">
                {review.boards.map((board) => (
                  <li key={String(board.hashboardId)}>{board.name || board.macAddress}</li>
                ))}
              </ul>
              {!complete && review.mining === mining ? (
                <p>{mining ? "Start" : "Stop"} is already requested. Check hashboard status for observed hashing.</p>
              ) : null}
              {messages[key] && !complete ? <p role="status">{messages[key]}</p> : null}
            </div>
          );
        })}
        {complete ? <p role="status">{mining ? "Start" : "Stop"} requested for all affected hashboards.</p> : null}
        {error ? (
          <p role="alert" className="text-intent-critical-fill">
            {error}
          </p>
        ) : null}
        {error && submissions.current.size > 0 ? (
          <p>Accepted requests continue if you close. Remaining groups have not been sent.</p>
        ) : null}
      </div>
    </Modal>
  );
}
