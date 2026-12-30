import { useCallback, useEffect, useRef, useState } from "react";
import { create } from "@bufbuild/protobuf";
import Miners from "./Miners";
import type { DiscoveryDevice, MinerDiscoveryMode, RemoteDiscoveryReadiness } from "./types";
import { DeviceClass } from "@/protoFleet/api/generated/common/v1/common_pb";
import { DeviceIdentifierListSchema } from "@/protoFleet/api/generated/common/v1/device_selector_pb";
import { DeviceSelectorSchema } from "@/protoFleet/api/generated/minercommand/v1/command_pb";
import {
  DiscoverRequest,
  DiscoverRequestSchema,
  PairRequestSchema,
} from "@/protoFleet/api/generated/pairing/v1/pairing_pb";
import { type FleetNodeItem, useFleetNodes } from "@/protoFleet/api/useFleetNodes";
import { useForemanImport } from "@/protoFleet/api/useForemanImport";
import { useMinerPairing } from "@/protoFleet/api/useMinerPairing";
import { useNetworkInfo } from "@/protoFleet/api/useNetworkInfo";
import { useOnboardedStatus } from "@/protoFleet/api/useOnboardedStatus";
import { defaultTimeout } from "@/protoFleet/features/onboarding/constants";
import { useHasPermission } from "@/protoFleet/store";
import { discoveryBlocker } from "@/protoFleet/utils/fleetNodeDiscovery";
import { minerDiscoveryModes } from "@/shared/components/Setup/miners.constants";
import { pushToast, removeToast, STATUSES as TOAST_STATUSES } from "@/shared/features/toaster";
import { useNavigate } from "@/shared/hooks/useNavigate";
import { countLabel } from "@/shared/utils/countLabel";
import { ManualDiscoveryTargets } from "@/shared/utils/ipParsing";

// Show a toast if pairing takes longer than this threshold
const LONG_PAIRING_THRESHOLD_MS = 3000;

type MinersPageProps = {
  /**
   * Discovery mode determines the flow context and post-pairing behavior:
   * - 'onboarding': Used during initial setup flow, navigates to home after pairing
   * - 'pairing': Used for adding miners to existing fleet, calls onExit and reloads after pairing
   * @default 'onboarding'
   */
  mode?: MinerDiscoveryMode;
  /**
   * Callback invoked when user exits the discovery flow (e.g., cancels scan)
   * Only used when mode is 'pairing'
   */
  onExit?: () => void;
  /** Callback to notify that pairing completed (triggers CompleteSetup refresh) */
  onPairingCompleted?: () => void;
  /** Callback to refetch the fleet miner list */
  onRefetchMiners?: () => void;
};

const MinersPage = ({ mode = "onboarding", onExit, onPairingCompleted, onRefetchMiners }: MinersPageProps) => {
  const navigate = useNavigate();

  const { data: networkInfo, pending: networkInfoPending } = useNetworkInfo();

  const { discover, pairingPending, pair } = useMinerPairing();
  const { listFleetNodes } = useFleetNodes();
  const canPairMiners = useHasPermission("miner:pair");
  const canAddMiners = mode === "onboarding" || canPairMiners;
  const canReadFleetNodes = useHasPermission("fleetnode:read");
  const [fleetNodes, setFleetNodes] = useState<FleetNodeItem[]>([]);
  const { importPending: foremanImportPending, importFromForeman, completeImport } = useForemanImport();
  const [scanDiscoveryPending, setScanDiscoveryPending] = useState(false);
  const [manualDiscoveryPending, setManualDiscoveryPending] = useState(false);
  const discoveryAbortController = useRef<AbortController>(new AbortController());
  const longPairingToastShown = useRef(false);
  const loadingToastIds = useRef<number[]>([]);
  const foremanCredsRef = useRef<{ apiKey: string; clientId: string } | null>(null);

  const [foundMiners, setFoundMiners] = useState<DiscoveryDevice[]>([]);
  const [warnings, setWarnings] = useState<string[]>([]);
  const [lastDiscoveryMode, setLastDiscoveryMode] = useState<string>(minerDiscoveryModes.scan);
  const [lastManualTargets, setLastManualTargets] = useState<ManualDiscoveryTargets | null>(null);
  const [remoteDiscoveryReadiness, setRemoteDiscoveryReadiness] = useState<RemoteDiscoveryReadiness>("none");
  const coverageRequestState = useRef({ latestId: 0 });

  const refreshRemoteDiscoveryCoverage = useCallback(() => {
    if (!canPairMiners) return;

    const requestState = coverageRequestState.current;
    const requestId = ++requestState.latestId;
    void listFleetNodes()
      .then((nodes) => {
        if (requestId !== requestState.latestId) return;
        setFleetNodes(nodes);
        const blockers = nodes.map((node) => discoveryBlocker(node, canReadFleetNodes));
        if (nodes.some((node) => node.discoveryCoverageDegraded)) {
          setRemoteDiscoveryReadiness("partialCoverage");
        } else if (blockers.every((reason) => reason === "revoked" || reason === "standby")) {
          setRemoteDiscoveryReadiness("noNodes");
        } else if (blockers.includes("enrollment")) {
          setRemoteDiscoveryReadiness("enrollmentIncomplete");
        } else if (blockers.includes("unreported") || blockers.includes("empty")) {
          setRemoteDiscoveryReadiness("discoveryNotConfigured");
        } else {
          setRemoteDiscoveryReadiness("none");
        }
      })
      .catch(() => {
        if (requestId === requestState.latestId) setRemoteDiscoveryReadiness("checkFailed");
      });
  }, [canPairMiners, canReadFleetNodes, listFleetNodes]);

  useEffect(() => {
    const requestState = coverageRequestState.current;
    refreshRemoteDiscoveryCoverage();
    const onVisibilityChange = () => {
      if (document.visibilityState === "visible") refreshRemoteDiscoveryCoverage();
    };
    document.addEventListener("visibilitychange", onVisibilityChange);
    return () => {
      requestState.latestId++;
      document.removeEventListener("visibilitychange", onVisibilityChange);
    };
  }, [refreshRemoteDiscoveryCoverage]);

  // Show a toast if pairing takes longer than the threshold
  useEffect(() => {
    if (!pairingPending) {
      longPairingToastShown.current = false;
      return;
    }

    const timeoutId = setTimeout(() => {
      if (pairingPending && !longPairingToastShown.current) {
        longPairingToastShown.current = true;
        const toastId = pushToast({
          message: "Adding miners is taking longer than expected. Some miners may be slow to respond.",
          status: TOAST_STATUSES.loading,
        });
        loadingToastIds.current.push(toastId);
      }
    }, LONG_PAIRING_THRESHOLD_MS);

    return () => clearTimeout(timeoutId);
  }, [pairingPending]);

  // Stop discovery and remove loading toasts when the user leaves this flow.
  useEffect(() => {
    if (discoveryAbortController.current.signal.aborted) {
      discoveryAbortController.current = new AbortController();
    }
    return () => {
      discoveryAbortController.current.abort();
      loadingToastIds.current.forEach((id) => removeToast(id));
    };
  }, []);

  const { refetch } = useOnboardedStatus();
  // One manual run can include several requests. Reset provenance only once.
  const beginDiscovery = useCallback(
    (keepResults: boolean) => {
      setWarnings([]);
      setFoundMiners((previous) =>
        keepResults
          ? previous
              .filter((device) => device.deviceIdentifier && (mode === "onboarding" || !device.alreadyPaired))
              .map((device) => ({ ...device, retained: true }))
          : [],
      );
    },
    [mode],
  );

  const handleDiscover = useCallback(
    (discoverRequest: DiscoverRequest, abortController?: AbortController) => {
      refreshRemoteDiscoveryCoverage();
      const warn = (warning: string) => {
        if (abortController?.signal.aborted) return;
        setWarnings((previous) => (previous.includes(warning) ? previous : [...previous, warning]));
      };
      return discover({
        discoverRequest,
        discoverAbortController: abortController,
        onStreamData: (devices) => {
          if (abortController?.signal.aborted) return;
          setFoundMiners((previous) => {
            const next = [...previous];
            const indices = new Map(next.map((device, index) => [device.deviceIdentifier, index]));
            for (const device of devices) {
              const id = device.deviceIdentifier;
              const index = id ? indices.get(id) : undefined;
              if (index === undefined) {
                if (id) indices.set(id, next.length);
                next.push(device);
              } else if (next[index].retained || !next[index].alreadyPaired || device.alreadyPaired) {
                next[index] = device;
              }
            }
            return next;
          });
        },
        onWarning: warn,
        onError: () => warn("A discovery request failed."),
      }).catch(() => warn("A discovery request failed."));
    },
    [discover, refreshRemoteDiscoveryCoverage],
  );

  const scanAvailable =
    !!networkInfo?.subnet || (canPairMiners && fleetNodes.some((node) => !discoveryBlocker(node, canReadFleetNodes)));

  const networkInfoPendingForScan = networkInfoPending && !scanAvailable;

  const handleNetworkScanDiscovery = useCallback(
    (keepResults = false) => {
      if (!scanAvailable) return;

      foremanCredsRef.current = null;
      beginDiscovery(keepResults);
      setScanDiscoveryPending(true);
      setLastDiscoveryMode(minerDiscoveryModes.scan);
      setLastManualTargets(null);
      const discoverRequest = create(DiscoverRequestSchema, {
        mode: {
          case: "networkScan",
          value: {
            target: networkInfo?.subnet ?? "",
            useFleetNodeLocalSubnet: true,
          },
        },
      });
      const controller = discoveryAbortController.current;
      handleDiscover(discoverRequest, controller).finally(() => {
        if (!controller.signal.aborted) {
          setScanDiscoveryPending(false);
        }
      });
    },
    [beginDiscovery, handleDiscover, networkInfo, scanAvailable],
  );

  const cancelNetworkScan = useCallback(() => {
    foremanCredsRef.current = null;
    setFoundMiners([]);
    setWarnings([]);
    setScanDiscoveryPending(false);
    setManualDiscoveryPending(false);
    setLastDiscoveryMode(minerDiscoveryModes.scan);
    setLastManualTargets(null);
    if (discoveryAbortController.current) {
      discoveryAbortController.current.abort();
      discoveryAbortController.current = new AbortController();
    }
    onExit?.();
  }, [onExit]);

  const handleMdnsDiscovery = useCallback(() => {
    const discoverRequest = create(DiscoverRequestSchema, {
      mode: {
        case: "mdns",
        value: {
          serviceType: "_fleet._tcp",
          domain: "local",
          timeoutSeconds: defaultTimeout,
        },
      },
    });
    handleDiscover(discoverRequest);
  }, [handleDiscover]);
  void handleMdnsDiscovery;

  const handleManualDiscovery = useCallback(
    async (targets: ManualDiscoveryTargets, keepResults = false) => {
      beginDiscovery(keepResults);
      setLastDiscoveryMode(minerDiscoveryModes.manual);
      setLastManualTargets(targets);
      const discoverRequests: DiscoverRequest[] = [];

      if (targets.ipAddresses.length > 0) {
        discoverRequests.push(
          create(DiscoverRequestSchema, {
            mode: {
              case: "ipList",
              value: {
                ipAddresses: targets.ipAddresses,
              },
            },
          }),
        );
      }

      targets.subnets.forEach((subnet) => {
        discoverRequests.push(
          create(DiscoverRequestSchema, {
            mode: {
              case: "networkScan",
              value: {
                target: subnet,
              },
            },
          }),
        );
      });

      targets.ipRanges.forEach((range) => {
        discoverRequests.push(
          create(DiscoverRequestSchema, {
            mode: {
              case: "ipRange",
              value: {
                startIp: range.startIp,
                endIp: range.endIp,
              },
            },
          }),
        );
      });

      if (discoverRequests.length === 0) return;

      const controller = discoveryAbortController.current;
      setManualDiscoveryPending(true);
      try {
        for (const request of discoverRequests) {
          if (controller.signal.aborted) break;
          await handleDiscover(request, controller);
        }
      } finally {
        if (!controller.signal.aborted) {
          setManualDiscoveryPending(false);
        }
      }
    },
    [beginDiscovery, handleDiscover],
  );

  const handleRescan = useCallback(() => {
    if (scanDiscoveryPending || manualDiscoveryPending) return;

    const wasForeman = lastDiscoveryMode === minerDiscoveryModes.foreman;

    if ((lastDiscoveryMode === minerDiscoveryModes.manual || wasForeman) && lastManualTargets) {
      handleManualDiscovery(lastManualTargets, true);
      // Preserve foreman mode so completeImport still fires after pairing
      if (wasForeman) {
        setLastDiscoveryMode(minerDiscoveryModes.foreman);
      }
    } else {
      handleNetworkScanDiscovery(true);
    }
  }, [
    scanDiscoveryPending,
    manualDiscoveryPending,
    lastDiscoveryMode,
    lastManualTargets,
    handleManualDiscovery,
    handleNetworkScanDiscovery,
  ]);

  // Helper to clear all loading toasts
  function clearLoadingToasts() {
    loadingToastIds.current.forEach((id) => removeToast(id));
    loadingToastIds.current = [];
  }

  function handleContinue(selectedMinerIdentifiers: string[]) {
    // Pairing pins the routes that discovery has saved. A second controller
    // can still report the same identifier before the last request finishes.
    const selected = new Set(selectedMinerIdentifiers);
    const devices = foundMiners.filter((device) => selected.has(device.deviceIdentifier));
    const hasContainer = devices.some((device) => device.deviceClass === DeviceClass.CONTAINER);
    const scanning = scanDiscoveryPending || manualDiscoveryPending;
    if (
      !canAddMiners ||
      pairingPending ||
      !selected.size ||
      devices.length !== selected.size ||
      (scanning && hasContainer) ||
      (mode === "pairing" && devices.some((device) => device.alreadyPaired))
    )
      return;

    discoveryAbortController.current.abort();
    discoveryAbortController.current = new AbortController();
    setScanDiscoveryPending(false);
    setManualDiscoveryPending(false);

    // Clear any previous loading toasts and reset state
    clearLoadingToasts();

    // Show immediate feedback when user clicks Continue
    const noun = hasContainer ? "device" : "miner";
    const toastId = pushToast({
      message: `Adding ${countLabel(selectedMinerIdentifiers.length, noun)} to fleet...`,
      status: TOAST_STATUSES.loading,
    });
    loadingToastIds.current.push(toastId);

    const pairRequest = create(PairRequestSchema, {
      deviceSelector: create(DeviceSelectorSchema, {
        selectionType: {
          case: "includeDevices",
          value: create(DeviceIdentifierListSchema, {
            deviceIdentifiers: selectedMinerIdentifiers,
          }),
        },
      }),
    });
    pair({
      pairRequest: pairRequest,
      onSuccess: async (failedDeviceIds) => {
        // Clear loading toasts before showing result
        clearLoadingToasts();

        const successCount = selectedMinerIdentifiers.length - failedDeviceIds.length;
        const failedCount = failedDeviceIds.length;

        // Show appropriate toast based on results
        if (failedCount > 0 && successCount > 0) {
          // Partial success - some miners failed
          pushToast({
            message: `Added ${countLabel(successCount, noun)}. ${countLabel(failedCount, noun)} could not be reached.`,
            status: TOAST_STATUSES.error,
          });
        } else if (failedCount > 0 && successCount === 0) {
          // All failed
          pushToast({
            message: `Failed to add ${countLabel(failedCount, noun)}. Please check that ${noun}s are online and try again.`,
            status: TOAST_STATUSES.error,
          });
        } else if (successCount > 0) {
          // All succeeded
          pushToast({
            message: `Successfully added ${countLabel(successCount, noun)} to fleet.`,
            status: TOAST_STATUSES.success,
          });
        }

        // Notify that pairing completed so CompleteSetup can refetch pool status
        if (successCount > 0) {
          onPairingCompleted?.();
        }

        // Import Foreman metadata for paired miners before refreshing. Pool
        // configurations need credentials that Foreman does not provide.
        if (lastDiscoveryMode === minerDiscoveryModes.foreman && foremanCredsRef.current) {
          const failedIds = new Set(failedDeviceIds);
          const creds = foremanCredsRef.current;
          foremanCredsRef.current = null;
          if (successCount > 0) {
            await completeImport({
              apiKey: creds.apiKey,
              clientId: creds.clientId,
              importPools: false,
              importGroups: true,
              importRacks: true,
              pairedDeviceIdentifiers: selectedMinerIdentifiers.filter((id) => !failedIds.has(id)),
              onSuccess: () => {},
              onError: (error) => {
                console.error("Foreman complete import failed:", error);
                pushToast({
                  message: "Miners added but failed to import groups, racks, and names from Foreman.",
                  status: TOAST_STATUSES.error,
                });
              },
            });
          }
        }

        // Wait for fleet data to refresh with updated firmware versions before navigating
        await refetch();
        onRefetchMiners?.();
        // Notify that pairing completed so Dashboard and other components can refresh
        onPairingCompleted?.();
        if (mode === "onboarding") {
          navigate("/");
        } else {
          onExit?.();
        }
      },
      onError: (error) => {
        console.error("Pairing error:", error);
        foremanCredsRef.current = null;

        // Clear loading toasts before showing error
        clearLoadingToasts();
        pushToast({
          message: "Failed to add miners. Please check that miners are online and try again.",
          status: TOAST_STATUSES.error,
        });
      },
    });
  }

  const handleForemanImport = useCallback(
    (apiKey: string, clientId: string) => {
      foremanCredsRef.current = { apiKey, clientId };
      importFromForeman({
        apiKey,
        clientId,
        onSuccess: (response) => {
          const ips = response.miners.map((m) => m.ipAddress).filter((ip) => ip !== "");

          if (ips.length > 0) {
            handleManualDiscovery({ ipAddresses: ips, subnets: [], ipRanges: [] });
            // Override the ipList mode that handleManualDiscovery just set
            setLastDiscoveryMode(minerDiscoveryModes.foreman);
          } else {
            foremanCredsRef.current = null;
            pushToast({
              message: "No miners with IP addresses found in your Foreman account.",
              status: TOAST_STATUSES.error,
            });
          }
        },
        onError: (error) => {
          foremanCredsRef.current = null;
          pushToast({
            message: `Foreman import failed: ${error}`,
            status: TOAST_STATUSES.error,
          });
        },
      });
    },
    [importFromForeman, handleManualDiscovery],
  );

  return (
    <Miners
      foundMiners={foundMiners}
      canAddMiners={canAddMiners}
      warnings={canReadFleetNodes || !warnings.length ? warnings : ["A discovery source did not finish."]}
      scanDiscoveryPending={scanDiscoveryPending}
      manualDiscoveryPending={manualDiscoveryPending}
      pairingPending={pairingPending}
      networkInfoPending={networkInfoPendingForScan}
      scanAvailable={scanAvailable}
      fleetNodes={canPairMiners ? fleetNodes : undefined}
      onCancelScan={cancelNetworkScan}
      onManualDiscover={handleManualDiscovery}
      onContinue={handleContinue}
      onRescan={handleRescan}
      onForemanImport={handleForemanImport}
      foremanImportPending={foremanImportPending}
      remoteDiscoveryReadiness={canPairMiners ? remoteDiscoveryReadiness : undefined}
      mode={mode}
    />
  );
};

export default MinersPage;
