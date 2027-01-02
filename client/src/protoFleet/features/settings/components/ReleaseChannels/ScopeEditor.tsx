import { type ReactElement, useEffect, useMemo, useState } from "react";
import { create } from "@bufbuild/protobuf";

import { mixedDeviceNouns, nounCountLabel } from "./rolloutStatus";
import { isScopeEmpty, scopeSummary, scopeValidationErrors } from "./scopeUtils";
import type { Container } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import {
  type PreviewReleaseChannelScopeResponse,
  type ReleaseChannelScope,
  ReleaseChannelScopeSchema,
} from "@/protoFleet/api/generated/rollout/v1/rollout_pb";
import { unknownDevices, useContainerCatalog } from "@/protoFleet/api/useContainerCatalog";
import TargetSelectButton, { getTargetButtonLabel } from "@/protoFleet/components/TargetSelectButton";
import {
  BuildingSelectionModal,
  ContainerSelectionModal,
  GroupSelectionModal,
  MinerSelectionModal,
  RackSelectionModal,
  SiteSelectionModal,
} from "@/protoFleet/components/TargetSelectionModal";

import { useHasPermission } from "@/protoFleet/store";
import { applyMinerPickerEdits, applyPickerEdits } from "@/protoFleet/utils/applyPickerEdits";
import Button, { sizes, variants } from "@/shared/components/Button";

const PREVIEW_DEBOUNCE_MS = 300;

type SelectionKind = "site" | "building" | "rack" | "group" | "miner" | "container";

const NO_CONTAINERS: Container[] = [];

const toStrings = (ids: bigint[]): string[] => ids.map((id) => id.toString());
const toBigInts = (ids: string[]): bigint[] => ids.map((id) => BigInt(id));

interface PreviewRequest {
  scope: ReleaseChannelScope;
  load: (scope: ReleaseChannelScope, signal?: AbortSignal) => Promise<PreviewReleaseChannelScopeResponse>;
  attempt: number;
}

interface PreviewSnapshot {
  request: PreviewRequest;
  value: PreviewReleaseChannelScopeResponse;
}

interface ScopeEditorProps {
  scope: ReleaseChannelScope;
  onChange: (scope: ReleaseChannelScope) => void;
  // Resolves the scope live: miners per model and overlapping channels.
  previewScope: (scope: ReleaseChannelScope, signal?: AbortSignal) => Promise<PreviewReleaseChannelScopeResponse>;
  onPreview?: (preview: PreviewReleaseChannelScopeResponse | null) => void;
  // What an existing channel applies to now. Omitted for a new channel.
  savedScope?: ReleaseChannelScope;
  disabled?: boolean;
}

// The "Applies to" section: one selector per placement level, opening the
// shared target selection modals and overlap validation. Creation also shows
// a live readout of what the scope resolves to.
const ScopeEditor = ({
  scope,
  onChange,
  previewScope,
  onPreview,
  savedScope,
  disabled = false,
}: ScopeEditorProps): ReactElement => {
  const editingExistingChannel = savedScope !== undefined;
  const canReadSites = useHasPermission("site:read");
  const canReadRacks = useHasPermission("rack:read");
  const canReadMiners = useHasPermission("miner:read");
  const canSelectTargets = canReadSites || canReadRacks || canReadMiners;
  const [openModal, setOpenModal] = useState<SelectionKind | null>(null);
  // Loads with the editor so a selection made later is classified at once.
  const catalog = useContainerCatalog();
  const {
    canRead: canReadContainers,
    containers,
    identifiers: containerIds,
    loading: catalogLoading,
    failed: catalogFailed,
  } = catalog;
  const minerIds = scope.deviceIdentifiers.filter((id) => !containerIds.has(id));
  // `minerIds` has these identifiers too.
  const unknownIds = unknownDevices(scope.deviceIdentifiers, savedScope?.deviceIdentifiers ?? [], catalog);
  const minerNoun = unknownIds.length > 0 ? "device" : "miner";
  // Hold both selectors back until a catalog loads, so a container is never
  // shown as a miner or handed to the miner picker. A caller who cannot read
  // every container has no better catalog to wait for, so the miner picker opens.
  const unclassified = containers === undefined && unknownIds.length > 0;
  const classifying = unclassified && catalogLoading;
  const countContainers = (target: ReleaseChannelScope) =>
    target.deviceIdentifiers.filter((id) => containerIds.has(id)).length;
  const summarize = (target: ReleaseChannelScope) =>
    unclassified ? "selection" : scopeSummary(target, countContainers(target), minerNoun);
  // The identifiers handed to the open miner or container picker. Its save
  // applies only what changed among these to the scope as it stands by then.
  const [pickerIds, setPickerIds] = useState<string[]>([]);
  const selectionButtons = [
    ["site", "Sites", scope.siteIds.length, canReadSites],
    ["building", "Buildings", scope.buildingIds.length, canReadSites],
    ["rack", "Racks", scope.rackIds.length, canReadRacks],
    ["group", "Groups", scope.groupIds.length, canReadRacks],
    ["miner", "Miners", minerIds.length, canReadMiners],
    ["container", "Containers", scope.deviceIdentifiers.length - minerIds.length, canReadContainers],
  ] as const;
  const [previewAttempt, setPreviewAttempt] = useState(0);
  const request = useMemo(
    () => ({ scope, load: previewScope, attempt: previewAttempt }),
    [scope, previewScope, previewAttempt],
  );
  const [lastPreview, setLastPreview] = useState<PreviewSnapshot | null>(null);
  const [previewError, setPreviewError] = useState<{ request: PreviewRequest; message: string } | null>(null);
  const validationErrors = scopeValidationErrors(scope);
  const previewMatchesScope = lastPreview?.request === request;
  const currentError = previewError?.request === request ? previewError.message : null;
  const preview = previewMatchesScope && !currentError && validationErrors.length === 0 ? lastPreview.value : null;

  const update = (patch: Partial<ReleaseChannelScope>) =>
    onChange(create(ReleaseChannelScopeSchema, { ...scope, ...patch }));

  // Debounced so a burst of selections resolves once; the latest request
  // wins. Invalidate the parent's conflict result immediately; old successful
  // results remain labeled as previous context, never as the changed scope.
  useEffect(() => {
    let cancelled = false;
    let controller: AbortController | undefined;
    onPreview?.(null);
    if (isScopeEmpty(request.scope) || scopeValidationErrors(request.scope).length > 0) return;
    const timer = setTimeout(() => {
      controller = new AbortController();
      request
        .load(request.scope, controller.signal)
        .then((result) => {
          if (cancelled) return;
          setLastPreview({ request, value: result });
          setPreviewError(null);
          onPreview?.(result);
        })
        .catch((error: unknown) => {
          if (cancelled) return;
          setPreviewError({
            request,
            message: error instanceof Error && error.message ? error.message : "Couldn't resolve the selection",
          });
          onPreview?.(null);
        });
    }, PREVIEW_DEBOUNCE_MS);
    return () => {
      cancelled = true;
      clearTimeout(timer);
      controller?.abort();
    };
    // onPreview is a notification callback; re-resolving when the parent
    // re-renders with a new function identity would loop.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [request]);

  return (
    <div className="flex flex-col gap-3" data-testid="scope-editor">
      <div className="grid">
        {selectionButtons.map(([kind, label, count, permitted]) => {
          if (!permitted) return null;
          const pending = unclassified && (kind === "miner" || kind === "container");
          const noun = kind === "miner" ? minerNoun : kind;
          return (
            <TargetSelectButton
              key={kind}
              label={label}
              value={pending ? (classifying ? "Loading…" : "Unavailable") : getTargetButtonLabel(count, noun)}
              disabled={disabled || pending}
              onClick={() => {
                if (kind === "miner") setPickerIds(minerIds);
                if (kind === "container") setPickerIds(scope.deviceIdentifiers.filter((id) => containerIds.has(id)));
                setOpenModal(kind);
              }}
            />
          );
        })}
      </div>

      {unclassified && catalogFailed ? (
        <p role="alert" className="text-200 text-intent-critical-fill">
          Couldn&apos;t load containers. Miners and containers can be changed once they load.
        </p>
      ) : null}
      {canReadMiners && unknownIds.length > 0 && !unclassified ? (
        <p className="text-200 text-text-primary-50">
          You don&apos;t have access to all containers. Devices that the miner list doesn&apos;t show stay in this
          channel.
        </p>
      ) : null}

      <ScopePreview
        scope={scope}
        summarize={summarize}
        preview={classifying ? null : preview}
        error={currentError}
        validationErrors={validationErrors}
        previousPreview={preview || classifying ? null : lastPreview}
        editingExistingChannel={editingExistingChannel}
        canSelectTargets={canSelectTargets}
        retryDisabled={disabled}
        onRetry={() => {
          onPreview?.(null);
          setPreviewAttempt((attempt) => attempt + 1);
        }}
      />

      {canReadSites && openModal === "site" ? (
        <SiteSelectionModal
          open
          selectedSiteIds={toStrings(scope.siteIds)}
          onDismiss={() => setOpenModal(null)}
          onSave={(selection) => {
            update({ siteIds: toBigInts(selection.siteIds) });
            setOpenModal(null);
          }}
        />
      ) : null}
      {canReadSites && openModal === "building" ? (
        <BuildingSelectionModal
          open
          selectedBuildingIds={toStrings(scope.buildingIds)}
          onDismiss={() => setOpenModal(null)}
          onSave={(buildingIds) => {
            update({ buildingIds: toBigInts(buildingIds) });
            setOpenModal(null);
          }}
        />
      ) : null}
      {canReadRacks && openModal === "rack" ? (
        <RackSelectionModal
          open
          selectedRackIds={toStrings(scope.rackIds)}
          onDismiss={() => setOpenModal(null)}
          onSave={(rackIds) => {
            update({ rackIds: toBigInts(rackIds) });
            setOpenModal(null);
          }}
        />
      ) : null}
      {canReadRacks && openModal === "group" ? (
        <GroupSelectionModal
          open
          selectedGroupIds={toStrings(scope.groupIds)}
          onDismiss={() => setOpenModal(null)}
          onSave={(groupIds) => {
            update({ groupIds: toBigInts(groupIds) });
            setOpenModal(null);
          }}
        />
      ) : null}
      {canReadMiners && openModal === "miner" ? (
        <MinerSelectionModal
          open
          selectedMinerIds={pickerIds}
          filterConfig={canReadRacks ? undefined : { showRackFilter: false, showGroupFilter: false }}
          onDismiss={() => setOpenModal(null)}
          onSave={(selection) => {
            update({
              deviceIdentifiers: applyMinerPickerEdits(
                scope.deviceIdentifiers,
                pickerIds,
                selection,
                catalog,
                unknownIds,
              ),
            });
            setOpenModal(null);
          }}
        />
      ) : null}
      {canReadContainers && openModal === "container" ? (
        <ContainerSelectionModal
          containers={containers ?? NO_CONTAINERS}
          loading={catalogLoading}
          hasLoadError={catalogFailed}
          selectedIdentifiers={scope.deviceIdentifiers}
          onDismiss={() => setOpenModal(null)}
          onSave={(identifiers) => {
            // The picker returns only the containers it lists, so one that
            // left the catalog while it was open was not unticked.
            const offered = pickerIds.filter((id) => containerIds.has(id));
            update({ deviceIdentifiers: applyPickerEdits(scope.deviceIdentifiers, offered, identifiers) });
            setOpenModal(null);
          }}
        />
      ) : null}
    </div>
  );
};

// What the scope resolves to right now, and any channels it would overlap.
const ScopePreview = ({
  scope,
  summarize,
  preview,
  error,
  validationErrors,
  previousPreview,
  editingExistingChannel,
  canSelectTargets,
  retryDisabled,
  onRetry,
}: {
  scope: ReleaseChannelScope;
  summarize: (scope: ReleaseChannelScope) => string;
  preview: PreviewReleaseChannelScopeResponse | null;
  error: string | null;
  validationErrors: string[];
  previousPreview: PreviewSnapshot | null;
  editingExistingChannel: boolean;
  canSelectTargets: boolean;
  retryDisabled: boolean;
  onRetry: () => void;
}): ReactElement | null => {
  if (isScopeEmpty(scope)) {
    return (
      <p className="text-200 text-text-primary-50" data-testid="scope-preview">
        {canSelectTargets
          ? "Select sites, buildings, racks, groups, or individual miners and containers. Each can belong to one release channel."
          : "You can save an empty channel. Selecting targets requires permission to view sites, racks or miners."}
      </p>
    );
  }
  if (validationErrors.length > 0 || error || !preview) {
    return (
      <div className="flex flex-col gap-1 text-200" data-testid="scope-preview">
        {validationErrors.length > 0 ? (
          <div role="alert" className="text-intent-critical-fill">
            {validationErrors.map((message) => (
              <p key={message}>{message}</p>
            ))}
          </div>
        ) : error ? (
          <>
            <p role="alert" className="text-intent-critical-fill">
              {error}
            </p>
            {!editingExistingChannel ? (
              <p className="text-text-primary-50">
                Resolve this selection before creating the channel, or clear it to create an empty channel.
              </p>
            ) : null}
            <Button
              text="Retry preview"
              variant={variants.secondary}
              size={sizes.compact}
              onClick={onRetry}
              disabled={retryDisabled}
            />
          </>
        ) : (
          <p className="text-text-primary-50">
            Resolving {summarize(scope)}…
            {!editingExistingChannel ? " Wait for the preview before creating the channel." : ""}
          </p>
        )}
        {previousPreview && !editingExistingChannel ? (
          <p className="text-text-primary-50">
            Last valid preview: {summarize(previousPreview.request.scope)} · covers{" "}
            {nounCountLabel(mixedDeviceNouns(previousPreview.value.models), previousPreview.value.minerCount)}.
          </p>
        ) : null}
      </div>
    );
  }
  if (editingExistingChannel && preview.conflicts.length === 0) return null;
  // A scope can cover miners, containers, or both; the preview's models say which.
  const nouns = mixedDeviceNouns(preview.models);
  const models = preview.models.map((m) => `${m.minerCount.toLocaleString()} ${m.model || "unknown model"}`).join(", ");
  return (
    <div className="flex flex-col gap-1 text-200" data-testid="scope-preview">
      {!editingExistingChannel ? (
        <span className="text-text-primary">
          {summarize(scope)} · covers {nounCountLabel(nouns, preview.minerCount)}
          {models ? ` (${models})` : ""}
        </span>
      ) : null}
      {preview.conflicts.length > 0 ? (
        <span className="text-text-critical" data-testid="scope-conflicts">
          Overlaps{" "}
          {preview.conflicts.map((c) => `${c.channelName} (${nounCountLabel(nouns, c.minerCount)})`).join(", ")}.{" "}
          {editingExistingChannel
            ? "Existing overlaps can remain. Changes that add new overlaps cannot be saved."
            : `Remove those ${nouns.plural} from one of the channels before saving.`}
        </span>
      ) : null}
    </div>
  );
};

export default ScopeEditor;
