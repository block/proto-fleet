import { useCallback, useEffect, useState } from "react";
import { create } from "@bufbuild/protobuf";
import ContainerActionDialog from "./ContainerActionDialog";
import {
  CONTAINER_ACTIONS,
  type ContainerAction,
  containerMiningCommand,
  containerStartCommand,
  requestContainerAction,
} from "./containerActions";
import ContainerRenameDialog from "./ContainerRenameDialog";
import ContainerSiteDialog from "./ContainerSiteDialog";
import ContainerUnpairDialog from "./ContainerUnpairDialog";
import { FRIGATE_UPDATE_PERMISSION } from "./frigateUpdate";
import FrigateUpdateDialog from "./FrigateUpdateDialog";
import { hasMiningGroupPermissions } from "./miningGroupPermissions";
import MiningGroupsDialog from "./MiningGroupsDialog";
import PoolActionReadiness from "./PoolActionReadiness";
import { useOpenEmbeddedView } from "./useOpenEmbeddedView";
import type { Container } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import { DeviceSelectorSchema } from "@/protoFleet/api/generated/fleetmanagement/v1/fleetmanagement_pb";
import type { UpdateJob } from "@/protoFleet/api/generated/frigateupdate/v1/frigateupdate_pb";
import { FirmwareUpdateRequestSchema } from "@/protoFleet/api/generated/minercommand/v1/command_pb";
import { CT1_FIRMWARE_TARGET, PSU_FIRMWARE_COMPONENT } from "@/protoFleet/api/useFirmwareApi";
import { useMinerCommand } from "@/protoFleet/api/useMinerCommand";
import { deviceActions, settingsActions } from "@/protoFleet/constants/minerActions";
import {
  ACTION_PERMISSIONS,
  hasAllRequired,
} from "@/protoFleet/features/fleetManagement/components/MinerActionsMenu/actionPermissions";
import FirmwareUpdateModal from "@/protoFleet/features/fleetManagement/components/MinerActionsMenu/FirmwareUpdateModal";
import { ACCOUNT_READ_TIMEOUT_MS } from "@/protoFleet/features/hostedAccounts/api";
import { useAccountQuery } from "@/protoFleet/features/hostedAccounts/useAccountQuery";
import { usePoolConfigurationClient } from "@/protoFleet/features/poolConfigurations/api";
import { ConfigurationSelector } from "@/protoFleet/features/poolConfigurations/ConfigurationSelector";
import { WorkerNameDialog } from "@/protoFleet/features/poolConfigurations/WorkerNameDialog";
import { usePermissions } from "@/protoFleet/store";
import {
  ArrowRight,
  Download,
  Edit,
  MiningPools,
  Play,
  Power,
  Settings,
  Speedometer,
  Terminal,
  Unpair,
} from "@/shared/assets/icons";
import RowActionsMenu, { type RowAction } from "@/shared/components/RowActionsMenu";
import { pushToast, STATUSES } from "@/shared/features/toaster";

export default function ContainerActionsMenu({
  container,
  onSiteChanged,
  onRenamed,
  onUnpaired,
  onFrigateUpdateStarted,
}: {
  container: Container;
  onSiteChanged?: () => void;
  onRenamed?: () => void;
  onUnpaired?: (deviceIdentifier: string) => void;
  onFrigateUpdateStarted?: (job: UpdateJob | undefined) => void;
}) {
  const permissions = usePermissions();
  const { firmwareUpdate } = useMinerCommand();
  const hasActionPermissions = (action: keyof typeof ACTION_PERMISSIONS) =>
    hasAllRequired(ACTION_PERMISSIONS[action], permissions);
  const [firmwareOpen, setFirmwareOpen] = useState(false);
  const canUpdateFirmware = permissions.includes("miner:read") && hasActionPermissions(deviceActions.firmwareUpdate);
  const [groupsOpen, setGroupsOpen] = useState(false);
  const [groupsMode, setGroupsMode] = useState<"activate" | "deactivate">("activate");
  const [workerTarget, setWorkerTarget] = useState<string>();
  const [poolTarget, setPoolTarget] = useState<string>();
  const [poolRemovalTarget, setPoolRemovalTarget] = useState<string>();
  const { openContainer: openContainerView } = useOpenEmbeddedView();
  const [action, setAction] = useState<ContainerAction>();
  const [unpairOpen, setUnpairOpen] = useState(false);
  const [renameOpen, setRenameOpen] = useState(false);
  const [frigateUpdateOpen, setFrigateUpdateOpen] = useState(false);
  const [open, setOpen] = useState(false);
  const [assigningSite, setAssigningSite] = useState(false);
  const [status, setStatus] = useState<{
    deviceIdentifier: string;
    available: boolean;
    command?: "mining/start" | "mining/stop" | "mining/resume";
  }>();
  const permittedActions = CONTAINER_ACTIONS.filter(
    (entry) => permissions.includes(entry.permission) && permissions.includes("miner:read"),
  );
  const hasControls = permittedActions.length > 0;
  const { deviceIdentifier } = container;
  const currentStatus = status?.deviceIdentifier === deviceIdentifier ? status : undefined;
  const groups = container.miningGroups;
  const groupsEnabled = groups?.enabled;
  const groupsAction = groups?.canResumeDeactivation || groupsEnabled ? "deactivate" : "activate";
  let groupsLabel = groupsEnabled ? "Disable mining groups" : "Enable mining groups";
  if (groups?.canResumeDeactivation) groupsLabel = "Resume disabling mining groups";
  const canEditPools = permissions.includes("pool:read") && permissions.includes("miner:update_pools");
  const poolsApplicable = !!groups?.supported && !groups.enabled;

  const { client: poolClient, accountId } = usePoolConfigurationClient();
  const loadAssignments = useCallback(
    (signal: AbortSignal) =>
      poolClient.getAssignments(
        { accountId, deviceIdentifiers: [deviceIdentifier] },
        { signal, timeoutMs: ACCOUNT_READ_TIMEOUT_MS },
      ),
    [poolClient, accountId, deviceIdentifier],
  );
  const assignments = useAccountQuery(
    loadAssignments,
    open && canEditPools && permissions.includes("miner:read") && groupsEnabled === true,
  );
  const showPoolRemoval = assignments.data?.assignments.some((assignment) => !!assignment.configurationId);

  useEffect(() => {
    if (!open || !hasControls) return;
    const abort = new AbortController();
    void requestContainerAction(deviceIdentifier, "mining/status", "GET", undefined, abort.signal)
      .then((data) => {
        const command = containerMiningCommand(data);
        return command === "mining/start" && groupsEnabled
          ? containerStartCommand(deviceIdentifier, abort.signal)
          : command;
      })
      .then((command) => {
        if (!abort.signal.aborted) setStatus({ deviceIdentifier, available: true, command });
      })
      .catch(() => {
        if (!abort.signal.aborted) setStatus({ deviceIdentifier, available: false });
      });
    return () => abort.abort();
  }, [open, deviceIdentifier, hasControls, groupsEnabled]);

  const commands: RowAction[] = permittedActions
    .filter((entry) => entry.kind === "command" && entry.path === currentStatus?.command)
    .map((entry) => {
      const verb = entry.path === "mining/stop" ? "Sleep" : "Wake";
      const groupLabel = groupsEnabled === undefined ? verb : `${verb} default mining group`;
      const label = entry.path === "mining/resume" || groupsEnabled === false ? entry.label : groupLabel;
      return {
        label,
        icon: entry.path === "mining/stop" ? <Power /> : <Play />,
        showGroupDivider: true,
        onClick: () => setAction({ ...entry, label }),
      };
    });

  const showGroupsAction = hasMiningGroupPermissions(permissions, groupsAction) && !!groups?.supported;
  const showWorkerName = poolsApplicable && hasActionPermissions(settingsActions.updateWorkerNames);

  const actions: RowAction[] = permissions.includes("miner:read")
    ? [
        {
          label: "View container",
          icon: <ArrowRight className="text-text-primary" />,
          showGroupDivider: true,
          // Fleet cannot reach the controller, so there is no view to open.
          hidden: !container.embeddedWebViewAvailable,
          onClick: () => openContainerView(container),
        },
        ...commands,
        {
          // Fleet checks the same permission at the container's site before reading.
          label: "Controller logs",
          showGroupDivider: true,
          icon: <Terminal />,
          hidden: !hasActionPermissions(deviceActions.downloadLogs) || !container.embeddedWebViewAvailable,
          onClick: () => openContainerView(container, "logs"),
        },
        ...permittedActions
          .filter((entry) => entry.kind === "power")
          .map((entry) => ({
            label: entry.label,
            icon: <Speedometer />,
            showGroupDivider: true,
            onClick: () => setAction(entry),
          })),
        {
          label: "Edit pool configuration",
          icon: <MiningPools />,
          hidden: !canEditPools || !poolsApplicable,
          onClick: () => setPoolTarget(deviceIdentifier),
        },
        {
          label: "Update worker name",
          icon: <MiningPools />,
          hidden: !showWorkerName,
          onClick: () => setWorkerTarget(deviceIdentifier),
        },
        {
          label: "Remove container pool assignment",
          icon: <MiningPools />,
          hidden: !showPoolRemoval,
          onClick: () => setPoolRemovalTarget(deviceIdentifier),
        },
        {
          label: groupsLabel,
          showGroupDivider: true,
          icon: <MiningPools />,
          hidden: !showGroupsAction,
          onClick: () => {
            setGroupsMode(groupsAction);
            setGroupsOpen(true);
          },
        },
        {
          label: "Update firmware",
          icon: <Settings />,
          hidden: !canUpdateFirmware,
          showGroupDivider: !permissions.includes(FRIGATE_UPDATE_PERMISSION),
          onClick: () => setFirmwareOpen(true),
        },
      ]
    : [];

  // Updating the controllers' software is its own permission, independent of miner access.
  if (permissions.includes(FRIGATE_UPDATE_PERMISSION))
    actions.push({
      label: "Update controller software",
      icon: <Download />,
      showGroupDivider: true,
      onClick: () => setFrigateUpdateOpen(true),
    });

  // Fleet checks the same permission at the container's site before the write.
  if (permissions.includes("miner:read") && hasActionPermissions(settingsActions.rename))
    actions.push({
      label: "Rename",
      icon: <Edit />,
      showGroupDivider: !container.canAssignSite,
      onClick: () => setRenameOpen(true),
    });

  if (container.canAssignSite)
    actions.push({
      label: "Change site",
      icon: <Settings />,
      showGroupDivider: true,
      onClick: () => setAssigningSite(true),
    });

  if (permissions.includes("miner:read") && permissions.includes("miner:delete"))
    actions.push({ label: "Unpair", icon: <Unpair />, onClick: () => setUnpairOpen(true) });

  return (
    <div
      title={currentStatus?.available === false ? "Container controls are unavailable through Fleet." : undefined}
      onClick={(event) => event.stopPropagation()}
      onKeyDown={(event) => {
        if (event.key === "Enter" || event.key === " ") event.stopPropagation();
      }}
    >
      <RowActionsMenu
        hideDisabledActions
        ariaLabel={`Actions for ${container.name}`}
        testIdPrefix={`container-${container.deviceIdentifier}-actions`}
        triggerClassName="!size-8 !rounded-full !p-0 text-text-primary-70"
        actions={actions}
        onOpenChange={(nextOpen) => {
          if (nextOpen) {
            setStatus(undefined);
          }
          setOpen(nextOpen);
        }}
      />
      {poolTarget === deviceIdentifier && canEditPools && permissions.includes("miner:read") ? (
        <PoolActionReadiness
          deviceIdentifiers={[deviceIdentifier]}
          enabled={false}
          onClose={() => setPoolTarget(undefined)}
        >
          {(beforeReview) => (
            <ConfigurationSelector
              beforeReview={beforeReview}
              key={poolTarget}
              deviceIdentifiers={[poolTarget]}
              selectionDescription="Applies to the whole container."
              onDismiss={() => setPoolTarget(undefined)}
            />
          )}
        </PoolActionReadiness>
      ) : null}
      {poolRemovalTarget === deviceIdentifier && canEditPools && permissions.includes("miner:read") ? (
        <ConfigurationSelector
          key={poolRemovalTarget}
          deviceIdentifiers={[poolRemovalTarget]}
          removalOnly
          onDismiss={() => {
            assignments.invalidate();
            setPoolRemovalTarget(undefined);
          }}
        />
      ) : null}
      {workerTarget === deviceIdentifier &&
      hasActionPermissions(settingsActions.updateWorkerNames) &&
      permissions.includes("miner:read") ? (
        <PoolActionReadiness
          deviceIdentifiers={[deviceIdentifier]}
          enabled={false}
          onClose={() => setWorkerTarget(undefined)}
        >
          {(beforeReview) => (
            <WorkerNameDialog
              beforeReview={beforeReview}
              deviceSelector={create(DeviceSelectorSchema, {
                selectionType: { case: "includeDevices", value: { deviceIdentifiers: [deviceIdentifier] } },
              })}
              onDismiss={() => setWorkerTarget(undefined)}
            />
          )}
        </PoolActionReadiness>
      ) : null}
      {firmwareOpen && canUpdateFirmware ? (
        <FirmwareUpdateModal
          open
          target={CT1_FIRMWARE_TARGET}
          onDismiss={() => setFirmwareOpen(false)}
          onConfirm={(firmwareFileId, component) => {
            setFirmwareOpen(false);
            void firmwareUpdate({
              firmwareUpdateRequest: create(FirmwareUpdateRequestSchema, {
                firmwareFileId,
                deviceSelector: {
                  selectionType: { case: "includeDevices", value: { deviceIdentifiers: [deviceIdentifier] } },
                },
              }),
              onSuccess: () =>
                pushToast({
                  message:
                    component === PSU_FIRMWARE_COMPONENT
                      ? "PSU firmware update queued. PSU progress is available in module details."
                      : "Hashboard firmware update queued. Board progress is available in module details.",
                  status: STATUSES.success,
                }),
              onError: (message) => pushToast({ message, status: STATUSES.error }),
            });
          }}
        />
      ) : null}
      {groupsOpen ? (
        <MiningGroupsDialog
          deviceIdentifier={deviceIdentifier}
          mode={groupsMode}
          onClose={() => setGroupsOpen(false)}
        />
      ) : null}
      {assigningSite ? (
        <ContainerSiteDialog container={container} onClose={() => setAssigningSite(false)} onSaved={onSiteChanged} />
      ) : null}
      {renameOpen ? (
        <ContainerRenameDialog
          key={deviceIdentifier}
          container={container}
          onClose={() => setRenameOpen(false)}
          onRenamed={onRenamed}
        />
      ) : null}
      {action ? (
        <ContainerActionDialog
          key={`${container.deviceIdentifier}:${action.path}`}
          container={container}
          action={action}
          miningScope={groupsEnabled === undefined ? "unknown" : groupsEnabled ? "default-group" : "container"}
          onClose={() => setAction(undefined)}
        />
      ) : null}
      {frigateUpdateOpen && permissions.includes(FRIGATE_UPDATE_PERMISSION) ? (
        <FrigateUpdateDialog
          key={deviceIdentifier}
          container={container}
          onClose={() => setFrigateUpdateOpen(false)}
          onStarted={onFrigateUpdateStarted}
        />
      ) : null}
      {unpairOpen ? (
        <ContainerUnpairDialog
          key={container.deviceIdentifier}
          container={container}
          onClose={() => setUnpairOpen(false)}
          onUnpaired={onUnpaired}
        />
      ) : null}
    </div>
  );
}
