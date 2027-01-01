import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import { Link } from "react-router-dom";
import clsx from "clsx";
import FoundMiners from "./FoundMiners";
import FoundMinersModal from "./FoundMinersModal";
import type { DiscoveryDevice, MinerDiscoveryMode, RemoteDiscoveryReadiness } from "./types";
import ValidationErrorDialog from "./ValidationErrorDialog";
import { DeviceClass } from "@/protoFleet/api/generated/common/v1/common_pb";
import { type FleetNodeItem } from "@/protoFleet/api/useFleetNodes";
import FullScreenModalHeaderActions from "@/protoFleet/components/FullScreenModalHeaderActions";
import NullState from "@/protoFleet/components/NullState";
import { useHasPermission } from "@/protoFleet/store";
import { Alert, Dismiss, Info, LogoAlt } from "@/shared/assets/icons";
import Button, { sizes, variants } from "@/shared/components/Button";
import { type ButtonProps } from "@/shared/components/ButtonGroup";
import Callout from "@/shared/components/Callout";
import Dialog from "@/shared/components/Dialog";
import Header from "@/shared/components/Header";
import Input from "@/shared/components/Input";
import Modal from "@/shared/components/Modal";
import PageOverlay from "@/shared/components/PageOverlay";
import Textarea from "@/shared/components/Textarea";
import { useWindowDimensions } from "@/shared/hooks/useWindowDimensions";
import { countLabel } from "@/shared/utils/countLabel";
import { CategorizedInvalidEntries, ManualDiscoveryTargets, parseManualTargets } from "@/shared/utils/ipParsing";

const REMOTE_DISCOVERY_GUIDANCE: Record<
  Exclude<RemoteDiscoveryReadiness, "none">,
  { message: string; intent: "information" | "warning"; adminAction: string }
> = {
  noNodes: {
    message: "No Fleet Nodes set up",
    intent: "information",
    adminAction: "Ask an administrator to set up a node.",
  },
  enrollmentIncomplete: {
    message: "Complete Fleet Node enrollment",
    intent: "information",
    adminAction: "Ask an administrator to finish enrolling the node.",
  },
  partialCoverage: {
    message: "Some Fleet Nodes can't scan. Results may be incomplete.",
    intent: "warning",
    adminAction: "Ask an administrator to check Fleet Nodes.",
  },
  discoveryNotConfigured: {
    message: "Configure Fleet Node discovery ranges",
    intent: "information",
    adminAction: "Ask an administrator to configure discovery ranges on the node.",
  },
  checkFailed: {
    message: "Couldn't check Fleet Nodes. Results may be incomplete.",
    intent: "warning",
    adminAction: "Ask an administrator to check Fleet Nodes.",
  },
};

interface MinersProps {
  scanDiscoveryPending: boolean;
  manualDiscoveryPending: boolean;
  pairingPending: boolean;
  networkInfoPending: boolean;
  scanAvailable: boolean;
  foundMiners: DiscoveryDevice[];
  warnings?: readonly string[];
  nodeFinder?: { name: string; hasScanned: boolean; existingCount: number; readState: "loading" | "failed" | "ready" };
  fleetNodes?: FleetNodeItem[];
  onCancelScan: () => void;
  onManualDiscover: (targets: ManualDiscoveryTargets) => void;
  onContinue: (selectedMinerIdentifiers: string[]) => void;
  onRescan: () => void;
  onForemanImport?: (apiKey: string, clientId: string) => void;
  foremanImportPending?: boolean;
  remoteDiscoveryReadiness?: RemoteDiscoveryReadiness;
  mode?: MinerDiscoveryMode;
  initialStep?: "findMiners" | "pairing";
  canAddMiners?: boolean;
  maxSelectedMiners?: number;
  notice?: ReactNode;
  children?: ReactNode;
  allowDismissWhilePairing?: boolean;
}

// Minimum time to show the loading animation in milliseconds (only for network scan)
const MIN_LOADING_TIME = 2000;

const Miners = ({
  scanDiscoveryPending,
  manualDiscoveryPending,
  pairingPending,
  networkInfoPending,
  scanAvailable,
  foundMiners,
  warnings = [],
  nodeFinder,
  fleetNodes,
  onCancelScan,
  onManualDiscover,
  onContinue,
  onRescan,
  onForemanImport,
  foremanImportPending = false,
  remoteDiscoveryReadiness,
  mode = "onboarding",
  initialStep = "findMiners",
  canAddMiners = true,
  maxSelectedMiners,
  notice,
  children,
  allowDismissWhilePairing = false,
}: MinersProps) => {
  const [deselectedMiners, setDeselectedMiners] = useState<string[]>([]);
  const loadingTimeoutId = useRef<ReturnType<typeof setTimeout> | null>(null);
  const [showScanLoading, setShowScanLoading] = useState(false);
  const [textareaValue, setTextareaValue] = useState<string>("");
  const [ipListError, setIpListError] = useState<string | boolean>(false);
  const [showModal, setShowModal] = useState(false);
  const [showFoundMinersModal, setShowFoundMinersModal] = useState(false);
  const [activeStep, setActiveStep] = useState<"findMiners" | "pairing">(initialStep);
  const [showValidationErrorDialog, setShowValidationErrorDialog] = useState(false);
  const [categorizedInvalidEntries, setCategorizedInvalidEntries] = useState<CategorizedInvalidEntries | null>(null);
  const [pendingValidTargets, setPendingValidTargets] = useState<ManualDiscoveryTargets | null>(null);
  const [showForemanModal, setShowForemanModal] = useState(false);
  const [foremanApiKey, setForemanApiKey] = useState("");
  const [foremanClientId, setForemanClientId] = useState("");
  const { isPhone } = useWindowDimensions();

  const discoveryPending = scanDiscoveryPending || manualDiscoveryPending;
  const { displayMiners, existingCount: pairedMatches } = useMemo(() => {
    const seen = new Set<string>();
    let existingCount = 0;
    const displayMiners = foundMiners.filter((miner) => {
      const identity = miner.deviceIdentifier || (miner.ipAddress && `${miner.ipAddress}:${miner.port}`);
      if (identity && seen.has(identity)) return false;
      if (identity) seen.add(identity);
      // Only the candidates reach the picker, its bulk actions and Continue.
      // Onboarding still needs existing records for authentication recovery.
      if (mode === "pairing" && miner.alreadyPaired) {
        existingCount++;
        return false;
      }
      return true;
    });
    return { displayMiners, existingCount };
  }, [foundMiners, mode]);
  const existingCount = nodeFinder?.existingCount ?? pairedMatches;
  const showLoadingSkeleton = discoveryPending || (showScanLoading && !existingCount);
  const deselectedMinerIds = useMemo(() => new Set(deselectedMiners), [deselectedMiners]);
  const selectedDisplayMiners = useMemo(
    () => displayMiners.filter((miner) => !deselectedMinerIds.has(miner.deviceIdentifier)),
    [displayMiners, deselectedMinerIds],
  );
  const containerSelected = selectedDisplayMiners.some((device) => device.deviceClass === DeviceClass.CONTAINER);
  const waitForScan = discoveryPending && (containerSelected || !!nodeFinder);
  const selectionLabel = countLabel(selectedDisplayMiners.length, containerSelected ? "device" : "miner");
  const continueLabel = pairingPending ? `Adding ${selectionLabel}...` : `Continue with ${selectionLabel}`;
  const viewingStored = !!nodeFinder && !nodeFinder.hasScanned;
  const canReview =
    displayMiners.length > 1 ||
    (displayMiners.length === 1 && (mode === "pairing" || displayMiners[0].deviceClass === DeviceClass.CONTAINER));
  const useCompactHeaderActions = isPhone;
  const canReadFleetNodes = useHasPermission("fleetnode:read");
  const canManageFleetNodes = useHasPermission("fleetnode:manage");
  const visibleFleetNodes = canReadFleetNodes ? fleetNodes : undefined;
  const guidance =
    remoteDiscoveryReadiness && remoteDiscoveryReadiness !== "none"
      ? REMOTE_DISCOVERY_GUIDANCE[remoteDiscoveryReadiness]
      : undefined;
  const remoteNetworkPrerequisite =
    remoteDiscoveryReadiness && (activeStep === "findMiners" || guidance?.intent === "warning") ? (
      <Callout
        className={activeStep === "findMiners" ? "mt-6" : undefined}
        intent={guidance?.intent ?? "information"}
        prefixIcon={guidance?.intent === "warning" ? <Alert /> : <Info />}
        title={guidance ? <span data-testid="remote-discovery-guidance">{guidance.message}</span> : "Remote networks"}
        subtitle={
          <>
            {activeStep === "findMiners" ? (
              <p>
                To find miners on a network Fleet can't reach directly, install and enroll Fleet Node on a Linux machine
                connected to that network.
              </p>
            ) : null}
            {guidance && (!canReadFleetNodes || !canManageFleetNodes) ? <p>{guidance.adminAction}</p> : null}
            {canReadFleetNodes ? (
              <Link to="/settings/nodes" className="underline">
                Manage Nodes
              </Link>
            ) : null}
          </>
        }
        testId="remote-network-prerequisite"
      />
    ) : null;

  // Handle loading state with minimum display time
  useEffect(() => {
    if (discoveryPending) {
      // eslint-disable-next-line react-hooks/set-state-in-effect -- show loading immediately when discovery starts; minimum display time enforced on hide
      setShowScanLoading(true);
    } else {
      loadingTimeoutId.current = setTimeout(() => {
        setShowScanLoading(false);
      }, MIN_LOADING_TIME);
    }

    return () => {
      if (loadingTimeoutId.current) {
        clearTimeout(loadingTimeoutId.current);
        loadingTimeoutId.current = null;
      }
    };
  }, [discoveryPending]);

  function handleIpAddressChange(newValue: string) {
    setTextareaValue(newValue);
    if (ipListError) {
      setIpListError(false);
    }
  }

  function handleManualDiscovery() {
    const { targets, invalidEntries, categorizedInvalidEntries: categorized } = parseManualTargets(textareaValue);
    const hasTargets = targets.ipAddresses.length + targets.subnets.length + targets.ipRanges.length > 0;

    if (!hasTargets && invalidEntries.length === 0) {
      setIpListError("Enter at least one IP address, hostname, subnet, or IP range.");
      return false;
    }

    if (!hasTargets && invalidEntries.length > 0) {
      setCategorizedInvalidEntries(categorized);
      setPendingValidTargets(null);
      setShowValidationErrorDialog(true);
      return false;
    }

    if (invalidEntries.length > 0) {
      setCategorizedInvalidEntries(categorized);
      setPendingValidTargets(targets);
      setShowValidationErrorDialog(true);
      return false;
    }

    setIpListError(false);
    onManualDiscover(targets);
    return true;
  }

  function handleBackToEditing() {
    setShowValidationErrorDialog(false);

    if (categorizedInvalidEntries) {
      const allInvalid = [
        ...categorizedInvalidEntries.ipAddresses,
        ...categorizedInvalidEntries.ipRanges,
        ...categorizedInvalidEntries.subnets,
      ].join(", ");

      setIpListError(`Check the format of the following and retry:\n${allInvalid}`);
    }

    setCategorizedInvalidEntries(null);
    setPendingValidTargets(null);
  }

  function handleContinueAnyway() {
    setShowValidationErrorDialog(false);
    setCategorizedInvalidEntries(null);

    if (pendingValidTargets) {
      setIpListError(false);
      onManualDiscover(pendingValidTargets);
      setActiveStep("pairing");
      setShowModal(true);
    }

    setPendingValidTargets(null);
  }

  function handleScanCancel() {
    setShowScanLoading(false);
    if (loadingTimeoutId.current) {
      clearTimeout(loadingTimeoutId.current);
      loadingTimeoutId.current = null;
    }
    onCancelScan();
  }

  const closeAddMiners = () => {
    handleScanCancel();
    setActiveStep("findMiners");
    setShowModal(false);
  };

  const headerButtons: ButtonProps[] =
    showLoadingSkeleton && !displayMiners.length && !existingCount && !warnings.length
      ? []
      : [
          ...(activeStep === "pairing"
            ? [
                {
                  variant: variants.secondary,
                  onClick: () => {
                    setDeselectedMiners([]);
                    onRescan();
                  },
                  text: discoveryPending ? "Scanning" : viewingStored ? "Run discovery" : "Rescan network",
                  disabled:
                    pairingPending ||
                    discoveryPending ||
                    (nodeFinder && (!scanAvailable || nodeFinder.readState === "loading")),
                  loading: discoveryPending,
                  testId: "add-miners-rescan-network",
                },
              ]
            : []),
          ...(activeStep === "pairing" && canReview
            ? [
                {
                  variant: variants.secondary,
                  onClick: () => {
                    setShowFoundMinersModal(true);
                  },
                  text:
                    displayMiners.length === 1 ? "Review device" : canAddMiners ? "Choose miners" : "Review devices",
                  disabled: pairingPending,
                  testId: "add-miners-choose-miners",
                },
              ]
            : []),
          ...(activeStep === "pairing" && canAddMiners && displayMiners.length > 0
            ? [
                {
                  variant: variants.primary,
                  loading: pairingPending,
                  ariaLabel: useCompactHeaderActions ? continueLabel : undefined,
                  onClick: () => {
                    if (waitForScan) return;
                    const selectedMinerIdentifiers = selectedDisplayMiners.map((miner) => miner.deviceIdentifier);
                    onContinue(selectedMinerIdentifiers);
                  },
                  disabled:
                    pairingPending ||
                    waitForScan ||
                    selectedDisplayMiners.length === 0 ||
                    (maxSelectedMiners !== undefined && selectedDisplayMiners.length > maxSelectedMiners),
                  testId: "add-miners-continue",
                  text: useCompactHeaderActions ? (pairingPending ? "Adding..." : "Continue") : continueLabel,
                },
              ]
            : []),
        ];

  return (
    <div className="h-[calc(100dvh-theme(spacing.1)*15)]">
      <Dialog
        open={Boolean(pairingPending && !allowDismissWhilePairing)}
        title="Pairing the found miners"
        subtitle="This may take a few seconds"
        loading
      />

      {mode === "onboarding" ? (
        <NullState
          icon={<LogoAlt width="w-5" />}
          title="Let's set up your fleet."
          description="Add miners to your fleet to get started."
          action={
            <Button variant="primary" onClick={() => setShowModal(true)}>
              Get started
            </Button>
          }
        />
      ) : null}

      <PageOverlay open={mode === "pairing" || showModal} zIndex="z-50">
        <div className="flex h-full min-h-0 w-full flex-col overflow-y-auto overscroll-contain bg-surface-base pb-[calc(env(safe-area-inset-bottom)+theme(spacing.6))]">
          <Header
            className="sticky top-0 z-10 bg-surface-base px-6 pt-6 pb-4"
            title="Add miners"
            titleSize="text-heading-200 truncate"
            {...(pairingPending && !allowDismissWhilePairing
              ? {
                  icon: <Dismiss />,
                }
              : {
                  icon: <Dismiss />,
                  iconAriaLabel: "Close add miners",
                  iconOnClick: closeAddMiners,
                })}
            inline
            centerButton
            stackButtonsOnPhone={false}
            buttonsWrapperClassName={useCompactHeaderActions ? undefined : "hidden tablet:block"}
            buttons={useCompactHeaderActions ? undefined : headerButtons}
          >
            {useCompactHeaderActions ? (
              <FullScreenModalHeaderActions buttons={headerButtons} triggerTestId="add-miners-more-actions" />
            ) : null}
          </Header>
          {activeStep === "findMiners" ? (
            <div className="mx-auto w-full max-w-4xl px-6 pt-10">
              <Header
                title="Miners"
                description={
                  <>
                    <p>
                      Scan your network or provide miner IP addresses and hostnames to find miners to add to your fleet.
                    </p>
                    <p>Note that you can add more miners and adjust security settings after setup.</p>
                  </>
                }
                titleSize="text-heading-300"
                inline
              />

              {remoteNetworkPrerequisite}

              <div className={clsx("my-6 grid grid-cols-1 gap-4", onForemanImport && "tablet:grid-cols-2")}>
                <div
                  className="flex flex-col gap-4 rounded-3xl bg-core-primary-5 p-6"
                  data-testid="section-scan-network"
                >
                  <Header
                    inline
                    title="Scan your network"
                    titleSize="text-heading-200"
                    description="Find miners on networks reachable by Fleet or your Fleet Nodes."
                  />
                  <div>
                    <Button
                      variant={variants.primary}
                      onClick={() => {
                        setDeselectedMiners([]);
                        setActiveStep("pairing");
                        onRescan();
                      }}
                      size={sizes.base}
                      loading={scanDiscoveryPending || networkInfoPending}
                      disabled={!scanAvailable}
                    >
                      Find miners
                    </Button>
                  </div>
                </div>

                {onForemanImport ? (
                  <div
                    className="flex flex-col gap-4 rounded-3xl bg-core-primary-5 p-6"
                    data-testid="section-import-foreman"
                  >
                    <Header
                      inline
                      title="Import from Foreman"
                      titleSize="text-heading-200"
                      description="Import miners, groups, racks, and names from Foreman."
                    />
                    <div>
                      <Button variant={variants.primary} size={sizes.base} onClick={() => setShowForemanModal(true)}>
                        Connect Foreman
                      </Button>
                    </div>
                  </div>
                ) : null}
              </div>

              <div className="flex flex-col gap-4 rounded-3xl bg-core-primary-5 p-6" data-testid="section-search-by-ip">
                <Header
                  inline
                  title="Enter network info manually"
                  titleSize="text-heading-200"
                  description="Enter IP addresses, hostnames, IP ranges, or subnets, separated by commas or line breaks."
                />
                <div>
                  <div className="space-y-4">
                    <Textarea
                      onChange={(value) => handleIpAddressChange(value)}
                      initValue={textareaValue}
                      id="ipAddresses"
                      testId="ipAddresses"
                      label="IP addresses"
                      error={ipListError}
                    />
                  </div>
                </div>
                <div>
                  <Button
                    variant={variants.secondary}
                    size={sizes.base}
                    loading={manualDiscoveryPending}
                    onClick={() => {
                      const shouldProceed = handleManualDiscovery();
                      if (shouldProceed) {
                        setActiveStep("pairing");
                        setShowModal(true);
                      }
                    }}
                    disabled={!textareaValue.trim()}
                  >
                    Find miners
                  </Button>
                </div>
              </div>
            </div>
          ) : null}
          {activeStep === "pairing" ? (
            <div className="mx-auto w-full max-w-4xl px-6 pt-10">
              {remoteNetworkPrerequisite ? <div className="mb-6">{remoteNetworkPrerequisite}</div> : null}
              {notice}
              {warnings.length > 0 ? (
                <div role="alert" className="mb-4">
                  <Callout
                    intent="warning"
                    prefixIcon={<Alert />}
                    title="Discovery incomplete"
                    subtitle={`${warnings.join(" ")} Rescan the network to check for missing devices.`}
                  />
                </div>
              ) : null}
              {canAddMiners && containerSelected ? (
                <Callout
                  className="mb-4"
                  intent="information"
                  prefixIcon={<Info />}
                  title={discoveryPending ? "Wait for discovery to finish" : "Before you pair a CT1 container"}
                  subtitle="If the controller software uses high availability (HA), scan both controller addresses before pairing. One result can include multiple addresses. After pairing, scans cannot add a missing address."
                />
              ) : null}
              {nodeFinder?.readState === "loading" && !displayMiners.length ? (
                <p role="status">Loading stored devices…</p>
              ) : nodeFinder?.readState !== "failed" || displayMiners.length ? (
                <FoundMiners
                  miners={displayMiners}
                  existingCount={existingCount}
                  storedOn={viewingStored ? nodeFinder.name : undefined}
                  selectable={canAddMiners}
                  deselectedMiners={deselectedMiners}
                  isScanning={discoveryPending}
                  showSkeleton={showLoadingSkeleton}
                />
              ) : null}
              {maxSelectedMiners !== undefined && selectedDisplayMiners.length > maxSelectedMiners ? (
                <p role="status" className="mt-4 text-300 text-intent-warning-fill">
                  Select at most {maxSelectedMiners} miners per request.
                </p>
              ) : null}
              {children}
              {showFoundMinersModal && displayMiners.length > 0 ? (
                <FoundMinersModal
                  open
                  setDeselectedMiners={setDeselectedMiners}
                  fleetNodes={visibleFleetNodes}
                  miners={displayMiners}
                  selectable={canAddMiners}
                  viewingStored={viewingStored}
                  deselectedMinerIds={deselectedMinerIds}
                  onDismiss={() => setShowFoundMinersModal(false)}
                />
              ) : null}
            </div>
          ) : null}
        </div>
      </PageOverlay>

      <Modal
        open={showForemanModal}
        title="Import from Foreman"
        description="Import miners and their details. Configure pools separately in Fleet; Foreman does not provide pool passwords."
        onDismiss={() => setShowForemanModal(false)}
        buttons={[
          {
            text: foremanImportPending ? "Importing..." : "Import",
            variant: variants.primary,
            onClick: () => {
              if (onForemanImport && foremanApiKey && foremanClientId) {
                onForemanImport(foremanApiKey, foremanClientId);
                setForemanApiKey("");
                setForemanClientId("");
                setShowForemanModal(false);
                setActiveStep("pairing");
                setShowModal(true);
              }
            },
            disabled: !foremanApiKey || !foremanClientId || foremanImportPending,
            loading: foremanImportPending,
          },
        ]}
      >
        <div className="flex flex-col gap-4 p-4">
          <Input
            id="foremanApiKey"
            label="API key"
            type="password"
            initValue={foremanApiKey}
            onChange={(value) => setForemanApiKey(value)}
          />
          <Input
            id="foremanClientId"
            label="Client ID"
            initValue={foremanClientId}
            onChange={(value) => setForemanClientId(value)}
          />
        </div>
      </Modal>

      <ValidationErrorDialog
        open={showValidationErrorDialog ? !!categorizedInvalidEntries : false}
        invalidEntries={categorizedInvalidEntries ?? { ipAddresses: [], ipRanges: [], subnets: [] }}
        hasValidEntries={pendingValidTargets !== null}
        onBackToEditing={handleBackToEditing}
        onContinueAnyway={handleContinueAnyway}
      />
    </div>
  );
};

export default Miners;
