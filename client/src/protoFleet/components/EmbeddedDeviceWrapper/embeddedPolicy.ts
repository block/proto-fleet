import { useCallback, useMemo, useState } from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import { containersClient } from "@/protoFleet/api/clients";
import { EmbeddedCapability, FanReversalResult } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import { fleetBoardEvidence } from "@/protoFleet/features/containers/boardRecoveryEvidence";
import { fleetControllerRecords } from "@/protoFleet/features/containers/controllerRecords";
import { isPermanentMenuError, useMenuRefresh } from "@/protoFleet/features/containers/useMenuRefresh";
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

const FAN_REVERSAL_REFUSALS = new Set([
  Code.InvalidArgument,
  Code.FailedPrecondition,
  Code.ResourceExhausted,
  Code.PermissionDenied,
  Code.Unimplemented,
  Code.NotFound,
]);

export const fleetFanReversal =
  (
    identifier: string,
    handleAuthErrors: (props: { error: unknown }) => void,
  ): NonNullable<AdapterPolicy["runFanReversal"]> =>
  async (durationMinutes, options) => {
    try {
      const { result } = await containersClient.runDryCoolerFanReversal(
        { deviceIdentifier: identifier, durationMinutes },
        { signal: options?.signal ?? undefined },
      );
      if (result === FanReversalResult.FINISHED) return { state: "finished" };
      if (result === FanReversalResult.STOPPED) return { state: "stopped" };
      if (result === FanReversalResult.RECOVERY_REQUIRED) return { state: "unknown", recoveryRequired: true };
      return { state: "unknown" };
    } catch (error) {
      const failure = ConnectError.from(error);
      if (failure.code === Code.Unauthenticated) {
        handleAuthErrors({ error: failure });
        throw Object.assign(new Error(failure.rawMessage), { status: 401 });
      }
      if (FAN_REVERSAL_REFUSALS.has(failure.code)) {
        throw Object.assign(new Error(failure.rawMessage), { writeOutcome: "refused" });
      }
      throw error;
    }
  };

type Lookup = {
  identifier: string;
  containerId?: bigint;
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
  const current = state.status === "ready" && state.lookup.identifier === identifier ? state.lookup : undefined;
  useMenuRefresh(`${identifier}:${retryToken}`, !!identifier, async (signal) => {
    try {
      const { container, recheckFanReversal } = await containersClient.getContainer(
        { deviceIdentifier: identifier },
        { signal, timeoutMs: 10_000 },
      );
      if (signal.aborted) return;
      if (!container || container.id <= 0n) {
        setState({ status: "ready", lookup: { identifier } });
        return;
      }
      // Keep the adapter stable while the node checks its plugin. Fleet
      // returns the capabilities in sorted order.
      const next = container.embeddedCapabilities;
      const previous = current?.capabilities;
      const unchanged = previous?.length === next.length && previous.every((cap, index) => cap === next[index]);
      setState({
        status: "ready",
        lookup: {
          identifier,
          containerId: container.id,
          name: container.name || undefined,
          capabilities: unchanged ? previous : next,
          canReadLogs: container.canReadControllerLogs,
          canReadAudit: container.canReadControllerAudit,
        },
      });
      if (recheckFanReversal) return "retry";
    } catch (error) {
      if (signal.aborted) return;
      if (current?.containerId && !isPermanentMenuError(error)) return "retry";
      handleAuthErrors({ error, onError: () => setState({ status: "failed", identifier }) });
    }
  });

  // Clear the settled state so retry shows the spinner, then re-run the lookup via the token bump.
  // A changed identifier needs no reset: the render-time guard below already reads it as pending.
  const retryPolicy = useCallback(() => {
    setState({ status: "pending" });
    setRetryToken((token) => token + 1);
  }, []);

  // Ignore a settled result that belongs to a prior identifier: a fresh lookup is already pending.
  const failed = state.status === "failed" && state.identifier === identifier;
  const policyStatus: EmbeddedPolicyStatus = current ? "ready" : failed ? "failed" : "pending";

  const capabilities = current?.capabilities;
  // A stable policy keeps the hosted adapter identity stable across renders.
  const policy = useMemo<AdapterPolicy | undefined>(() => {
    if (!capabilities) return undefined;
    const policy = policyFromCapabilities(capabilities);
    if (policy.allowed.has("fanReversal")) policy.runFanReversal = fleetFanReversal(identifier, handleAuthErrors);
    return policy;
  }, [capabilities, identifier, handleAuthErrors]);
  const { containerId, canReadLogs, canReadAudit } = current ?? {};
  const controllerRecords = useMemo<ControllerRecordsSource | undefined>(() => {
    if (!containerId || !canReadLogs) return undefined;
    const source = fleetControllerRecords(identifier, handleAuthErrors);
    return {
      // Pairing a device again can keep its identifier but give it a new container ID.
      sourceId: containerId.toString(),
      readLogs: source.readLogs,
      listAuditEvents: canReadAudit ? source.listAuditEvents : undefined,
      listBoardEvidence: fleetBoardEvidence(containerId, identifier, handleAuthErrors),
    };
  }, [containerId, identifier, handleAuthErrors, canReadLogs, canReadAudit]);
  return {
    name: current?.name,
    policy,
    controllerRecords,
    policyStatus,
    retryPolicy,
    isContainer: !!containerId,
  };
}
