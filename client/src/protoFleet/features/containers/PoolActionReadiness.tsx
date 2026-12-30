import { type ReactNode, useCallback, useEffect, useState } from "react";
import { isCurrentObservation } from "./observationFreshness";
import { miningGroupsClient } from "@/protoFleet/api/clients";
import { getErrorMessage } from "@/protoFleet/api/getErrorMessage";
import Modal from "@/shared/components/Modal";

// Only mounted after an action is selected. List observations choose menu items;
// this check establishes live readiness before opening or reviewing a form.
type Props = {
  deviceIdentifiers: string[];
  enabled: boolean;
  onClose: () => void;
  children: (check: () => Promise<void>) => ReactNode;
};

export default function PoolActionReadiness(props: Props) {
  const identifiersKey = JSON.stringify([...new Set(props.deviceIdentifiers)].sort());
  return <Readiness key={`${identifiersKey}:${props.enabled}`} {...props} identifiersKey={identifiersKey} />;
}

function Readiness({ identifiersKey: key, enabled, onClose, children }: Props & { identifiersKey: string }) {
  const [ready, setReady] = useState(false);
  const [error, setError] = useState("");
  const [attempt, setAttempt] = useState(0);
  const check = useCallback(
    async (signal?: AbortSignal) => {
      const identifiers = JSON.parse(key) as string[];
      if (!identifiers.length) throw new Error("Container selection is unavailable. Refresh the list and try again.");
      // Bound controller reads for selections spanning multiple containers.
      for (let offset = 0; offset < identifiers.length; offset += 4) {
        signal?.throwIfAborted();
        await Promise.all(
          identifiers.slice(offset, offset + 4).map(async (deviceIdentifier) => {
            const state = await miningGroupsClient.getState({ deviceIdentifier }, { signal, timeoutMs: 10_000 });
            if (!isCurrentObservation(state.observedAt, Date.now()))
              throw new Error(
                "Controller configuration is unavailable or stale. Reconnect the controller and try again.",
              );
            if (!state.supported) throw new Error("This controller does not support mining groups.");
            if (state.enabled !== enabled)
              throw new Error(
                enabled
                  ? "Enable mining groups to edit module or hashboard pools and worker names. Otherwise, edit the whole container."
                  : "Mining groups are enabled. Edit pools and worker names at the module or hashboard level.",
              );
            if (state.suspended || ["pending", "applying", "blocked"].includes(state.status))
              throw new Error(
                "The container has an unfinished mining-group operation. Wait for it to finish before making changes.",
              );
          }),
        );
      }
    },
    [key, enabled],
  );
  useEffect(() => {
    const abort = new AbortController();
    void check(abort.signal)
      .then(() => {
        if (!abort.signal.aborted) setReady(true);
      })
      .catch((cause: unknown) => {
        if (!abort.signal.aborted) setError(getErrorMessage(cause));
      });
    return () => abort.abort();
  }, [check, attempt]);
  if (ready) return children(() => check());
  return (
    <Modal
      open
      title="Check container configuration"
      onDismiss={onClose}
      buttons={[
        { text: "Close", variant: "secondary", onClick: onClose },
        ...(error
          ? [
              {
                text: "Retry",
                variant: "primary" as const,
                dismissModalOnClick: false,
                onClick: () => {
                  setError("");
                  setAttempt((value) => value + 1);
                },
              },
            ]
          : []),
      ]}
    >
      <p role={error ? "alert" : "status"}>{error || "Checking controller configuration…"}</p>
    </Modal>
  );
}
