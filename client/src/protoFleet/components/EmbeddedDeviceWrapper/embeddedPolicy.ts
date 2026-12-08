import { useEffect, useMemo, useState } from "react";
import type { EmbeddedDeviceKind } from "./routeState";
import { containersClient } from "@/protoFleet/api/clients";
import { EmbeddedCapability } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import { fleetControllerRecords } from "@/protoFleet/features/containers/controllerRecords";
import { useAuthErrors } from "@/protoFleet/store";
// eslint-disable-next-line no-restricted-imports -- Fleet shell restricts the hosted protoOS adapter
import { type AdapterPolicy, type EmbeddedCapability as PolicyCapability } from "@/protoOS/api/adapters/policy";
import type { ControllerRecordsSource } from "@/shared/features/controllerLogs/types";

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

const READ_ONLY: AdapterPolicy = { allowed: new Set() };

type Lookup = {
  identifier: string;
  name?: string;
  capabilities?: EmbeddedCapability[];
  canReadLogs?: boolean;
  canReadAudit?: boolean;
};

/**
 * Container name, adapter policy, and controller records source for an embedded device. Fleet reads
 * controller records with its own RPCs, which check the log permissions at the container site. A
 * known container that Fleet cannot describe gets no write function. A device without container
 * state (an ordinary miner, or a bookmarked URL that `GetContainer` cannot read) gets no policy. The
 * proxy still decides each request.
 */
export function useEmbeddedContainerAccess(identifier: string, kind: EmbeddedDeviceKind | undefined) {
  const { handleAuthErrors } = useAuthErrors();
  const [lookup, setLookup] = useState<Lookup>();
  useEffect(() => {
    if (!identifier) return;
    const controller = new AbortController();
    containersClient
      .getContainer({ deviceIdentifier: identifier }, { signal: controller.signal })
      .then(({ container }) => {
        if (controller.signal.aborted) return;
        setLookup(
          container && container.id > 0n
            ? {
                identifier,
                name: container.name || undefined,
                capabilities: container.embeddedCapabilities,
                canReadLogs: container.canReadControllerLogs,
                canReadAudit: container.canReadControllerAudit,
              }
            : { identifier },
        );
      })
      .catch((error: unknown) => {
        if (controller.signal.aborted) return;
        handleAuthErrors({ error, onError: () => setLookup({ identifier }) });
      });
    return () => controller.abort();
  }, [identifier, handleAuthErrors]);

  const current = lookup?.identifier === identifier ? lookup : undefined;
  const isContainerKind = kind === "container" || kind === "module";
  const capabilities = current?.capabilities;
  // A stable policy keeps the hosted adapter identity stable across renders.
  const policy = useMemo<AdapterPolicy | undefined>(() => {
    if (capabilities) return policyFromCapabilities(capabilities);
    return isContainerKind ? READ_ONLY : undefined;
  }, [capabilities, isContainerKind]);
  const { canReadLogs, canReadAudit } = current ?? {};
  const controllerRecords = useMemo<ControllerRecordsSource | undefined>(() => {
    if (!canReadLogs) return undefined;
    const source = fleetControllerRecords(identifier, handleAuthErrors);
    return { readLogs: source.readLogs, listAuditEvents: canReadAudit ? source.listAuditEvents : undefined };
  }, [identifier, handleAuthErrors, canReadLogs, canReadAudit]);
  return { name: current?.name, policy, controllerRecords };
}
