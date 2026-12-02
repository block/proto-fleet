import {
  type ReactElement,
  type ReactNode,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { create, equals } from "@bufbuild/protobuf";

import { behaviorForComparison, defaultBehavior, rebaseBehavior, rolloutBehaviorErrors } from "./behaviorUtils";
import ChangePreviewTable from "./ChangePreviewTable";
import ChannelSettingsChanges from "./ChannelSettingsChanges";
import { getChannelSettingsChanges, type MinerScopeChanges } from "./channelSettingsChangesUtils";
import { ModelStatusCell } from "./channelStatus";
import ControllerSoftwareRow from "./ControllerSoftwareRow";
import { type ControllerSoftwareApi, controllerSoftwareHoldMessage } from "./controllerSoftwareUtils";
import FirmwarePickerButton from "./FirmwarePickerButton";
import MinerScopeChangesModal from "./MinerScopeChangesModal";
import ModelMinersModal from "./ModelMinersModal";
import RolloutControls, { type RolloutNumberDraft } from "./RolloutControls";
import RolloutProgressIndicator from "./RolloutProgressIndicator";
import {
  activeRolloutForGroup,
  capitalize,
  channelAssignmentKey,
  channelMembersLabel,
  type DeviceNouns,
  deviceNouns,
  groupTestId,
  hasUnavailableAssignedFirmware,
  isContainerPair,
  lastFinishedByChannelAssignment,
  MINER_NOUNS,
  mixedDeviceNouns,
  modelCount,
  modelKey,
  modelLabel,
  pacingSummary,
  pairKey,
  pairLabel,
} from "./rolloutStatus";
import ScopeEditor from "./ScopeEditor";
import { isScopeEmpty, rebaseScope, scopeSelectionsEqual, scopeValidationErrors } from "./scopeUtils";
import { useChannelControllerSoftware } from "./useChannelControllerSoftware";
import type { ChannelHistoryState } from "./useChannelHistory";
import { containerFirmwareLabel, PSU_FIRMWARE_COMPONENT } from "@/protoFleet/api/firmwareComponent";
import {
  type PreviewReleaseChannelScopeResponse,
  ReleaseChannelModelGroupSchema,
  type ReleaseChannelScope,
  ReleaseChannelScopeSchema,
  type Rollout,
  type RolloutBehavior,
  RolloutBehaviorSchema,
  type RolloutDevice,
  RolloutMethod,
} from "@/protoFleet/api/generated/rollout/v1/rollout_pb";
import { rolloutBehaviorForRequest } from "@/protoFleet/api/rolloutBehavior";
import type { FirmwareFileInfo } from "@/protoFleet/api/useFirmwareApi";
import type {
  AssignmentDraft,
  ChannelView,
  ReleaseChannelDraft,
  ChannelModelGroupView as ReleaseChannelModelGroup,
  ReleaseChannelsApi,
} from "@/protoFleet/api/useReleaseChannels";
import { minerTargetKey, trimMinerTarget } from "@/protoFleet/utils/minerTarget";
import Button, { sizes, variants } from "@/shared/components/Button";
import Dialog from "@/shared/components/Dialog";
import Input from "@/shared/components/Input";
import Modal from "@/shared/components/Modal";
import Textarea from "@/shared/components/Textarea";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";
import { pushToast, STATUSES } from "@/shared/features/toaster";

const MAX_FIRMWARE_ASSIGNMENTS = 100;
const assignmentLimitMessage =
  "Apply up to 100 model changes at a time. Revert some selections or discard them and choose fewer models.";
const scopeAndFirmwareMessage = (nouns: DeviceNouns): string =>
  `Changing Applies to with an existing firmware assignment could send the previous firmware to newly included ${nouns.plural}. Keep the current scope, apply your firmware changes, then edit Applies to.`;
const unsupportedTargetMessage = (nouns: DeviceNouns): string =>
  `Release channels require manufacturer and model names of 1–255 printable ASCII characters. Correct the ${nouns.singular}'s reported identity before assigning firmware.`;
// FirmwareAssignment is narrower than observed miner and upload metadata.
// Validate the trimmed values sent to the API without changing identity joins.
const supportsFirmwareAssignment = (manufacturer: string | undefined, model: string | undefined): boolean =>
  [manufacturer, model].every((value) => {
    const target = trimMinerTarget(value ?? "");
    return target.length <= 255 && /^[!-~](?:[ -~]*[!-~])?$/.test(target);
  });

const supportsFirmwareFileAssignment = (file: FirmwareFileInfo): boolean => {
  // ResolveFirmwareArtifact requires a version even for legacy catalog files.
  // Match its Go whitespace trimming and Unicode code-point limit.
  const version = trimMinerTarget(file.firmware_version ?? "");
  return (
    supportsFirmwareAssignment(file.target_manufacturer, file.target_model) &&
    version !== "" &&
    !version.includes("\u0000") &&
    Array.from(version).length <= 255
  );
};

interface AcknowledgedAssignment extends AssignmentDraft {
  label: string;
}

const hasFirmwareAssignment = (group: ReleaseChannelModelGroup, acknowledged?: AcknowledgedAssignment): boolean =>
  acknowledged ? acknowledged.firmwareFileId !== "" : group.firmwareChecksum !== "";

const isFirmwareChange = (
  group: ReleaseChannelModelGroup,
  acknowledged: AcknowledgedAssignment | undefined,
  fileId: string | undefined,
): boolean =>
  fileId !== undefined &&
  (fileId !== (acknowledged?.firmwareFileId ?? group.firmwareFileId) ||
    (fileId === "" && hasFirmwareAssignment(group, acknowledged)));

interface ApplyPreview {
  title: string;
  button: string;
  summary: string;
  count: number;
  settingsChanges: ReturnType<typeof getChannelSettingsChanges> | null;
  behaviorChangedDuringUpdate: boolean;
  scopeChanged: boolean;
  firmwareRows: { key: string; label: string; original: string; target: string }[];
}

function channelTextError(value: string, label: string, maxLength: number): string | undefined {
  const submitted = trimMinerTarget(value);
  if (submitted.includes("\u0000")) return `${label} cannot contain null characters.`;
  // Protobuf string limits count Unicode code points, not UTF-16 code units.
  if (Array.from(submitted).length > maxLength) return `${label} must be ${maxLength} characters or fewer.`;
  return undefined;
}

// Attention pill with a pulsing dot, shown while an update is ongoing.
const UpdateActivePill = ({ count, testId }: { count: number; testId?: string }) => (
  <span
    data-testid={testId}
    className="inline-flex items-center gap-1.5 rounded-full bg-intent-warning-10 px-2 py-0.5 text-200 font-normal whitespace-nowrap text-text-primary"
  >
    <span className="size-2 shrink-0 animate-pulse rounded-full bg-intent-warning-fill" />
    {count === 1 ? "Update in progress" : `${count} updates in progress`}
  </span>
);

function Section({ title, subtext, children }: { title: string; subtext?: string; children: ReactNode }): ReactElement {
  return (
    <section className="grid gap-3">
      <div className="grid">
        <div className="text-emphasis-300 text-text-primary">{title}</div>
        {subtext ? <div className="text-300 text-text-primary-70">{subtext}</div> : null}
      </div>
      {children}
    </section>
  );
}

// Observed groups retain spelling and whitespace for their rows and miner reads.
// Firmware assignments and rollout joins instead use the normalized pairKey.
const observedPairKey = (group: ReleaseChannelModelGroup): string =>
  JSON.stringify([group.manufacturer, group.model, group.component]);

// A file is firmware for one component of its target; the main firmware when
// it names none.
const fileComponent = (file: FirmwareFileInfo): string => file.component ?? "";

interface FirmwarePickerCellProps {
  group: ReleaseChannelModelGroup;
  firmwareFiles: FirmwareFileInfo[];
  stagedFileId: string | undefined;
  acknowledgedAssignment?: AcknowledgedAssignment;
  selectionError?: string;
  disabled?: boolean;
  onStageFirmware: (group: ReleaseChannelModelGroup, fileId: string) => void;
}

// Files for any component whose target pair matches the group's observed pair
// under the server's ASCII fold; a group with an unknown identity matches nothing.
const filesForModel = (firmwareFiles: FirmwareFileInfo[], group: ReleaseChannelModelGroup): FirmwareFileInfo[] => {
  const key = minerTargetKey(group.manufacturer, group.model);
  return key === null || !supportsFirmwareAssignment(group.manufacturer, group.model)
    ? []
    : firmwareFiles.filter(
        (f) => supportsFirmwareFileAssignment(f) && minerTargetKey(f.target_manufacturer, f.target_model) === key,
      );
};

// Files that can be assigned to the group: firmware for its component.
const filesForGroup = (firmwareFiles: FirmwareFileInfo[], group: ReleaseChannelModelGroup): FirmwareFileInfo[] =>
  filesForModel(firmwareFiles, group).filter((f) => fileComponent(f) === group.component);

const FirmwarePickerCell = ({
  group,
  firmwareFiles,
  stagedFileId,
  acknowledgedAssignment,
  selectionError,
  disabled,
  onStageFirmware,
}: FirmwarePickerCellProps) => {
  const options = useMemo(
    () => [
      { value: "", label: "No firmware" },
      ...filesForGroup(firmwareFiles, group).map((f) => ({
        value: f.id,
        label: f.firmware_version || f.filename,
        description: f.filename,
      })),
    ],
    [firmwareFiles, group],
  );
  if (group.rollbackPending) {
    return (
      <p role="status" className="text-200 text-text-primary-70">
        Rollback saved. Refreshing firmware assignment…
      </p>
    );
  }
  // The checksum identifies the assignment even when its uploaded file is gone.
  // Keep that state distinct from an explicitly staged clear (the empty string).
  const value =
    stagedFileId ??
    acknowledgedAssignment?.firmwareFileId ??
    (group.firmwareFileId || (group.firmwareChecksum ? null : ""));
  const assignment = acknowledgedAssignment
    ? { value: acknowledgedAssignment.firmwareFileId, label: acknowledgedAssignment.label }
    : group.firmwareChecksum
      ? { value: group.firmwareFileId || null, label: group.firmwareVersion }
      : undefined;
  const targetError = supportsFirmwareAssignment(group.manufacturer, group.model)
    ? undefined
    : unsupportedTargetMessage(deviceNouns(group));

  return (
    <div className="grid gap-1">
      <FirmwarePickerButton
        label={
          isContainerPair(group)
            ? `${containerFirmwareLabel(group.component)} for ${modelLabel(group)}`
            : `Firmware for ${pairLabel(group)}`
        }
        options={options}
        value={value}
        assignment={assignment}
        onChange={(value) => onStageFirmware(group, value)}
        testId={`channel-firmware-select-${groupTestId(group)}`}
        disabled={disabled}
      />
      {!acknowledgedAssignment && hasUnavailableAssignedFirmware(group) ? (
        <p role="alert" className="text-200 text-intent-critical-fill">
          Assigned firmware is unavailable. Updates waiting for this file cannot proceed. Restore the file with the same
          checksum, or apply another version or “No firmware”.
        </p>
      ) : null}
      {selectionError || targetError ? (
        <p role="alert" className="text-200 text-intent-critical-fill">
          {selectionError || targetError}
        </p>
      ) : null}
    </div>
  );
};

interface ReleaseChannelManageViewProps {
  // Undefined creates a new channel.
  channel?: ChannelView;
  hasRefreshError?: boolean;
  rollouts: Rollout[];
  historyState?: ChannelHistoryState;
  firmwareFiles: FirmwareFileInfo[];
  minerNames: Record<string, string>;
  previewScope: (
    scope: ReleaseChannelScope,
    channelId?: bigint,
    signal?: AbortSignal,
  ) => Promise<PreviewReleaseChannelScopeResponse>;
  listChannelMiners: ReleaseChannelsApi["listChannelMiners"];
  listRolloutDevices: (rolloutId: bigint, signal?: AbortSignal) => Promise<RolloutDevice[]>;
  // Controller software versions for the channel's containers. Without it the
  // container table lists assigned firmware only.
  controllerSoftware?: ControllerSoftwareApi;
  // What the fleet's devices are called when this channel has none to go by.
  fleetNouns?: DeviceNouns;
  onSave: (draft: ReleaseChannelDraft) => Promise<void>;
  onCancelCreate?: () => void;
  onDelete?: (channel: ChannelView) => void;
  onShowHistory?: (channel: ChannelView) => void;
  onDirtyChange?: (dirty: boolean) => void;
  onApply: (channelId: bigint, assignments: AssignmentDraft[]) => Promise<Rollout[] | void>;
  writeLock?: { isLocked: boolean; tryAcquire: () => boolean; release: () => void };
}

// The per-channel management surface behind "Manage" (and the create flow):
// Assigned miners and firmware are the main management surface. General,
// Applies to and Update behavior share a draft with firmware assignments.
// Apply saves settings first so new updates use the reviewed behavior and scope.
const ReleaseChannelManageView = ({
  channel,
  hasRefreshError = false,
  rollouts,
  historyState,
  firmwareFiles,
  minerNames,
  previewScope,
  listChannelMiners,
  listRolloutDevices,
  controllerSoftware,
  fleetNouns = MINER_NOUNS,
  onSave,
  onCancelCreate,
  onDelete,
  onShowHistory,
  onDirtyChange,
  onApply,
  writeLock,
}: ReleaseChannelManageViewProps) => {
  // A different channel remounts this view; later polls rebase only fields
  // that still match the previous authoritative settings for this channel.
  const [name, setName] = useState(channel?.name ?? "");
  const [description, setDescription] = useState(channel?.description ?? "");
  const [scope, setScope] = useState<ReleaseChannelScope>(() => channel?.scope ?? create(ReleaseChannelScopeSchema));
  const [behavior, setBehavior] = useState<RolloutBehavior>(() => channel?.behavior ?? defaultBehavior());
  const [preview, setPreview] = useState<{
    scope: ReleaseChannelScope;
    load: (scope: ReleaseChannelScope, signal?: AbortSignal) => Promise<PreviewReleaseChannelScopeResponse>;
    value: PreviewReleaseChannelScopeResponse;
  } | null>(null);
  const [isSaving, setIsSaving] = useState(false);
  const [isApplying, setIsApplying] = useState(false);
  const latestChannelRef = useRef(channel);
  latestChannelRef.current = channel;
  const mountedRef = useRef(true);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);
  const [showSettings, setShowSettings] = useState(false);
  const [numberDraft, setNumberDraft] = useState<RolloutNumberDraft>({});
  const [savedDraft, setSavedDraft] = useState<{
    settings: ReleaseChannelDraft;
    beforeSave: ChannelView | undefined;
  } | null>(null);
  const [settingsBase, setSettingsBase] = useState<ChannelView | ReleaseChannelDraft | undefined>(channel);

  // A successful read restores the channel as the source of truth. Do not
  // carry an old save acknowledgement into a later, unrelated refresh error.
  if (!isSaving && !isApplying && !hasRefreshError && savedDraft !== null && channel !== savedDraft.beforeSave)
    setSavedDraft(null);

  // Staged (unapplied) firmware choices per pair key; absent key = server value.
  // Retain the observed pair as well: saving a narrower scope can remove an
  // unassigned group before the firmware write succeeds or can be retried.
  const [staged, setStaged] = useState<Record<string, { fileId: string; group: ReleaseChannelModelGroup }>>({});
  const [appliedAssignments, setAppliedAssignments] = useState<{
    assignments: Record<string, AcknowledgedAssignment>;
    beforeApply: ChannelView;
  } | null>(null);
  if (!hasRefreshError && appliedAssignments && channel !== appliedAssignments.beforeApply) setAppliedAssignments(null);
  const acknowledgedAssignments =
    appliedAssignments && (hasRefreshError || channel === appliedAssignments.beforeApply)
      ? appliedAssignments.assignments
      : {};
  const [applyError, setApplyError] = useState<string | null>(null);
  // Serialize settings and firmware writes, including clicks before React rerenders.
  const writeInFlightRef = useRef(false);
  const [showApplyDialog, setShowApplyDialog] = useState(false);
  const [minerScopePreview, setMinerScopePreview] = useState<MinerScopeChanges | null>(null);
  const minerPreviewTrigger = useRef<HTMLButtonElement | null>(null);
  const closeApplyDialog = () => {
    setShowApplyDialog(false);
    setMinerScopePreview(null);
    minerPreviewTrigger.current = null;
  };
  useLayoutEffect(() => {
    if (!minerScopePreview && minerPreviewTrigger.current) {
      minerPreviewTrigger.current.focus();
      minerPreviewTrigger.current = null;
    }
  }, [minerScopePreview]);
  const [submittedPreview, setSubmittedPreview] = useState<ApplyPreview | null>(null);
  // Pair whose miner table is open in the "View miners" modal.
  const [minersPair, setMinersPair] = useState<string | null>(null);

  const channelId = channel?.id;
  const previewForChannel = useCallback(
    (candidate: ReleaseChannelScope, signal?: AbortSignal) => previewScope(candidate, channelId, signal),
    [previewScope, channelId],
  );
  const handlePreview = useCallback(
    (value: PreviewReleaseChannelScopeResponse | null) =>
      setPreview(value ? { scope, load: previewForChannel, value } : null),
    [scope, previewForChannel],
  );

  const savedSettings =
    savedDraft && (isApplying || hasRefreshError || channel === savedDraft.beforeSave) ? savedDraft.settings : channel;
  if (!isSaving && !isApplying && savedSettings !== settingsBase) {
    setSettingsBase(savedSettings);
    if (settingsBase && savedSettings) {
      if (trimMinerTarget(name) === settingsBase.name && savedSettings.name !== settingsBase.name)
        setName(savedSettings.name);
      if (
        trimMinerTarget(description) === settingsBase.description &&
        savedSettings.description !== settingsBase.description
      ) {
        setDescription(savedSettings.description);
      }
      setScope(
        rebaseScope(
          scope,
          settingsBase.scope ?? create(ReleaseChannelScopeSchema),
          savedSettings.scope ?? create(ReleaseChannelScopeSchema),
        ),
      );
      setBehavior(
        rebaseBehavior(
          behavior,
          settingsBase.behavior ?? create(RolloutBehaviorSchema),
          savedSettings.behavior ?? create(RolloutBehaviorSchema),
        ),
      );
    }
  }
  const currentPreview = preview?.scope === scope && preview.load === previewForChannel ? preview.value : null;
  const scopeChanged =
    channel !== undefined && !scopeSelectionsEqual(scope, savedSettings?.scope ?? create(ReleaseChannelScopeSchema));
  const behaviorChanged = !equals(
    RolloutBehaviorSchema,
    behaviorForComparison(behavior),
    behaviorForComparison(savedSettings?.behavior ?? create(RolloutBehaviorSchema)),
  );
  const dirty =
    savedSettings === undefined ||
    trimMinerTarget(name) !== savedSettings.name ||
    trimMinerTarget(description) !== savedSettings.description ||
    scopeChanged ||
    behaviorChanged;
  const canCreateInScope =
    isScopeEmpty(scope) ||
    (currentPreview !== null && currentPreview.conflictCount === 0 && currentPreview.conflicts.length === 0);
  // Preview totals cannot distinguish retained overlaps from new ones. The
  // server compares exact conflict relations when updating an existing channel.
  const isWriting = isSaving || isApplying || (writeLock?.isLocked ?? false);
  const nameError = trimMinerTarget(name) === "" ? "Enter a name." : channelTextError(name, "Name", 100);
  const descriptionError = channelTextError(description, "Description", 1000);
  const settingsValid =
    !nameError &&
    !descriptionError &&
    scopeValidationErrors(scope).length === 0 &&
    Object.keys(rolloutBehaviorErrors(behavior)).length === 0 &&
    (channel !== undefined || canCreateInScope);
  const canSave = dirty && settingsValid && !isWriting;
  const settingsDraft: ReleaseChannelDraft = {
    name: trimMinerTarget(name),
    description: trimMinerTarget(description),
    scope,
    behavior: rolloutBehaviorForRequest(behavior),
  };

  const handleSave = async () => {
    if (writeInFlightRef.current || !canSave) return;
    if (writeLock && !writeLock.tryAcquire()) return;
    const submitted = settingsDraft;
    writeInFlightRef.current = true;
    setIsSaving(true);
    try {
      await onSave(submitted);
      // Only these submitted values were saved; edits made while waiting
      // remain dirty even if the follow-up refresh fails.
      setSavedDraft({ settings: submitted, beforeSave: channel });
      setSettingsBase(submitted);
      pushToast({
        message: channel ? "Release channel saved" : `Created release channel ${submitted.name}`,
        status: STATUSES.success,
      });
    } catch (error) {
      pushToast({
        message: error instanceof Error && error.message ? error.message : "Couldn't save the release channel",
        status: STATUSES.error,
      });
    } finally {
      writeInFlightRef.current = false;
      setIsSaving(false);
      writeLock?.release();
    }
  };

  const channelRollouts = channel ? rollouts.filter((r) => r.channelId === channel.id) : [];
  const rolloutsById = new Map(channelRollouts.map((rollout) => [rollout.id, rollout]));
  const activeForGroup = (group: ReleaseChannelModelGroup) =>
    activeRolloutForGroup(channelId ?? 0n, group, rolloutsById);
  const liveGroups = channel?.modelGroups ?? [];
  const livePairs = new Set(liveGroups.map(pairKey));
  const scopeModels = scopeChanged ? (currentPreview?.models ?? []) : [];
  const addedGroups = scopeModels
    .filter((model) => !livePairs.has(pairKey(model)))
    .map((model) =>
      create(ReleaseChannelModelGroupSchema, {
        manufacturer: model.manufacturer,
        model: model.model,
        minerCount: model.minerCount,
      }),
    );
  // The server reports a model's main firmware, and another component only
  // once it is assigned. A model whose catalog holds firmware for another
  // component can be assigned it, so it gets an unassigned row under the model.
  const observedGroups = [...liveGroups, ...addedGroups];
  const observedKeys = new Set(observedGroups.map(observedPairKey));
  const shownGroups = observedGroups.flatMap((group) => {
    if (group.component !== "") return [group];
    const components = new Set(filesForModel(firmwareFiles, group).map(fileComponent));
    components.delete("");
    const assignable = [...components]
      .sort()
      .map((component) =>
        create(ReleaseChannelModelGroupSchema, {
          manufacturer: group.manufacturer,
          model: group.model,
          component,
          minerCount: group.minerCount,
        }),
      )
      .filter((candidate) => !observedKeys.has(observedPairKey(candidate)));
    return [group, ...assignable];
  });
  const displayedPairs = new Set(shownGroups.map(pairKey));
  // A component row of a model the channel already holds is as live as the
  // model's own row: its miners and their versions can be read.
  const shownLivePairs = new Set(shownGroups.filter((group) => livePairs.has(modelKey(group))).map(pairKey));
  const modelGroups: ReleaseChannelModelGroup[] = [
    ...shownGroups,
    ...Object.entries(staged)
      .filter(([key]) => !displayedPairs.has(key))
      .map(([, { group }]) => ({ ...group, minerCount: 0, onTargetCount: 0, activeRolloutId: 0n })),
  ];
  const activeCount = new Set(modelGroups.map((group) => activeForGroup(group)?.id).filter((id) => id !== undefined))
    .size;
  // Channel-wide copy names the devices by what the channel holds or is about
  // to: miners, containers, or devices when both. A new channel goes by its
  // scope preview, and an empty one by the rest of the fleet.
  const nouns = mixedDeviceNouns(
    channel ? [...liveGroups, ...addedGroups] : (currentPreview?.models ?? []),
    fleetNouns,
  );
  // Each device type gets its own assignment table. A channel with no
  // container model keeps the single miner table, which also carries the
  // empty state.
  const containerGroups = modelGroups.filter(isContainerPair);
  const minerGroups = modelGroups.filter((group) => !isContainerPair(group));
  const assignmentSections = [
    ...(minerGroups.length > 0 || containerGroups.length === 0 ? [{ containers: false, groups: minerGroups }] : []),
    ...(containerGroups.length > 0 ? [{ containers: true, groups: containerGroups }] : []),
  ];
  const controllerSoftwareState = useChannelControllerSoftware({
    api: controllerSoftware,
    channelId,
    channelName: channel?.name ?? "",
    enabled: liveGroups.some(isContainerPair),
    refreshKey: channel,
    minerNames,
    writeLock,
  });
  // Derived from the polled channel on every render so the open modal tracks
  // live firmware versions and phases; closes if the group empties.
  const minersGroup =
    minersPair !== null
      ? modelGroups.find((group) => observedPairKey(group) === minersPair && !group.rollbackPending)
      : undefined;
  const minersRollout = minersGroup ? activeForGroup(minersGroup) : undefined;
  const minersRolloutPending = minersGroup && minersGroup.activeRolloutId > 0n && !minersRollout;

  const dirtyAssignmentsByPair = new Map<string, AssignmentDraft>();
  const invalidSelections = new Map<string, string>();
  for (const group of modelGroups) {
    const key = pairKey(group);
    const fileId = staged[key]?.fileId;
    if (group.rollbackPending && fileId !== undefined) {
      invalidSelections.set(key, "Wait for the firmware assignment to refresh before applying changes.");
    }
    const acknowledged = acknowledgedAssignments[key];
    if (fileId !== undefined && isFirmwareChange(group, acknowledged, fileId)) {
      const file = firmwareFiles.find((candidate) => candidate.id === fileId);
      const targetKey = minerTargetKey(group.manufacturer, group.model);
      const matchingFile =
        file &&
        supportsFirmwareFileAssignment(file) &&
        supportsFirmwareAssignment(group.manufacturer, group.model) &&
        targetKey !== null &&
        minerTargetKey(file.target_manufacturer, file.target_model) === targetKey &&
        fileComponent(file) === group.component
          ? file
          : undefined;
      if (fileId !== "" && !matchingFile) {
        invalidSelections.set(
          key,
          "Selected firmware is unavailable for this model. Choose another version or discard the pending changes.",
        );
      }
      // A catalog refresh must not retarget or collapse pending changes.
      // Keep invalid choices under the observed model until corrected; the
      // whole Apply remains blocked. Clears use the saved assignment's pair.
      const assignment = {
        manufacturer:
          fileId === ""
            ? (acknowledged?.manufacturer ?? group.firmwareTargetManufacturer)
            : (matchingFile?.target_manufacturer ?? group.manufacturer),
        model:
          fileId === ""
            ? (acknowledged?.model ?? group.firmwareTargetModel)
            : (matchingFile?.target_model ?? group.model),
        ...(group.component ? { component: group.component } : {}),
        firmwareFileId: fileId,
      };
      if (!supportsFirmwareAssignment(assignment.manufacturer, assignment.model)) {
        invalidSelections.set(
          key,
          "This firmware change requires manufacturer and model names of 1–255 printable ASCII characters. Correct the target identity or discard the pending changes.",
        );
      }
      // Several observed spellings can share one canonical assignment.
      dirtyAssignmentsByPair.set(key, {
        ...assignment,
        manufacturer: trimMinerTarget(assignment.manufacturer),
        model: trimMinerTarget(assignment.model),
      });
    }
  }
  const dirtyAssignments = [...dirtyAssignmentsByPair.values()];
  const savedSettingsDraft: ReleaseChannelDraft = {
    name: savedSettings?.name ?? "",
    description: savedSettings?.description ?? "",
    scope: savedSettings?.scope ?? create(ReleaseChannelScopeSchema),
    behavior: savedSettings?.behavior ?? create(RolloutBehaviorSchema),
  };
  const settingsChanges = dirty
    ? getChannelSettingsChanges(savedSettingsDraft, settingsDraft, minerNames, nouns)
    : null;
  const pendingChangeCount =
    dirtyAssignments.length +
    (settingsChanges ? settingsChanges.changes.length + settingsChanges.scopeChanges.length : 0);
  const hasUnsavedChanges = dirty || dirtyAssignments.length > 0;
  useLayoutEffect(() => {
    onDirtyChange?.(hasUnsavedChanges);
  }, [hasUnsavedChanges, onDirtyChange]);
  const assignmentCount = dirtyAssignments.filter((assignment) => assignment.firmwareFileId !== "").length;
  const assignsPsuFirmware = dirtyAssignments.some(
    (assignment) => assignment.firmwareFileId !== "" && assignment.component === PSU_FIRMWARE_COMPONENT,
  );
  const clearCount = dirtyAssignments.length - assignmentCount;
  const exceedsAssignmentLimit = dirtyAssignments.length > MAX_FIRMWARE_ASSIGNMENTS;
  const effectiveSettings = dirty ? settingsDraft : savedSettings;
  // Settings and assignments use separate RPCs. Until they can be committed
  // atomically, never expose a changed scope with an assignment being replaced.
  const scopeAndFirmwareBlocked =
    scopeChanged &&
    modelGroups.some(
      (group) =>
        dirtyAssignmentsByPair.has(pairKey(group)) &&
        hasFirmwareAssignment(group, acknowledgedAssignments[pairKey(group)]),
    );
  const canApply =
    hasUnsavedChanges &&
    (!dirty || settingsValid) &&
    !scopeAndFirmwareBlocked &&
    !exceedsAssignmentLimit &&
    invalidSelections.size === 0 &&
    !isWriting;

  const applyCopy = dirty
    ? { title: "Apply channel changes?", button: "Apply changes" }
    : clearCount === 0
      ? { title: "Start firmware update?", button: "Start update" }
      : assignmentCount === 0
        ? { title: "Clear firmware assignments?", button: "Clear assignments" }
        : { title: "Apply firmware changes?", button: "Apply changes" };
  const applySummary = [
    dirty
      ? dirtyAssignments.length > 0
        ? "Channel settings will be saved before the firmware changes are applied."
        : "Review the channel settings below."
      : "",
    assignmentCount > 0
      ? `Assign firmware for ${assignmentCount} ${assignmentCount === 1 ? "model" : "models"} in ${effectiveSettings?.name}. Updates start where needed. Pacing: ${pacingSummary(effectiveSettings?.behavior).toLowerCase()}.`
      : "",
    clearCount > 0
      ? `Clear firmware assignments for ${clearCount} ${clearCount === 1 ? "model" : "models"} in ${effectiveSettings?.name}. Clearing stops enforcement and cancels remaining updates for these models; updates already dispatched may finish.`
      : "",
    assignsPsuFirmware
      ? "PSU firmware updates one module per controller at a time. A module stops mining while its PSU updates, and a container's update stops if a PSU is left needing recovery."
      : "",
  ]
    .filter(Boolean)
    .join(" ");

  // Human-readable version for a staged file id, for the dialog summary.
  const versionLabel = (fileId: string): string => {
    if (fileId === "") return "No firmware";
    const file = firmwareFiles.find((f) => f.id === fileId);
    return file?.firmware_version || file?.filename || "unknown version";
  };
  // Original means the saved assignment, not a catalog label or one miner's
  // reported version. A successful write remains the baseline during read failures.
  const originalVersionLabel = (assignment: AssignmentDraft): string => {
    const key = pairKey(assignment);
    const acknowledged = acknowledgedAssignments[key];
    if (acknowledged) return acknowledged.firmwareFileId ? acknowledged.label : "No firmware";
    const group = modelGroups.find((group) => pairKey(group) === key);
    return group?.firmwareChecksum ? group.firmwareVersion || "Unknown version" : "No firmware";
  };

  const firmwarePreviewRow = (assignment: AssignmentDraft) => {
    let original = originalVersionLabel(assignment);
    let target = versionLabel(assignment.firmwareFileId);
    // Equal version labels can identify different payloads. Show the uploads
    // being compared, falling back to the saved checksum if its file is gone.
    if (original === target && assignment.firmwareFileId !== "") {
      const key = pairKey(assignment);
      const group = modelGroups.find((candidate) => pairKey(candidate) === key);
      const originalId = acknowledgedAssignments[key]?.firmwareFileId ?? group?.firmwareFileId;
      const originalFile = firmwareFiles.find((file) => file.id === originalId);
      const targetFile = firmwareFiles.find((file) => file.id === assignment.firmwareFileId);
      const duplicateName = originalFile && originalFile.filename === targetFile?.filename;
      const originalDetail = originalFile
        ? `${originalFile.filename}${duplicateName ? ` · ${originalFile.id}` : ""}`
        : group?.firmwareChecksum
          ? `Checksum ${group.firmwareChecksum.slice(0, 12)}`
          : `File ${originalId}`;
      const targetDetail = targetFile
        ? `${targetFile.filename}${duplicateName ? ` · ${targetFile.id}` : ""}`
        : `File ${assignment.firmwareFileId}`;
      original = `${original}\n${originalDetail}`;
      target = `${target}\n${targetDetail}`;
    }
    return { key: pairKey(assignment), label: pairLabel(assignment), original, target };
  };

  const applyPreview: ApplyPreview = submittedPreview ?? {
    ...applyCopy,
    summary: applySummary,
    count: pendingChangeCount,
    settingsChanges,
    behaviorChangedDuringUpdate: behaviorChanged && activeCount > 0,
    scopeChanged,
    firmwareRows: dirtyAssignments.map(firmwarePreviewRow),
  };

  const handleApply = async () => {
    if (writeInFlightRef.current || !channel || !canApply) return;
    if (writeLock && !writeLock.tryAcquire()) return;
    const submitted = dirtyAssignments.map((assignment) => ({
      ...assignment,
      label: versionLabel(assignment.firmwareFileId),
    }));
    const submittedSettings = dirty ? settingsDraft : null;
    const submittedSelections = staged;
    let settingsSaved = false;
    writeInFlightRef.current = true;
    setSubmittedPreview(applyPreview);
    setIsApplying(true);
    setApplyError(null);
    try {
      if (submittedSettings) {
        await onSave(submittedSettings);
        settingsSaved = true;
        if (!mountedRef.current) {
          if (submitted.length > 0)
            pushToast({
              message:
                "Channel settings were saved, but firmware changes were not applied. Open the channel to review its firmware assignments.",
              status: STATUSES.error,
            });
          return;
        }
        setSavedDraft({ settings: submittedSettings, beforeSave: latestChannelRef.current });
        setSettingsBase(submittedSettings);
      }
      const startedRollouts = submitted.length > 0 ? await onApply(channel.id, dirtyAssignments) : [];
      if (!mountedRef.current) return;
      const acknowledged: Record<string, AcknowledgedAssignment> = {};
      for (const assignment of submitted) {
        const rollout = startedRollouts?.find((candidate) => pairKey(candidate) === pairKey(assignment));
        acknowledged[pairKey(assignment)] = {
          ...assignment,
          label: rollout?.firmwareVersion || `${assignment.label} (details pending)`,
        };
      }
      // This acknowledges the write, not live miner convergence. Keep the
      // polled checksum/generation/counts untouched until a fresh read arrives.
      if (submitted.length > 0)
        setAppliedAssignments((current) => ({
          assignments: { ...current?.assignments, ...acknowledged },
          beforeApply: latestChannelRef.current ?? channel,
        }));
      setStaged((current) => {
        const remaining = { ...current };
        for (const [key, selection] of Object.entries(submittedSelections)) {
          if (remaining[key] === selection) delete remaining[key];
        }
        return remaining;
      });
      closeApplyDialog();
      pushToast({
        message: submittedSettings ? "Channel changes applied" : "Firmware changes applied",
        status: STATUSES.success,
      });
    } catch (error) {
      if (!mountedRef.current) return;
      const detail = error instanceof Error && error.message ? error.message : "Couldn't apply changes.";
      const message = settingsSaved
        ? `Channel settings were saved, but firmware changes could not be applied. Your firmware selections are still pending. ${detail}`
        : detail;
      setApplyError(message);
      pushToast({ message, status: STATUSES.error });
    } finally {
      writeInFlightRef.current = false;
      setIsApplying(false);
      setSubmittedPreview(null);
      writeLock?.release();
    }
  };

  const reviewChanges = () => {
    if (writeInFlightRef.current || !canApply) return;
    setShowSettings(false);
    setApplyError(null);
    setShowApplyDialog(true);
  };
  const discardChanges = () => {
    if (writeInFlightRef.current || isWriting) return;
    setName(savedSettings?.name ?? "");
    setDescription(savedSettings?.description ?? "");
    setScope(savedSettings?.scope ?? create(ReleaseChannelScopeSchema));
    setBehavior(savedSettings?.behavior ?? defaultBehavior());
    setNumberDraft({});
    setPreview(null);
    setStaged({});
    setApplyError(null);
    closeApplyDialog();
  };

  const lastFinished = lastFinishedByChannelAssignment(channelRollouts);

  const scopeAndFirmwareWarning = scopeAndFirmwareBlocked ? (
    <div className="grid justify-items-start gap-2">
      <p role="alert" className="text-200 text-intent-critical-fill">
        {scopeAndFirmwareMessage(nouns)}
      </p>
      <Button
        text="Keep current scope"
        variant={variants.secondary}
        size={sizes.compact}
        disabled={isWriting}
        onClick={() => {
          if (writeInFlightRef.current || isWriting) return;
          setScope(savedSettings?.scope ?? create(ReleaseChannelScopeSchema));
          setPreview(null);
        }}
      />
    </div>
  ) : null;

  const settingsFields = (
    <div className="grid gap-8">
      <Section title="General">
        <div className="grid gap-3">
          <Input
            id="channel-name"
            label="Name"
            initValue={name}
            onChange={(value) => setName(value)}
            error={nameError}
            autoFocus={!channel}
            disabled={isWriting}
          />
          <Textarea
            id="channel-description"
            label="Description"
            initValue={description}
            onChange={(value) => setDescription(value)}
            error={descriptionError}
            disabled={isWriting}
          />
        </div>
      </Section>

      <Section
        title="Update behavior"
        subtext="Batch and pilot sizes apply separately to each model. The offline limit is shared across the channel."
      >
        <RolloutControls
          behavior={behavior}
          onChange={setBehavior}
          nouns={nouns}
          numberDraft={{ values: numberDraft, onChange: setNumberDraft }}
          allowDelegated={savedSettings?.behavior?.method === RolloutMethod.DELEGATED}
          disabled={isWriting}
        />
      </Section>

      <Section
        title="Applies to"
        subtext={
          channel
            ? `Choose which ${nouns.plural} belong to this channel. Changes stay pending until you apply them.`
            : `Choose which ${nouns.plural} belong to this channel. Firmware can be assigned after creating it.`
        }
      >
        <ScopeEditor
          scope={scope}
          onChange={setScope}
          previewScope={previewForChannel}
          onPreview={handlePreview}
          editingExistingChannel={channel !== undefined}
          disabled={isWriting}
        />
      </Section>
    </div>
  );

  if (!channel) {
    return (
      <Modal
        open
        title="Create release channel"
        description={`Group ${nouns.plural} into a release channel, then assign firmware per model. ${capitalize(nouns.plural)} update automatically to their assigned version using the channel's update behavior.`}
        testId="create-release-channel-modal"
        onDismiss={() => {
          if (!writeInFlightRef.current && !isWriting) onCancelCreate?.();
        }}
        buttons={[
          {
            text: "Create channel",
            variant: variants.primary,
            onClick: handleSave,
            disabled: !canSave,
            loading: isSaving,
            testId: "save-channel",
            dismissModalOnClick: false,
          },
        ]}
      >
        <div data-testid="release-channel-new">{settingsFields}</div>
      </Modal>
    );
  }

  return (
    <div className="flex flex-col gap-8" data-testid={`release-channel-${channel.name}`}>
      <div className="flex items-start justify-between gap-4 phone:flex-col phone:items-stretch">
        <div className="flex flex-col gap-1">
          <div className="flex items-center gap-3">
            <h2 className="text-heading-200 text-text-primary">{channel.name}</h2>
            {activeCount > 0 ? <UpdateActivePill count={activeCount} testId="channel-update-pill" /> : null}
          </div>
          <div className="flex items-center gap-2 text-200 text-text-primary-50">
            <span>{channelMembersLabel(channel.minerCount, liveGroups)}</span>
            <span>·</span>
            <span>{modelCount(liveGroups) === 1 ? "1 model" : `${modelCount(liveGroups)} models`}</span>
          </div>
        </div>
        <div className="flex gap-2 phone:flex-col phone:items-stretch">
          <Button
            variant={variants.secondary}
            size={sizes.compact}
            text="Channel settings"
            disabled={isWriting}
            onClick={() => {
              if (!writeInFlightRef.current) setShowSettings(true);
            }}
            testId="channel-settings"
          />
          {hasUnsavedChanges ? (
            <>
              <Button
                variant={variants.secondary}
                size={sizes.compact}
                text="Discard"
                disabled={isWriting}
                onClick={discardChanges}
              />
              <Button
                variant={variants.primary}
                size={sizes.compact}
                text="Apply changes"
                ariaLabel={`Apply changes (${pendingChangeCount})`}
                suffixIcon={
                  <span
                    aria-hidden="true"
                    data-testid="pending-change-count"
                    className="inline-flex h-5 min-w-5 items-center justify-center rounded-full bg-surface-base px-1 text-emphasis-200 text-text-primary tabular-nums"
                  >
                    {pendingChangeCount}
                  </span>
                }
                disabled={!canApply}
                onClick={reviewChanges}
                testId="apply-firmware-changes"
              />
            </>
          ) : onShowHistory ? (
            <Button
              variant={variants.secondary}
              size={sizes.compact}
              text="History"
              onClick={() => onShowHistory(channel)}
              testId="channel-history"
            />
          ) : null}
        </div>
      </div>

      {!showSettings && !showApplyDialog ? scopeAndFirmwareWarning : null}
      {assignmentSections.map(({ containers, groups }, index) => (
        <Section
          key={containers ? "containers" : "miners"}
          title={containers ? "Assigned Proto Containers" : "Assigned miners"}
          subtext={
            containers
              ? controllerSoftware
                ? "Grouped by container model and component. Firmware updates wait for containers that are behind on controller software."
                : "Grouped by container model and component. Choose a version for each, or view the individual containers."
              : "Grouped by hardware model. Choose a firmware version for each model, or view its individual miners."
          }
        >
          {exceedsAssignmentLimit && index === 0 ? (
            <p role="alert" className="text-200 text-intent-critical-fill">
              {assignmentLimitMessage}
            </p>
          ) : null}
          {groups.length === 0 ? (
            <span className="text-300 text-text-primary-50">
              No {nouns.plural} in scope yet. Open Channel settings and change Applies to to include {nouns.plural}.
            </span>
          ) : (
            <table
              aria-label={containers ? "Assigned Proto Containers by model" : "Assigned miners by model"}
              className="w-full text-left text-200"
            >
              <thead>
                <tr className="text-text-primary-50">
                  <th className="py-1.5 pr-4 font-normal">Model</th>
                  <th className="py-1.5 pr-4 font-normal">{containers ? "Containers" : "Miners"}</th>
                  <th className="py-1.5 pr-4 font-normal">{containers ? "Version" : "Firmware"}</th>
                  <th className="py-1.5 pr-4 font-normal">Update status</th>
                  <th className="py-1.5 font-normal">
                    <span className="sr-only">Actions</span>
                  </th>
                </tr>
              </thead>
              <tbody className="text-text-primary">
                {groups.map((group) => {
                  const acknowledged = acknowledgedAssignments[pairKey(group)];
                  const activeRollout = acknowledged ? undefined : activeForGroup(group);
                  const rolloutPending = group.activeRolloutId > 0n && !activeRollout;
                  const live = shownLivePairs.has(pairKey(group));
                  // The target holds every firmware the channel sends a container,
                  // so each component row says why it waits. The target itself is
                  // set once per model, on the row of its main firmware.
                  const holdsFirmware = containers && controllerSoftware !== undefined && live;
                  const showControllerSoftware = holdsFirmware && !group.component;
                  const holdMessage =
                    holdsFirmware &&
                    !controllerSoftwareState.isRefreshingPair(group) &&
                    hasFirmwareAssignment(group, acknowledged)
                      ? controllerSoftwareHoldMessage(controllerSoftwareState.forPair(group))
                      : null;
                  return [
                    showControllerSoftware ? (
                      <ControllerSoftwareRow
                        key={`${observedPairKey(group)}:controller-software`}
                        group={group}
                        state={controllerSoftwareState}
                        disabled={isWriting}
                      />
                    ) : null,
                    <tr
                      key={observedPairKey(group)}
                      className="border-t border-border-5"
                      data-testid={`model-group-${groupTestId(group)}`}
                    >
                      <td className="py-3 pr-4">
                        <div className="text-emphasis-300">{containers ? modelLabel(group) : pairLabel(group)}</div>
                        {containers ? (
                          <div className="text-text-primary-70">{containerFirmwareLabel(group.component)}</div>
                        ) : null}
                      </td>
                      <td className="py-3 pr-4">{group.minerCount.toLocaleString()}</td>
                      <td className="py-3 pr-4">
                        <FirmwarePickerCell
                          group={group}
                          firmwareFiles={firmwareFiles}
                          stagedFileId={staged[pairKey(group)]?.fileId}
                          acknowledgedAssignment={acknowledged}
                          selectionError={invalidSelections.get(pairKey(group))}
                          disabled={isWriting}
                          onStageFirmware={(g, fileId) => {
                            if (!writeInFlightRef.current && !isWriting) {
                              const key = pairKey(g);
                              setStaged((prev) => {
                                const next = { ...prev };
                                if (!isFirmwareChange(g, acknowledged, fileId)) delete next[key];
                                else next[key] = { fileId, group: g };
                                return next;
                              });
                            }
                          }}
                        />
                      </td>
                      <td className="py-3 pr-4">
                        {acknowledged ? (
                          <span className="text-text-primary-50">Refreshing update status</span>
                        ) : !live ? (
                          <span className="text-text-primary-50">{INACTIVE_PLACEHOLDER}</span>
                        ) : activeRollout ? (
                          <RolloutProgressIndicator
                            group={group}
                            rollout={activeRollout}
                            testId={`model-group-rollout-progress-${groupTestId(group)}`}
                          />
                        ) : (
                          <ModelStatusCell
                            historyState={historyState}
                            group={group}
                            activeRollout={activeRollout}
                            lastFinished={lastFinished.get(channelAssignmentKey(channel.id, group))}
                          />
                        )}
                        {holdMessage ? (
                          <p
                            role="status"
                            className="mt-1 text-text-primary-70"
                            data-testid={`controller-software-hold-${groupTestId(group)}`}
                          >
                            {holdMessage}
                          </p>
                        ) : null}
                      </td>
                      <td className="py-3 text-right">
                        {group.minerCount > 0 ? (
                          <Button
                            variant={variants.secondary}
                            size={sizes.compact}
                            text={containers ? "View containers" : "View miners"}
                            disabled={!live || acknowledged !== undefined || rolloutPending || group.rollbackPending}
                            onClick={() => setMinersPair(observedPairKey(group))}
                            testId={`view-miners-${groupTestId(group)}`}
                          />
                        ) : null}
                      </td>
                    </tr>,
                  ];
                })}
              </tbody>
            </table>
          )}
        </Section>
      ))}

      {showSettings ? (
        <Modal
          open
          title="Channel settings"
          description="Edit settings, then review and apply them with any pending firmware changes."
          testId="channel-settings-modal"
          onDismiss={() => {
            if (!writeInFlightRef.current && !isWriting) setShowSettings(false);
          }}
          buttons={[
            {
              text: "Review changes",
              variant: variants.primary,
              onClick: reviewChanges,
              disabled: !canApply,
              loading: isApplying,
              testId: "save-channel",
              dismissModalOnClick: false,
            },
          ]}
        >
          {settingsFields}
          {scopeAndFirmwareWarning ? <div className="mt-6">{scopeAndFirmwareWarning}</div> : null}
          {onDelete ? (
            <div className="mt-8">
              <Section
                title="Delete this channel"
                subtext="Deleting this channel stops firmware enforcement and removes its update history. Cancel active updates and wait for any dispatched commands to finish first."
              >
                <div className="flex flex-col items-start gap-3">
                  <Button
                    variant={variants.danger}
                    size={sizes.compact}
                    text="Delete channel"
                    disabled={hasUnsavedChanges || isWriting}
                    onClick={() => {
                      if (!writeInFlightRef.current && !isWriting && !hasUnsavedChanges) onDelete(channel);
                    }}
                    testId="delete-channel"
                  />
                  {hasUnsavedChanges ? (
                    <p className="text-200 text-text-primary-70">
                      Apply or discard your changes before deleting this channel.
                    </p>
                  ) : null}
                </div>
              </Section>
            </div>
          ) : null}
        </Modal>
      ) : null}

      {minersGroup && !minersRolloutPending && !acknowledgedAssignments[pairKey(minersGroup)] ? (
        <ModelMinersModal
          channelId={channel.id}
          channelName={channel.name}
          group={minersGroup}
          activeRollout={minersRollout}
          minerNames={minerNames}
          listChannelMiners={listChannelMiners}
          listRolloutDevices={listRolloutDevices}
          onClose={() => setMinersPair(null)}
        />
      ) : null}

      {controllerSoftwareState.dialogs}

      <Dialog
        open={showApplyDialog}
        inert={minerScopePreview !== null}
        title={applyPreview.title}
        subtitle={applyPreview.summary}
        testId="apply-firmware-dialog"
        onDismiss={() => {
          if (!isApplying) closeApplyDialog();
        }}
        buttons={[
          {
            text: "Cancel",
            variant: variants.secondary,
            onClick: () => closeApplyDialog(),
            disabled: isApplying,
          },
          {
            text: applyPreview.button,
            variant: variants.primary,
            onClick: handleApply,
            disabled: !canApply,
            loading: isApplying,
          },
        ]}
      >
        <p role="status" className="mb-4 text-200 text-text-primary-70">
          {applyPreview.count} {applyPreview.count === 1 ? "change" : "changes"} pending
        </p>
        {scopeAndFirmwareWarning}
        {applyError ? (
          <p role="alert" className="mb-3 text-200 text-intent-critical-fill">
            {applyError}
          </p>
        ) : null}
        {dirty && !settingsValid ? (
          <p role="alert" className="mb-3 text-200 text-intent-critical-fill">
            Correct the channel settings before applying changes.
          </p>
        ) : null}
        {invalidSelections.size > 0 ? (
          <p role="alert" className="mb-3 text-200 text-intent-critical-fill">
            Choose valid firmware for every changed model or discard the pending changes.
          </p>
        ) : null}
        {exceedsAssignmentLimit ? (
          <p role="alert" className="mb-3 text-200 text-text-primary">
            {assignmentLimitMessage}
          </p>
        ) : null}
        {applyPreview.settingsChanges ? (
          <div className="mb-5">
            <ChannelSettingsChanges
              changes={applyPreview.settingsChanges}
              onViewMiners={(changes, trigger) => {
                minerPreviewTrigger.current = trigger;
                setMinerScopePreview(changes);
              }}
            />
            {applyPreview.behaviorChangedDuringUpdate ? (
              <p className="mt-3 text-200 text-text-primary-70">
                Updates already in progress keep their original behavior, except for the channel-wide offline limit.
              </p>
            ) : null}
            {applyPreview.scopeChanged ? (
              <p className="mt-3 text-200 text-text-primary-70">
                Scope changes also affect current firmware assignments.
              </p>
            ) : null}
          </div>
        ) : null}
        {applyPreview.firmwareRows.length > 0 ? (
          <section aria-label="Firmware changes">
            <h3 className="mb-2 text-emphasis-300">Firmware</h3>
            <ChangePreviewTable label="Firmware changes" subject="Model" rows={applyPreview.firmwareRows} />
          </section>
        ) : null}
      </Dialog>
      {showApplyDialog && minerScopePreview ? (
        <MinerScopeChangesModal changes={minerScopePreview} onClose={() => setMinerScopePreview(null)} />
      ) : null}
    </div>
  );
};

export default ReleaseChannelManageView;
