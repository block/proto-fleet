import { createContext, ReactNode, useCallback, useEffect, useMemo, useState } from "react";
import { useResetDeviceStateOnMinerChange } from "./useResetDeviceStateOnMinerChange";
import { createMdkV1Definition } from "@/protoOS/api/adapters/mdkV1/definition";
import { MdkV1Adapter } from "@/protoOS/api/adapters/mdkV1/MdkV1Adapter";
import { createMdkV2Ct1Definition, mdkV2Definition } from "@/protoOS/api/adapters/mdkV2/definition";
import { MdkV2Adapter } from "@/protoOS/api/adapters/mdkV2/MdkV2Adapter";
import { applyAdapterPolicy } from "@/protoOS/api/adapters/policy";
import { MinerIdentityRefusedError, resolveMinerAdapter } from "@/protoOS/api/adapters/resolveMinerAdapter";
import type { AdapterResolution, MinerAdapter } from "@/protoOS/api/adapters/types";
import UnsupportedMiner from "@/protoOS/components/UnsupportedMiner";
import type { MinerAdapterId } from "@/protoOS/store/contract";
import { authTokensFromSlice } from "@/protoOS/store/slices/authSlice";
import useMinerStore from "@/protoOS/store/useMinerStore";
import ProgressCircular from "@/shared/components/ProgressCircular";
import type { ControllerRecordsSource } from "@/shared/features/controllerLogs/types";
import { type AdapterPolicy, READ_ONLY_POLICY } from "@/shared/types/adapterPolicy";
import type { MinerMetadata } from "@/shared/types/minerMetadata";

export type MinerHostingMode = "direct" | "fleet";

export type MinerHostingMetadata = MinerMetadata;

// Stable identity for the absent-metadata case so consumers' memoization
// (useMinerHosting) isn't busted by a fresh `{}` on every provider render.
const EMPTY_METADATA: MinerHostingMetadata = {};

// The bearer the v1 adapter decorates its own requests with. Read at request
// time so every call picks up the latest value from the store (login/refresh
// write here). Only wired in direct mode — in fleet mode the minerproxy owns
// auth, so the adapter gets no credential and decorates nothing.
const directAccessToken = () => authTokensFromSlice(useMinerStore.getState().auth).accessToken.value;

const normalizedBaseUrl = (baseUrl: string) =>
  baseUrl.length ? (baseUrl.startsWith("/") ? baseUrl : `/${baseUrl}`) : "";

type MinerHostingContextType = {
  adapter: MinerAdapter | null;
  resolution: AdapterResolution;
  minerRoot: string;
  closeButton: ReactNode | null;
  /** Host close action (the Fleet wrapper's exit and return). Absent in direct mode. */
  onClose?: () => void;
  mode: MinerHostingMode;
  metadata: MinerHostingMetadata;
  /** The write functions the host allows. Absent means the adapter is not restricted. */
  adapterPolicy?: AdapterPolicy;
  /** Host source for controller logs and the audit trail. Logs prefers it over the adapter. */
  controllerRecords?: ControllerRecordsSource;
};

// A "ready" resolution with this id is a CT1 controller: only the supported CT1
// definition yields a ready MDK v2 adapter; the generic MDK v2 probe resolves to
// "unsupported". The host gates the CT1 view on its Fleet policy; a rig does not.
const CONTAINER_ADAPTER_ID: MinerAdapterId = "mdk-v2";
// A host-built adapter reads the host's API, never the device.
const HOST_ADAPTER_ID: MinerAdapterId = "fleet";

// Reports how far the host's CT1 policy lookup has progressed. The host passes it;
// direct mode leaves it unset. "ready" covers both a resolved policy and a known
// container with none (floored to read-only).
export type EmbeddedPolicyStatus = "pending" | "ready" | "failed";

const PROBING_RESOLUTION: AdapterResolution = {
  status: "probing",
  adapterId: undefined,
  adapter: undefined,
};

const UNREACHABLE_RESOLUTION: AdapterResolution = {
  status: "unreachable",
  adapterId: undefined,
  adapter: undefined,
};

// Bound each probe request so a hung/never-responding miner can't wedge adapter
// resolution forever. A timed-out attempt aborts only that request (not the
// effect's parent signal), so resolveMinerAdapter treats it as a normal probe
// error and resolves to "unreachable" — a retryable state, not a permanent hang.
const PROBE_TIMEOUT_MS = 5000;

const MinerHostingContext = createContext<MinerHostingContextType>({
  adapter: null,
  resolution: PROBING_RESOLUTION,
  minerRoot: "",
  closeButton: null,
  mode: "direct",
  metadata: EMPTY_METADATA,
});

type MinerHostingProviderProps = {
  children: ReactNode;
  baseUrl?: string;
  minerRoot?: string;
  closeButton?: ReactNode | null;
  onClose?: () => void;
  mode?: MinerHostingMode;
  metadata?: MinerHostingMetadata;
  /** Removes the write functions that the host does not allow from the resolved adapter. */
  adapterPolicy?: AdapterPolicy;
  /**
   * How far the host's CT1 policy lookup has progressed. When the resolved adapter is a CT1, the
   * host holds the view until this is "ready" and shows a retry screen on "failed". Unset (direct
   * mode) renders the view as soon as the probe resolves.
   */
  policyStatus?: EmbeddedPolicyStatus;
  /** Re-runs the host policy lookup from the "failed" retry screen. */
  onPolicyRetry?: () => void;
  /** Reads controller records through the host when the adapter transport cannot. */
  controllerRecords?: ControllerRecordsSource;
  /** An adapter that the host builds over its own API. The provider uses it and does not probe `baseUrl`. */
  adapter?: MinerAdapter;
};

export const MinerHostingProvider = ({
  children,
  baseUrl = "",
  minerRoot = "",
  closeButton = null,
  onClose,
  mode = "direct",
  metadata = EMPTY_METADATA,
  adapterPolicy,
  policyStatus,
  onPolicyRetry,
  controllerRecords,
  adapter: hostAdapter,
}: MinerHostingProviderProps) => {
  // The normalized base is the miner's transport identity: each adapter builds
  // its own generated client for this URL, and the probe fetches against it.
  const url = normalizedBaseUrl(baseUrl);
  // The provider carries the credential to the adapter: direct mode hands v1 the
  // store bearer to decorate with; fleet mode hands none (proxy owns auth).
  const credential = mode === "direct" ? directAccessToken : undefined;
  // Fleet's miner proxy authorizes and fences MDK v2 calls per REST route; it
  // has no Connect routes, so fleet-hosted CT1 views stay on REST.
  const mdkV2Protocol = mode === "fleet" ? "rest" : "connect";
  // Each definition owns its transport construction (adapter.fromConfig builds
  // the generation-specific client for this URL), so the context imports no
  // generated runtime — only the adapter's dialect knows the wire.
  const definitions = useMemo(
    () => [
      createMdkV2Ct1Definition((match) => MdkV2Adapter.fromConfig({ baseUrl: url, protocol: mdkV2Protocol }, match)),
      mdkV2Definition,
      createMdkV1Definition(() => MdkV1Adapter.fromConfig({ baseUrl: url, getAccessToken: credential })),
    ],
    [url, credential, mdkV2Protocol],
  );
  const [resolved, setResolved] = useState<{ url: string; mode: MinerHostingMode; resolution: AdapterResolution }>(
    () => ({ url, mode, resolution: PROBING_RESOLUTION }),
  );
  // Bumped to force a re-probe (e.g. the retry button on the unreachable state).
  const [retryToken, setRetryToken] = useState(0);
  // Only surface a resolution that belongs to the *current* miner URL and hosting
  // mode. When either changes, a fresh probe is kicked off before it settles;
  // discarding the previous identity's still-pending resolution keeps us in
  // `probing` instead of flashing the prior miner's adapter (a stale-adapter
  // flash). Mode is part of the key because it selects the credential the adapter
  // is built with, so a mode flip must not surface an adapter carrying the wrong one.
  const hostResolution = useMemo<AdapterResolution | undefined>(
    () => (hostAdapter ? { status: "ready", adapterId: HOST_ADAPTER_ID, adapter: hostAdapter } : undefined),
    [hostAdapter],
  );
  const currentResolution =
    hostResolution ?? (resolved.url === url && resolved.mode === mode ? resolved.resolution : PROBING_RESOLUTION);
  // A fleet-hosted CT1 is restricted even when the host sends no policy: a known
  // container with no granted capability, or one Fleet could not describe, still
  // floors at read-only so no write survives the probe-ready/lookup-pending window.
  // Direct mode is the device talking to ProtoOS itself, so it keeps full control.
  const isFleetHostedContainer =
    mode === "fleet" && currentResolution.status === "ready" && currentResolution.adapterId === CONTAINER_ADAPTER_ID;
  const effectivePolicy = isFleetHostedContainer ? (adapterPolicy ?? READ_ONLY_POLICY) : adapterPolicy;
  // Consumers read the adapter from either field, so both carry the policy.
  const resolution = useMemo<AdapterResolution>(
    () =>
      currentResolution.status === "ready" && effectivePolicy
        ? { ...currentResolution, adapter: applyAdapterPolicy(currentResolution.adapter, effectivePolicy) }
        : currentResolution,
    [currentResolution, effectivePolicy],
  );
  const adapter = resolution.status === "ready" ? resolution.adapter : null;

  const retry = useCallback(() => {
    // Show probing immediately, then re-run the effect via the deps bump.
    setResolved({ url, mode, resolution: PROBING_RESOLUTION });
    setRetryToken((token) => token + 1);
  }, [url, mode]);

  useEffect(() => {
    if (hostAdapter) return;
    const controller = new AbortController();
    // Probe with plain fetch, not a generation-specific client: identification
    // must not depend on any one adapter's wire (probing v2 with the v1 client
    // was the coupling this removes). An adapter builds its own client only once
    // its probe matches.
    const probe = async (path: string, signal: AbortSignal): Promise<unknown> => {
      // Race the request against a per-attempt timeout: a child controller
      // aborts on timeout OR when the effect's parent signal aborts. The parent
      // signal itself is left untouched by the timeout, so a timeout reads as a
      // normal probe error (→ unreachable) while a genuine abort still rethrows.
      const attempt = new AbortController();
      const forwardAbort = () => attempt.abort();
      if (signal.aborted) {
        attempt.abort();
      } else {
        signal.addEventListener("abort", forwardAbort, { once: true });
      }
      const timeout = setTimeout(forwardAbort, PROBE_TIMEOUT_MS);
      try {
        const response = await fetch(`${url}${path}`, {
          method: "GET",
          signal: attempt.signal,
          // Match the generated client, which set referrerPolicy: "no-referrer".
          referrerPolicy: "no-referrer",
        });
        // Only a non-2xx is a probe error (→ recoverable "unreachable"). A 2xx
        // body that fails to parse is NOT an error: the generated v1 client
        // swallowed JSON-parse failures on ok responses and yielded a null body,
        // which resolveMinerAdapter reads as a well-formed non-match. Preserve
        // that so a non-miner server answering 200 with HTML on every probe path
        // lands on the terminal "unsupported" page instead of looping on retry.
        if (
          mode === "fleet" &&
          ((response.status === 502 && response.headers.get("X-Fleet-Proxy-Error") === "identity-refused") ||
            (response.status === 412 && response.headers.get("X-Fleet-Proxy-Error") === "pairing-required"))
        ) {
          throw new MinerIdentityRefusedError();
        }
        if (!response.ok) throw new Error(`Probe ${path} failed with status ${response.status}`);
        return await response.json().catch(() => null);
      } finally {
        clearTimeout(timeout);
        signal.removeEventListener("abort", forwardAbort);
      }
    };

    void resolveMinerAdapter(definitions, probe, controller.signal)
      .then((nextResolution) => {
        if (!controller.signal.aborted) setResolved({ url, mode, resolution: nextResolution });
      })
      .catch((error: unknown) => {
        if (controller.signal.aborted) return;
        console.error("Miner adapter resolution failed", error);
        setResolved({ url, mode, resolution: UNREACHABLE_RESOLUTION });
      });

    return () => controller.abort();
  }, [definitions, url, mode, retryToken, hostAdapter]);

  // baseUrl is per-miner in fleet mode, so this clears the singleton device
  // store when switching miners (no-op in direct mode, where baseUrl is fixed).
  useResetDeviceStateOnMinerChange(baseUrl);

  return (
    <MinerHostingContext.Provider
      value={{
        adapter,
        resolution,
        minerRoot,
        closeButton,
        onClose,
        mode,
        metadata,
        // The effective policy (floored for a fleet CT1) so policy readers match the adapter.
        adapterPolicy: effectivePolicy,
        controllerRecords,
      }}
    >
      {resolution.status === "unsupported" ? (
        <UnsupportedMiner adapterId={resolution.adapterId} closeButton={closeButton} />
      ) : resolution.status === "unreachable" ? (
        <UnsupportedMiner closeButton={closeButton} onRetry={retry} reason={resolution.reason} />
      ) : isFleetHostedContainer && policyStatus === "failed" ? (
        // The device answered, but Fleet could not describe its container. Offer a
        // retry rather than the view, which would otherwise render floored to read-only.
        <UnsupportedMiner closeButton={closeButton} onRetry={onPolicyRetry} />
      ) : isFleetHostedContainer && policyStatus === "pending" ? (
        // Hold the CT1 view until the policy resolves: never a window where the
        // container renders with every write control live.
        <main
          className="flex min-h-screen items-center justify-center bg-surface-base"
          data-testid="embedded-policy-pending"
        >
          {closeButton ? <div className="absolute top-6 left-6">{closeButton}</div> : null}
          <ProgressCircular indeterminate />
        </main>
      ) : (
        children
      )}
    </MinerHostingContext.Provider>
  );
};

export default MinerHostingContext;
