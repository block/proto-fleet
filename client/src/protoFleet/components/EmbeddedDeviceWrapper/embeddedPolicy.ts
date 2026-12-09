import { useCallback, useEffect, useMemo, useState } from "react";
import { containersClient } from "@/protoFleet/api/clients";
import { EmbeddedCapability } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import { fleetControllerRecords } from "@/protoFleet/features/containers/controllerRecords";
import { useAuthErrors } from "@/protoFleet/store";
import type { ControllerRecordsSource } from "@/shared/features/controllerLogs/types";
import { type AdapterPolicy, type EmbeddedCapability as PolicyCapability } from "@/shared/types/adapterPolicy";

const POLICY_CAPABILITY: Partial<Record<EmbeddedCapability, PolicyCapability>> = {
  [EmbeddedCapability.MINING]: "mining",
  [EmbeddedCapability.IDENTIFY]: "identify",
  [EmbeddedCapability.POWER_TARGET]: "powerTarget",
  [EmbeddedCapability.PLANT_CONTROLS]: "plantControls",
  [EmbeddedCapability.PLANT_ALARMS]: "plantAlarms",
  [EmbeddedCapability.FAN_REVERSAL]: "fanReversal",
  [EmbeddedCapability.MAIN_BREAKER]: "mainBreaker",
  [EmbeddedCapability.POWER_FEEDS]: "powerFeeds",
  [EmbeddedCapability.MODULE_VOLTAGE]: "moduleVoltage",
  [EmbeddedCapability.RUN_IN]: "runIn",
};

/** Maps the server capability list to the hosted adapter policy. Unknown values grant nothing. */
export const policyFromCapabilities = (capabilities: readonly EmbeddedCapability[]): AdapterPolicy => ({
  allowed: new Set(
    capabilities.flatMap((capability) => {
      const allowed = POLICY_CAPABILITY[capability];
      return allowed ? [allowed] : [];
    }),
  ),
});

type Lookup = {
  identifier: string;
  isContainer: boolean;
  name?: string;
  capabilities?: EmbeddedCapability[];
  canReadLogs?: boolean;
  canReadAudit?: boolean;
};

type LookupState =
  { status: "pending" } | { status: "ready"; lookup: Lookup } | { status: "failed"; identifier: string };

/** Whether Fleet has described the device yet, so the host can gate the CT1 view on it. */
export type EmbeddedPolicyStatus = "pending" | "ready" | "failed";

/**
 * Container name, adapter policy, and controller records source for an embedded device. Fleet reads
 * controller records with its own RPCs, which check the log permissions at the container site. A
 * known container that Fleet cannot describe gets no write function (the host floors a CT1 at
 * read-only). A device without container state (an ordinary miner, or a bookmarked URL that
 * `GetContainer` reports no container for) gets no policy. The proxy still decides each request.
 *
 * `policyStatus` reports the lookup's progress so the host can hold the CT1 view until the record
 * resolves (never a window with every control live) and show a retry screen when it fails.
 * `retryPolicy` re-runs the lookup.
 */
export function useEmbeddedContainerAccess(identifier: string) {
  const { handleAuthErrors } = useAuthErrors();
  const [state, setState] = useState<LookupState>({ status: "pending" });
  // Bumped by retryPolicy to re-run the lookup after a failure.
  const [retryToken, setRetryToken] = useState(0);
  useEffect(() => {
    if (!identifier) return;
    const controller = new AbortController();
    containersClient
      .getContainer({ deviceIdentifier: identifier }, { signal: controller.signal })
      .then(({ container }) => {
        if (controller.signal.aborted) return;
        setState({
          status: "ready",
          lookup:
            container && container.id > 0n
              ? {
                  identifier,
                  isContainer: true,
                  name: container.name || undefined,
                  capabilities: container.embeddedCapabilities,
                  canReadLogs: container.canReadControllerLogs,
                  canReadAudit: container.canReadControllerAudit,
                }
              : { identifier, isContainer: false },
        });
      })
      .catch((error: unknown) => {
        if (controller.signal.aborted) return;
        handleAuthErrors({ error, onError: () => setState({ status: "failed", identifier }) });
      });
    return () => controller.abort();
  }, [identifier, handleAuthErrors, retryToken]);

  // Clear the settled state so retry shows the spinner, then re-run the lookup via the token bump.
  // A changed identifier needs no reset: the render-time guard below already reads it as pending.
  const retryPolicy = useCallback(() => {
    setState({ status: "pending" });
    setRetryToken((token) => token + 1);
  }, []);

  // Ignore a settled result that belongs to a prior identifier: a fresh lookup is already pending.
  const current = state.status === "ready" && state.lookup.identifier === identifier ? state.lookup : undefined;
  const failed = state.status === "failed" && state.identifier === identifier;
  const policyStatus: EmbeddedPolicyStatus = current ? "ready" : failed ? "failed" : "pending";

  const capabilities = current?.capabilities;
  // A stable policy keeps the hosted adapter identity stable across renders.
  const policy = useMemo<AdapterPolicy | undefined>(
    () => (capabilities ? policyFromCapabilities(capabilities) : undefined),
    [capabilities],
  );
  const { canReadLogs, canReadAudit } = current ?? {};
  const controllerRecords = useMemo<ControllerRecordsSource | undefined>(() => {
    if (!canReadLogs) return undefined;
    const source = fleetControllerRecords(identifier, handleAuthErrors);
    return { readLogs: source.readLogs, listAuditEvents: canReadAudit ? source.listAuditEvents : undefined };
  }, [identifier, handleAuthErrors, canReadLogs, canReadAudit]);
  return {
    name: current?.name,
    policy,
    controllerRecords,
    policyStatus,
    retryPolicy,
    isContainer: current?.isContainer,
  };
}
