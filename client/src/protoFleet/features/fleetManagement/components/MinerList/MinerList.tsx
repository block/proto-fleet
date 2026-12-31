import { type ReactNode, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useLocation, useNavigate, useSearchParams } from "react-router-dom";

import clsx from "clsx";
import { create } from "@bufbuild/protobuf";
import MinerFirmwareHistoryModal from "../MinerFirmwareHistoryModal/MinerFirmwareHistoryModal";
import {
  componentIssues,
  deviceStatusFilterStates,
  minerCols,
  minerColTitles,
  type MinerColumn,
  MINERS_PAGE_SIZE,
} from "./constants";
import ManageColumnsModal from "./ManageColumnsModal";
import createMinerColConfig from "./minerColConfig";
import { buildActiveMinerColumns, type MinerTableColumnPreferences } from "./minerTableColumnPreferences";
import { minerIdentifierFromSelectionKey, type MiningSelectionKey, selectedMinerIdentifiers } from "./miningSelection";
import { getColumnForSortField, getDefaultSortDirection, SORTABLE_COLUMNS } from "./sortConfig";
import { type DeviceListItem } from "./types";
import useMinerTableColumnPreferences from "./useMinerTableColumnPreferences";
import type { FilterLabelSource } from "@/protoFleet/api/filterLabelSource";
import type { SortConfig } from "@/protoFleet/api/generated/common/v1/sort_pb";
import type { DeviceSet } from "@/protoFleet/api/generated/device_set/v1/device_set_pb";
import { ComponentType } from "@/protoFleet/api/generated/errors/v1/errors_pb";
import type { ErrorMessage } from "@/protoFleet/api/generated/errors/v1/errors_pb";
import {
  EntityKind,
  type HashboardReading,
  HashboardSlotSchema,
  type InventoryItem,
} from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";
import {
  IpRangeSchema,
  type MinerListFilter,
  MinerListFilterSchema,
  type MinerStateSnapshot,
  NumericRangeFilterSchema,
  PairingStatus,
} from "@/protoFleet/api/generated/fleetmanagement/v1/fleetmanagement_pb";
import { MiningAssetKind } from "@/protoFleet/api/generated/hosted/v1/hosted_pb";
import { DeviceStatus } from "@/protoFleet/api/generated/telemetry/v1/telemetry_pb";
import { useModuleHashboards } from "@/protoFleet/api/useModuleHashboards";
import { useOpenMinerView } from "@/protoFleet/components/EmbeddedDeviceWrapper/useOpenMinerView";
import ListPagination from "@/protoFleet/components/ListPagination";
import MinerSearchInput from "@/protoFleet/components/MinerSearchInput";
import NoFilterResultsEmptyState from "@/protoFleet/components/NoFilterResultsEmptyState";
import { ProtoFleetStatusModal } from "@/protoFleet/components/StatusModal";
import { PAGE_SCROLL_CHROME_WIDTH } from "@/protoFleet/constants/layout";
import { AuthenticateMiners } from "@/protoFleet/features/auth/components/AuthenticateMiners";
import { HashboardCell } from "@/protoFleet/features/containers/HashboardCell";
import { InventoryCell } from "@/protoFleet/features/containers/InventoryCell";
import MiningActionsMenu from "@/protoFleet/features/containers/MiningActionsMenu";
import { canOpenModuleView, useOpenEmbeddedView } from "@/protoFleet/features/containers/useOpenEmbeddedView";
import PoolSelectionPageWrapper from "@/protoFleet/features/fleetManagement/components/ActionBar/SettingsWidget/PoolSelectionPage";
import MinerListActionBar from "@/protoFleet/features/fleetManagement/components/MinerList/MinerListActionBar";
import type { BatchOperation } from "@/protoFleet/features/fleetManagement/hooks/useBatchOperations";

import {
  combinedInventoryOptions,
  combineInventoryFilters,
  separateInventoryFilters,
  splitInventoryValues,
} from "@/protoFleet/features/fleetManagement/utils/combinedInventoryFilters";
import {
  encodeActiveFiltersToURL,
  encodeFilterToURL,
  FILTER_URL_PARAM_KEYS,
  MINER_SEARCH_URL_PARAM,
  parseUrlToActiveFilters,
  RACK_WITHOUT_BUILDING_FILTER_OPTION,
  UNASSIGNED_FILTER_OPTION,
  UNASSIGNED_URL_VALUE,
  URL_PARAMS,
} from "@/protoFleet/features/fleetManagement/utils/filterUrlParams";
import { encodeSortToURL, parseSortFromURL } from "@/protoFleet/features/fleetManagement/utils/sortUrlParams";
import {
  protoFieldForTelemetryKey,
  TELEMETRY_FILTER_BOUNDS,
  type TelemetryFilterKey,
} from "@/protoFleet/features/fleetManagement/utils/telemetryFilterBounds";
import { VIEW_URL_PARAM } from "@/protoFleet/features/fleetManagement/views/savedViews";
import { accountManagementPath, can } from "@/protoFleet/features/hostedAccounts/capabilities";
import { useHostedAccounts } from "@/protoFleet/features/hostedAccounts/HostedAccountsContext";
import {
  allocationKey,
  type AssetReference,
  useFleetAccountInventory,
} from "@/protoFleet/features/hostedAccounts/useFleetAccountInventory";
import { usePoolConfigurationPermissions } from "@/protoFleet/features/poolConfigurations/api";
import { PoolAssignments } from "@/protoFleet/features/poolConfigurations/PoolAssignments";
import { useHasPermission, useUsername } from "@/protoFleet/store";

import { ChevronDown, LogoAlt, Plus, Slider } from "@/shared/assets/icons";
import Button, { sizes, variants } from "@/shared/components/Button";
import Header from "@/shared/components/Header";
import List from "@/shared/components/List";
import { type SelectionMode } from "@/shared/components/List";
import {
  ActiveFilters,
  type DropdownFilterItem,
  FilterItem,
  type NumericRangeFilterItem,
  type TextareaListFilterItem,
} from "@/shared/components/List/Filters/types";
import { type SortDirection } from "@/shared/components/List/types";
import type { ColConfig } from "@/shared/components/List/types";
import ProgressCircular from "@/shared/components/ProgressCircular";
import ResponsiveActionGroup, { type ResponsiveActionButton } from "@/shared/components/ResponsiveActionGroup";
import { Breakpoint } from "@/shared/constants/breakpoints";
import { classifySubnetLine, normalizeSubnetLine, validateSubnetLine } from "@/shared/utils/filterValidation";

type MiningListItem = { selectionKey: MiningSelectionKey } & (
  { kind: "miner"; row: DeviceListItem } | { kind: "module"; row: InventoryItem }
);

function matchesHashboardSearch(board: HashboardReading, query: string): boolean {
  const mac = board.macAddress.toLowerCase();
  const compactQuery = query.replace(/[:.-]/g, "");
  // Use the literal substring and full MAC rules in fleet_mining_assets.sql.
  return (
    board.serial.toLowerCase().includes(query) ||
    mac.includes(query) ||
    (/^[0-9a-f]{12}$/.test(compactQuery) && mac.replace(/[:.-]/g, "") === compactQuery)
  );
}

type MinerModalFlow =
  | { kind: "closed" }
  | { kind: "authenticate-miners"; deviceIdentifier: string }
  | {
      kind: "pool-selection";
      deviceIdentifier: string;
    }
  | { kind: "status-modal"; deviceIdentifier: string }
  | { kind: "firmware-history"; deviceIdentifier: string; minerName: string };

type MinerListProps = {
  inventoryItems?: InventoryItem[];
  inventoryMinerCount?: number;
  // Optional — when omitted, the heading is suppressed entirely. The Fleet
  // shell uses this on /fleet/miners since the tab nav already labels the
  // view; the standalone /miners route keeps its heading.
  title?: string;
  minerIds: string[];
  miners: Record<string, MinerStateSnapshot>;
  errorsByDevice: Record<string, ErrorMessage[]>;
  errorsLoaded: boolean | "unavailable";
  getActiveBatches: (deviceId: string) => BatchOperation[];
  /** Monotonic counter — changes when batch state mutates, used to invalidate deviceItems memo. */
  batchStateVersion?: number;
  listClassName?: string;
  paddingLeft?: Partial<Record<Breakpoint, string>>;
  /**
   * When false, the list does not create its own scroll container — the page
   * scrolls instead and the sticky header pins to the page. The Fleet shell
   * passes false; embedded usages (modals, panels) keep the default bounded
   * scroll. See List's `overflowContainer`.
   */
  overflowContainer?: boolean;
  onAddMiners?: () => void;
  totalMiners?: number;
  /**
   * Total unfiltered miner count for the "X of Y miners" subtitle display.
   */
  totalUnfilteredMiners?: number;
  /**
   * Total number of disabled miners (requiring authentication).
   * Used to calculate selectable count: totalMiners - totalDisabledMiners
   */
  totalDisabledMiners?: number;
  /**
   * Whether `totalDisabledMiners` reflects a settled response from the
   * underlying auth-needed query for the *current* filter and sort — i.e.,
   * the first request has completed AND there is no refetch in flight. The
   * all-mode bulk-action gate treats the count as unreliable until this is
   * true and falls back to blocking non-Unpair actions in the meantime.
   * Defaults to true so callers that never load the count keep the historical
   * behavior.
   */
  totalDisabledMinersFresh?: boolean;
  /**
   * Optional callback to attach refs to list row elements.
   * Used for viewport visibility tracking.
   */
  itemRef?: (itemKey: string, element: HTMLTableRowElement | null) => void;
  /**
   * Whether the list is loading. Shows a spinner in place of list items.
   */
  loading?: boolean;
  /**
   * Number of items per page. Used to compute the displayed item range (e.g., "Showing 1–100").
   * Must match the pageSize passed to useFleet.
   */
  pageSize?: number;
  /**
   * Current page index (0-based) for pagination display.
   */
  currentPage?: number;
  /**
   * Whether there is a previous page to navigate to.
   */
  hasPreviousPage?: boolean;
  /**
   * Whether there is a next page to navigate to.
   */
  hasNextPage?: boolean;
  /**
   * Callback to navigate to the next page.
   */
  onNextPage?: () => void;
  /**
   * Callback to navigate to the previous page.
   */
  onPrevPage?: () => void;
  /**
   * Current sort configuration from URL/store.
   * Passed down from parent to enable controlled sorting.
   */
  currentSort?: { field: MinerColumn; direction: SortDirection };
  /**
   * Callback when user clicks a sortable column header.
   * Parent handles URL update and API request.
   */
  onSort?: (field: MinerColumn, direction: SortDirection) => void;
  /**
   * Available model names for the model filter dropdown.
   * Comes from the API response.
   */
  availableModels?: string[];
  /**
   * Available firmware versions for the firmware filter dropdown.
   * Comes from the API response.
   */
  availableFirmwareVersions?: string[];
  /**
   * Available groups for the group filter dropdown.
   */
  availableGroups?: DeviceSet[];
  /**
   * Available racks for the rack filter dropdown.
   */
  availableRacks?: DeviceSet[];
  /**
   * Available sites for the site filter dropdown.
   */
  availableSites?: FilterLabelSource[];
  /**
   * Available buildings for the building filter dropdown.
   */
  availableBuildings?: FilterLabelSource[];
  availableContainers?: FilterLabelSource[];
  availableTanks?: FilterLabelSource[];
  availablePoolConfigurations?: FilterLabelSource[];
  /**
   * Exports the full paired miner list as CSV.
   */
  onExportCsv?: () => void | Promise<void>;
  /**
   * Whether a CSV export is currently in progress.
   */
  exportCsvLoading?: boolean;
  /** Active server-side filter — forwarded for "all" mode delete */
  currentFilter?: MinerListFilter;
  /** Current server-side sort — forwarded for bulk actions that depend on table order. */
  currentSortConfig?: SortConfig;
  /** Callback to trigger a miner list refresh (e.g., after rename or unpair). */
  onRefetchMiners?: () => void;
  /** Callback after a row-level refresh completes without resetting pagination. */
  onRefreshMinersComplete?: () => void;
  /** Callback to update a visible worker name immediately after a successful save. */
  onWorkerNameUpdated?: (deviceIdentifier: string, workerName: string) => void;
  /** Callback to merge freshly refreshed miner snapshots into the visible table. */
  onMergeMiners?: (snapshots: MinerStateSnapshot[]) => void;
  /** Callback to notify that pairing/auth completed (triggers pool polling in CompleteSetup). */
  onPairingCompleted?: () => void;
};

// Module-level so the `List`'s memoized helpers keep a stable identity.

type ScopedMinerListBodyProps = {
  inventoryItems?: InventoryItem[];
  inventoryMinerCount?: number;
  /**
   * Selection-scope identifier — when this changes, internal selection state resets.
   * Replaces the previous key-based remount strategy so children (e.g., the meta-dropdown
   * popover) keep their state across filter/page changes.
   */
  selectionScopeKey: string;
  expansionScope: string;
  activeCols: MinerColumn[];
  deviceItems: DeviceListItem[];
  minerColConfig: ReturnType<typeof createMinerColConfig>;
  filters: FilterItem[];
  handleServerFilter: (filters: ActiveFilters) => Promise<void>;
  initialActiveFilters: ActiveFilters;
  searchQuery: string;
  onSearchQueryChange: (query: string) => void;
  /**
   * Identity of the saved view the list is showing. The search input remounts
   * when it changes, which discards a query still waiting on the debounce:
   * saved views do not carry the search key, so an applied search is cleared on
   * a view switch, and a pending one must not land on the new view instead.
   */
  searchScopeKey: string;
  listClassName?: string;
  paddingLeft?: Partial<Record<Breakpoint, string>>;
  overflowContainer?: boolean;
  totalMiners?: number;
  totalUnfilteredMiners?: number;
  totalDisabledMiners: number;
  totalDisabledMinersFresh: boolean;
  itemRef?: (itemKey: string, element: HTMLTableRowElement | null) => void;
  hasActiveFilters: boolean;
  onAddMiners?: () => void;
  onExportCsv?: () => void | Promise<void>;
  exportCsvLoading?: boolean;
  onOpenManageColumns: () => void;
  handleClearFilters: () => void;
  isRowDisabled: (item: DeviceListItem) => boolean;
  currentFilter?: MinerListFilter;
  currentSortConfig?: SortConfig;
  currentSort?: { field: MinerColumn; direction: SortDirection };
  onSort?: (field: MinerColumn, direction: SortDirection) => void;
  firstItemIndex: number;
  lastItemIndex: number;
  shouldRenderPagination: boolean;
  hasPreviousPage: boolean;
  hasNextPage: boolean;
  handlePrevPage: () => void;
  handleNextPage: () => void;
  onRowClick: (item: DeviceListItem, index: number) => void;
  miners?: Record<string, MinerStateSnapshot>;
  minerIds?: string[];
  onRefetchMiners?: () => void;
  onWorkerNameUpdated?: (deviceIdentifier: string, workerName: string) => void;
};

const ScopedMinerListBody = ({
  inventoryItems,
  inventoryMinerCount,
  selectionScopeKey,
  expansionScope,
  activeCols,
  deviceItems,
  minerColConfig,
  filters,
  handleServerFilter,
  initialActiveFilters,
  searchQuery,
  onSearchQueryChange,
  listClassName,
  paddingLeft,
  overflowContainer,
  totalMiners,
  totalUnfilteredMiners,
  totalDisabledMiners,
  totalDisabledMinersFresh,
  itemRef,
  hasActiveFilters,
  onAddMiners,
  onExportCsv,
  exportCsvLoading = false,
  onOpenManageColumns,
  handleClearFilters,
  isRowDisabled,
  currentFilter,
  currentSortConfig,
  currentSort,
  onSort,
  firstItemIndex,
  lastItemIndex,
  shouldRenderPagination,
  hasPreviousPage,
  hasNextPage,
  handlePrevPage,
  handleNextPage,
  onRowClick,
  miners: minersProp,
  minerIds: minerIdsProp,
  onRefetchMiners,
  onWorkerNameUpdated,
  searchScopeKey,
}: ScopedMinerListBodyProps) => {
  const [selectedKeys, setSelectedKeys] = useState<MiningSelectionKey[]>([]);
  const [selectionMode, setSelectionMode] = useState<SelectionMode>("none");
  const hasInventoryOnlyFilter =
    (initialActiveFilters.dropdownFilters[URL_PARAMS.POOL_CONFIGURATION]?.length ?? 0) > 0 ||
    splitInventoryValues(initialActiveFilters.dropdownFilters.building ?? [], "container").ct1.length > 0 ||
    splitInventoryValues(initialActiveFilters.dropdownFilters.rack ?? [], "tank").ct1.length > 0;
  const [searchExpanded, setSearchExpanded] = useState(Boolean(searchQuery));
  // Reset selection when the scope key changes (filter or page) without remounting the
  // subtree — uses the during-render derive pattern so children keep their own state.
  const [prevSelectionScopeKey, setPrevSelectionScopeKey] = useState(selectionScopeKey);
  if (prevSelectionScopeKey !== selectionScopeKey) {
    setPrevSelectionScopeKey(selectionScopeKey);
    setSelectedKeys([]);
    setSelectionMode("none");
  }
  const { read: canReadPoolConfigurations } = usePoolConfigurationPermissions();
  const hasInventory = inventoryItems !== undefined;
  const sortableColumnsSet = useMemo(
    () =>
      new Set(
        SORTABLE_COLUMNS.filter(
          (column) => column !== minerCols.poolConfiguration || (hasInventory && canReadPoolConfigurations),
        ),
      ),
    [hasInventory, canReadPoolConfigurations],
  );

  const { openModule } = useOpenEmbeddedView();
  // Polls can add or remove matches. An explicit toggle persists within the scope.
  const [expansion, setExpansion] = useState({
    scope: expansionScope,
    overrides: new Map<string, boolean>(),
  });
  if (expansion.scope !== expansionScope) {
    setExpansion({ scope: expansionScope, overrides: new Map() });
  }
  const boardSearchQuery = searchQuery.trim().toLowerCase();
  const expanded = useMemo(() => {
    const ids = new Set<string>();
    for (const item of inventoryItems ?? []) {
      if (item.ref?.kind !== EntityKind.MODULE) continue;
      const id = String(item.ref.id);
      const matches = Boolean(boardSearchQuery) && item.matchingHashboardInstallationIds.length > 0;
      if (expansion.overrides.get(id) ?? matches) ids.add(id);
    }
    return ids;
  }, [expansion, inventoryItems, boardSearchQuery]);
  const toggleModule = useCallback(
    (id: string) => {
      setExpansion({ scope: expansionScope, overrides: new Map(expansion.overrides).set(id, !expanded.has(id)) });
    },
    [expansionScope, expansion, expanded],
  );
  const hashboards = useModuleHashboards([...expanded].map(BigInt), expansionScope);
  const listItems = useMemo<MiningListItem[]>(() => {
    const minersById = new Map(deviceItems.map((row) => [row.deviceIdentifier, row]));
    if (!inventoryItems)
      return deviceItems.map((row) => ({ kind: "miner", row, selectionKey: `miner:${row.deviceIdentifier}` }));
    return inventoryItems.flatMap<MiningListItem>((item) => {
      if (item.ref?.kind === EntityKind.MODULE)
        return [{ kind: "module", row: item, selectionKey: `module:${item.ref.id}` }];
      const row = minersById.get(item.deviceIdentifier);
      return row ? [{ kind: "miner", row, selectionKey: `miner:${row.deviceIdentifier}` }] : [];
    });
  }, [deviceItems, inventoryItems]);
  const referencesBySelection = useMemo(
    () =>
      new Map<MiningSelectionKey, AssetReference>(
        (inventoryItems ?? []).flatMap<[MiningSelectionKey, AssetReference]>((item) => {
          if (item.ref?.kind === EntityKind.MODULE)
            return [[`module:${item.ref.id}` as MiningSelectionKey, { kind: MiningAssetKind.MODULE, id: item.ref.id }]];
          if (item.ref?.kind === EntityKind.MINER)
            return [
              [
                `miner:${item.deviceIdentifier}` as MiningSelectionKey,
                { kind: MiningAssetKind.MINER, id: item.ref.id },
              ],
            ];
          return [];
        }),
      ),
    [inventoryItems],
  );
  const fleetAssignments = useFleetAccountInventory([...referencesBySelection.values()], true);
  const { byAsset: allocationsByAsset, loading: allocationsLoading } = fleetAssignments;
  const allocationRootId = fleetAssignments.root?.accountId;
  const listColumns = useMemo<ColConfig<MiningListItem, MiningSelectionKey, MinerColumn>>(() => {
    const result: ColConfig<MiningListItem, MiningSelectionKey, MinerColumn> = {};
    for (const column of Object.keys(minerColConfig) as MinerColumn[]) {
      const config = minerColConfig[column];
      if (!config) continue;
      result[column] = {
        ...config,
        component: (item, selected) =>
          item.kind === "miner" ? (
            config.component?.(item.row, selectedMinerIdentifiers(selected))
          ) : column === "name" ? (
            <div className="flex min-w-0 items-center">
              <button
                type="button"
                className="-ml-2 flex size-8 shrink-0 items-center justify-center rounded focus-visible:outline-2 focus-visible:outline-offset-2"
                aria-label={`${expanded.has(String(item.row.ref?.id)) ? "Collapse" : "Expand"} hashboards for ${item.row.name}`}
                aria-expanded={expanded.has(String(item.row.ref?.id))}
                aria-controls={
                  expanded.has(String(item.row.ref?.id))
                    ? [1, 2, 3].map((position) => `module-${item.row.ref?.id}-hashboard-${position}`).join(" ")
                    : undefined
                }
                onClick={() => toggleModule(String(item.row.ref?.id))}
              >
                <span aria-hidden className={expanded.has(String(item.row.ref?.id)) ? "" : "-rotate-90"}>
                  <ChevronDown />
                </span>
              </button>
              <div className="min-w-0 flex-1">
                <InventoryCell item={item.row} column={column} showCoverage={false} />
              </div>
              <MiningActionsMenu kind="module" items={[item.row]} onRefresh={onRefetchMiners} />
            </div>
          ) : (
            <InventoryCell item={item.row} column={column} showCoverage={false} />
          ),
      };
    }
    result.assignedAccount = {
      width: "min-w-48",
      component: (item) => {
        const ref = referencesBySelection.get(item.selectionKey);
        const allocation = ref ? allocationsByAsset.get(allocationKey(ref)) : undefined;
        if (!allocation) return allocationsLoading ? "Loading…" : "Unavailable";
        return allocation.ownerAccountId === allocationRootId ? (
          "Unassigned"
        ) : (
          <div data-no-row-click>
            <Button
              variant="textOnly"
              className="justify-start text-left"
              text={allocation.ownerAccountName}
              to={accountManagementPath(allocation.ownerAccountId)}
            />
          </div>
        );
      },
    };
    return result;
  }, [
    minerColConfig,
    expanded,
    toggleModule,
    onRefetchMiners,
    referencesBySelection,
    allocationsByAsset,
    allocationsLoading,
    allocationRootId,
  ]);
  const currentPageSelectionKeys = listItems.map((item) => item.selectionKey);
  const selectAllOnPage =
    selectionMode !== "all" &&
    (listItems.some((item) => item.kind === "module") ||
      (inventoryMinerCount !== undefined && totalMiners !== undefined && inventoryMinerCount < totalMiners));
  const headerActionButtons = useMemo<ResponsiveActionButton[]>(
    () => [
      {
        actionSheetLabel: "Manage columns",
        ariaHasPopup: "dialog",
        ariaLabel: "Manage columns",
        prefixIcon: <Slider width="w-4" />,
        onClick: onOpenManageColumns,
        testId: "manage-columns-button",
        variant: variants.secondary,
      },
      ...(onExportCsv
        ? [
            {
              disabled: (inventoryMinerCount ?? totalMiners) === 0,
              loading: exportCsvLoading,
              onClick: onExportCsv,
              text: inventoryItems ? "Export miners CSV" : "Export CSV",
              variant: variants.secondary,
            },
          ]
        : []),
      ...(onAddMiners
        ? [
            {
              onClick: onAddMiners,
              text: "Add miners",
              variant: variants.secondary,
            },
          ]
        : []),
    ],
    [exportCsvLoading, inventoryItems, inventoryMinerCount, onAddMiners, onExportCsv, onOpenManageColumns, totalMiners],
  );

  const handleSelectAllMiners = useCallback(() => {
    // Filter-based commands cannot express typed CT1 placement scopes.
    if (hasInventoryOnlyFilter) return;
    setSelectedKeys(
      selectAllOnPage
        ? currentPageSelectionKeys
        : listItems.filter((item) => item.kind === "miner").map((item) => item.selectionKey),
    );
    setSelectionMode(selectAllOnPage ? "subset" : "all");
  }, [currentPageSelectionKeys, hasInventoryOnlyFilter, listItems, selectAllOnPage]);

  const handleSelectNoneMiners = useCallback(() => {
    setSelectedKeys([]);
    setSelectionMode("none");
  }, []);
  // The typed query only reaches the URL, and with it selectionScopeKey, after
  // the debounce. Until then the key still describes the previous scope, so an
  // all-mode selection made before typing would let a bulk action target the
  // whole prior result set while the field visibly shows a narrower query.
  // Disarm on the keystroke instead of waiting for the applied filter.
  const handleSearchQueryInput = useCallback(
    (query: string) => {
      if (query.trim() !== searchQuery.trim()) handleSelectNoneMiners();
    },
    [handleSelectNoneMiners, searchQuery],
  );

  // All-mode fails safe: when the auth-needed count hasn't settled yet, treat
  // the selection as if it includes one (off-page auth-needed miners are
  // otherwise invisible to the gate). Once the count is loaded, OR the
  // fleet-wide count with a page-local check so the gate trips on visible
  // rows even if the count refresh hasn't caught up.
  const selectedIncludesUnauthenticatedMiner = useMemo(
    () =>
      selectionMode === "all"
        ? !totalDisabledMinersFresh || totalDisabledMiners > 0 || deviceItems.some(isRowDisabled)
        : selectedMinerIdentifiers(selectedKeys).some((id) =>
            deviceItems.some((item) => item.deviceIdentifier === id && isRowDisabled(item)),
          ),
    [deviceItems, isRowDisabled, selectedKeys, selectionMode, totalDisabledMiners, totalDisabledMinersFresh],
  );
  const handleItemRef = useCallback(
    (key: MiningSelectionKey, element: HTMLTableRowElement | null) => {
      const identifier = minerIdentifierFromSelectionKey(key);
      if (identifier !== undefined) itemRef?.(identifier, element);
    },
    [itemRef],
  );

  return (
    <PoolAssignments
      deviceIdentifiers={deviceItems.map((item) => item.deviceIdentifier)}
      moduleIds={listItems.flatMap((item) => (item.kind === "module" && item.row.ref ? [item.row.ref.id] : []))}
      enabled={activeCols.includes("poolConfiguration") || activeCols.includes("status")}
    >
      <List<MiningListItem, MiningSelectionKey, MinerColumn>
        getChildRows={(item) => {
          if (item.kind !== "module" || !expanded.has(String(item.row.ref?.id))) return [];
          const result = hashboards.modules[String(item.row.ref?.id)];
          return [1, 2, 3].map((position) => {
            const slot =
              result?.data?.slots.find((value) => value.position === position) ??
              create(HashboardSlotSchema, { position, occupancy: "unknown" });
            const cells: Partial<Record<MinerColumn, ReactNode>> = {};
            for (const column of Object.keys(minerColConfig) as MinerColumn[])
              cells[column] = (
                <HashboardCell
                  groups={item.row.miningGroups}
                  slot={slot}
                  column={column}
                  deviceIdentifier={item.row.deviceIdentifier}
                />
              );
            if (!result) cells.status = <span role="status">Loading…</span>;
            if (result?.error && position === 1)
              cells.status = (
                <div>
                  <p className="text-sm text-text-primary-50" role="alert">
                    Hashboards unavailable
                  </p>
                  <button type="button" className="text-sm underline" onClick={hashboards.retry}>
                    Retry hashboards
                  </button>
                </div>
              );
            // The slot can get a replacement or an identifier update between requests.
            const highlighted =
              Boolean(boardSearchQuery) &&
              slot.occupancy === "occupied" &&
              slot.board !== undefined &&
              item.row.matchingHashboardInstallationIds.includes(slot.board.installationId) &&
              matchesHashboardSearch(slot.board, boardSearchQuery);
            return {
              key: `module-${item.row.ref?.id}-hashboard-${position}`,
              label: `Hashboard ${position} in ${item.row.name}${highlighted ? ", search match" : ""}`,
              highlighted,
              cells,
            };
          });
        }}
        activeCols={activeCols.filter((column) => column !== "assignedAccount" || !!fleetAssignments.root)}
        colTitles={minerColTitles}
        colConfig={listColumns}
        filters={filters}
        onServerFilter={handleServerFilter}
        items={listItems}
        itemKey={"selectionKey"}
        customSelectedItems={selectedKeys}
        customSetSelectedItems={setSelectedKeys}
        customSelectionMode={selectionMode}
        itemSelectable
        pageScopedSelection
        hasActiveFilters={hasActiveFilters}
        trailingFilterControls={
          <div
            className={clsx("min-w-0 shrink-0", {
              // The filter row is padded on its left edge only (the page's
              // `paddingLeft`), because until now nothing in it was full-width
              // — content-sized pills simply never reached the right edge. A
              // `w-full` child does, so the expanded field would sit flush
              // against the viewport while every sibling stayed inset. Mirror
              // the page's own inset with the same variable List publishes for
              // its left padding, so the two edges cannot drift apart.
              "phone:w-full phone:pr-(--list-padding-phone)": searchExpanded || Boolean(searchQuery),
            })}
          >
            <MinerSearchInput
              key={searchScopeKey}
              id="miner-list-search"
              initialValue={searchQuery}
              onQueryChange={onSearchQueryChange}
              onQueryInput={handleSearchQueryInput}
              onExpandedChange={setSearchExpanded}
              collapsible
            />
          </div>
        }
        headerControls={
          <div className="flex min-w-0 items-center justify-end gap-2">
            <div className="hidden items-center gap-2 tablet:flex">
              <Button
                ariaLabel="Manage columns"
                ariaHasPopup="dialog"
                variant={variants.secondary}
                size={sizes.compact}
                prefixIcon={<Slider width="w-4" />}
                onClick={onOpenManageColumns}
                testId="manage-columns-button"
              />
              {onExportCsv ? (
                <Button
                  text={inventoryItems ? "Export miners CSV" : "Export CSV"}
                  variant={variants.secondary}
                  size={sizes.compact}
                  onClick={onExportCsv}
                  loading={exportCsvLoading}
                  disabled={(inventoryMinerCount ?? totalMiners) === 0}
                />
              ) : null}
              {onAddMiners ? (
                <Button text="Add miners" variant={variants.secondary} size={sizes.compact} onClick={onAddMiners} />
              ) : null}
            </div>
            <ResponsiveActionGroup
              buttons={headerActionButtons}
              buttonSize={sizes.compact}
              className="tablet:hidden"
              primaryButtonStrategy="last"
              primaryTestIdSuffix="mobile"
              sheetContentTestId="list-header-action-sheet-content"
              sheetTestId="list-header-action-sheet"
            />
          </div>
        }
        renderActionBar={(selectedItems, clearSelection, currentSelectionMode, totalSelectable) => {
          const selectedItemKeys = new Set(selectedItems);
          return (
            <div className="flex w-full justify-center">
              <MinerListActionBar
                selectedKeys={selectedItems}
                assetReferences={selectedItems.flatMap((key) => {
                  const ref = referencesBySelection.get(key);
                  return ref ? [ref] : [];
                })}
                onAssigned={() => {
                  fleetAssignments.refresh();
                  onRefetchMiners?.();
                  clearSelection();
                }}
                modules={listItems.flatMap((item) =>
                  item.kind === "module" && selectedItemKeys.has(item.selectionKey) ? [item.row] : [],
                )}
                onClearSelection={clearSelection}
                onSelectAll={hasInventoryOnlyFilter ? undefined : handleSelectAllMiners}
                selectAllOnPage={selectAllOnPage}
                onSelectNone={handleSelectNoneMiners}
                filtersActive={hasActiveFilters}
                selectionMode={currentSelectionMode}
                totalCount={currentSelectionMode === "all" ? (inventoryMinerCount ?? totalSelectable) : totalSelectable}
                currentFilter={currentFilter}
                currentSort={currentSortConfig}
                miners={minersProp}
                minerIds={minerIdsProp}
                selectionIncludesUnauthenticatedMiner={selectedIncludesUnauthenticatedMiner}
                onRefetchMiners={onRefetchMiners}
                onWorkerNameUpdated={onWorkerNameUpdated}
              />
            </div>
          );
        }}
        containerClassName={listClassName}
        tableClassName="mb-4 inline-table w-max !min-w-fit !table-fixed"
        // Match the sibling fleet tabs (Sites/Buildings/Racks), whose filter
        // row sits in a pt-6 laptop:pt-10 … pb-6 container. The List default
        // (py-6) made the Miners filter row start higher than the others.
        filtersClassName="pt-6 pb-6 laptop:pt-10"
        paddingLeft={paddingLeft}
        paddingRight={paddingLeft}
        overflowContainer={overflowContainer}
        stickyChromeClassName={overflowContainer === false ? PAGE_SCROLL_CHROME_WIDTH : undefined}
        applyColumnWidthsToCells
        total={totalMiners}
        totalUnfiltered={totalUnfilteredMiners}
        totalDisabled={0}
        itemName={
          inventoryItems
            ? { singular: "mining asset", plural: "mining assets" }
            : { singular: "miner", plural: "miners" }
        }
        itemRef={handleItemRef}
        initialActiveFilters={initialActiveFilters}
        onSelectionModeChange={setSelectionMode}
        isRowDisabled={(item) => (item.kind === "miner" ? isRowDisabled(item.row) : !canOpenModuleView(item.row))}
        isRowSelectable={(item) => selectionMode !== "all" || item.kind === "miner"}
        columnsExemptFromDisabledStyling={
          new Set([minerCols.name, minerCols.status, minerCols.issues, minerCols.firmware])
        }
        sortableColumns={sortableColumnsSet}
        currentSort={currentSort}
        onSort={onSort}
        getDefaultSortDirection={getDefaultSortDirection}
        onRowClick={(item, index) => {
          if (item.kind === "miner") onRowClick(item.row, index);
          else openModule(item.row);
        }}
        emptyStateRow={
          totalMiners === 0 || listItems.length === 0 ? (
            <NoFilterResultsEmptyState
              className="sticky left-0 !w-screen tablet:!w-[calc(100vw-theme(spacing.1)*16)] desktop:!w-[calc(100vw-theme(spacing.1)*50)]"
              hasActiveFilters={hasActiveFilters}
              onClearFilters={handleClearFilters}
            />
          ) : undefined
        }
      />

      {shouldRenderPagination ? (
        <ListPagination
          firstItemIndex={firstItemIndex}
          lastItemIndex={lastItemIndex}
          total={totalMiners}
          itemName={inventoryItems ? "mining assets" : "miners"}
          hasPreviousPage={hasPreviousPage}
          hasNextPage={hasNextPage}
          onPrevious={handlePrevPage}
          onNext={handleNextPage}
          className={clsx(
            "sticky left-0 pt-6",
            // Pin the controls to the viewport when the table scrolls with the page.
            overflowContainer === false && PAGE_SCROLL_CHROME_WIDTH,
            {
              "pb-24": selectionMode !== "none",
              "pb-6": selectionMode === "none",
            },
          )}
          testId="miners-pagination"
        />
      ) : null}
    </PoolAssignments>
  );
};

const MinerList = ({
  title,
  inventoryItems,
  inventoryMinerCount,
  minerIds = [],
  miners,
  errorsByDevice,
  errorsLoaded,
  getActiveBatches,
  batchStateVersion,
  listClassName,
  paddingLeft,
  overflowContainer,
  onAddMiners,
  totalMiners,
  totalUnfilteredMiners,
  totalDisabledMiners = 0,
  totalDisabledMinersFresh = true,
  itemRef,
  loading = false,
  pageSize = MINERS_PAGE_SIZE,
  currentPage = 0,
  hasPreviousPage = false,
  hasNextPage = false,
  onNextPage,
  onPrevPage,
  currentSort,
  onSort,
  availableModels = [],
  availableFirmwareVersions = [],
  availableGroups = [],
  availableRacks = [],
  availableSites = [],
  availableBuildings = [],
  availableContainers,
  availableTanks,
  availablePoolConfigurations,
  onExportCsv,
  exportCsvLoading = false,
  currentFilter,
  currentSortConfig,
  onRefetchMiners,
  onRefreshMinersComplete,
  onWorkerNameUpdated,
  onMergeMiners,
  onPairingCompleted,
}: MinerListProps) => {
  const navigate = useNavigate();
  const location = useLocation();
  const [searchParams] = useSearchParams();
  const username = useUsername();
  const directory = useHostedAccounts();
  const hostedRoot = !!directory?.accounts.some((account) => account.depth === 0 && can(account, 16n));
  const { preferences: columnPreferences, setPreferences: setColumnPreferences } =
    useMinerTableColumnPreferences(username);

  const [modalFlow, setModalFlow] = useState<MinerModalFlow>({ kind: "closed" });
  const canViewFirmwareHistory = useHasPermission("miner:firmware_update");
  const { assign: canAssignPoolConfiguration } = usePoolConfigurationPermissions();
  const [showManageColumnsModal, setShowManageColumnsModal] = useState(false);
  const [refreshingMinerIds, setRefreshingMinerIds] = useState<Set<string>>(() => new Set());

  const topRef = useRef<HTMLDivElement>(null);

  const scrollToTop = useCallback(() => {
    topRef.current?.scrollIntoView?.({ behavior: "smooth", block: "start" });
  }, []);

  const handleNextPage = useCallback(() => {
    scrollToTop();
    onNextPage?.();
  }, [scrollToTop, onNextPage]);

  const handlePrevPage = useCallback(() => {
    scrollToTop();
    onPrevPage?.();
  }, [scrollToTop, onPrevPage]);

  const handleMinerRefreshStateChange = useCallback((deviceIdentifier: string, isRefreshing: boolean) => {
    setRefreshingMinerIds((current) => {
      const next = new Set(current);
      if (isRefreshing) {
        next.add(deviceIdentifier);
      } else {
        next.delete(deviceIdentifier);
      }
      return next;
    });
  }, []);

  const deviceItems: DeviceListItem[] = useMemo(
    () =>
      minerIds
        .filter((id) => miners[id]) // skip if miner not yet loaded
        .map((id) => ({
          deviceIdentifier: id,
          miner: miners[id],
          errors: errorsByDevice[id] ?? [],
          activeBatches: getActiveBatches(id),
          isRefreshing: refreshingMinerIds.has(id),
        })),
    // getActiveBatches identity changes on every dispatch but batchStateVersion
    // is the canonical trigger — suppress the lint warning for the unstable callback.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [minerIds, miners, errorsByDevice, batchStateVersion, refreshingMinerIds],
  );

  const disabledMinerIdSet = useMemo(
    () => new Set(minerIds.filter((id) => miners[id]?.pairingStatus === PairingStatus.AUTHENTICATION_NEEDED)),
    [minerIds, miners],
  );
  const isRowDisabled = useCallback(
    (item: DeviceListItem) => disabledMinerIdSet.has(item.deviceIdentifier),
    [disabledMinerIdSet],
  );

  const initialActiveFilters = useMemo(
    () => combineInventoryFilters(parseUrlToActiveFilters(searchParams)),
    [searchParams],
  );

  // Refs for values that change frequently but are only read at call/render time.
  // Keeps callbacks and minerColConfig stable across polls.
  // These writes must happen synchronously during render: minerColConfig's cell
  // components read `*.current` during their own render, so a useEffect-based sync
  // would leave them one render behind (new `device.miner` row data paired with
  // stale `miners` map / stale callbacks) after each poll.
  const minersRef = useRef(miners);
  const onRefetchMinersRef = useRef(onRefetchMiners);
  const onRefreshMinersCompleteRef = useRef(onRefreshMinersComplete);
  const onWorkerNameUpdatedRef = useRef(onWorkerNameUpdated);
  const onMergeMinersRef = useRef(onMergeMiners);
  const onMinerRefreshStateChangeRef = useRef(handleMinerRefreshStateChange);
  // eslint-disable-next-line react-hooks/refs -- intentional render-time sync; see comment above
  minersRef.current = miners;
  // eslint-disable-next-line react-hooks/refs -- intentional render-time sync; see comment above
  onRefetchMinersRef.current = onRefetchMiners;
  // eslint-disable-next-line react-hooks/refs -- intentional render-time sync; see comment above
  onRefreshMinersCompleteRef.current = onRefreshMinersComplete;
  // eslint-disable-next-line react-hooks/refs -- intentional render-time sync; see comment above
  onWorkerNameUpdatedRef.current = onWorkerNameUpdated;
  // eslint-disable-next-line react-hooks/refs -- intentional render-time sync; see comment above
  onMergeMinersRef.current = onMergeMiners;
  // eslint-disable-next-line react-hooks/refs -- intentional render-time sync; see comment above
  onMinerRefreshStateChangeRef.current = handleMinerRefreshStateChange;

  const closeModalFlow = useCallback(() => {
    setModalFlow({ kind: "closed" });
  }, []);

  const handleOpenFirmwareHistory = useCallback((deviceIdentifier: string) => {
    const miner = minersRef.current[deviceIdentifier];
    if (miner) setModalFlow({ kind: "firmware-history", deviceIdentifier, minerName: miner.name });
  }, []);

  const handleOpenStatusFlow = useCallback(
    (deviceIdentifier: string) => {
      const miner = minersRef.current[deviceIdentifier];
      if (!miner) return;

      const needsAuthentication = miner.pairingStatus === PairingStatus.AUTHENTICATION_NEEDED;
      const needsMiningPool = miner.deviceStatus === DeviceStatus.NEEDS_MINING_POOL;

      if (needsAuthentication && !needsMiningPool) {
        setModalFlow({ kind: "authenticate-miners", deviceIdentifier });
        return;
      }

      setModalFlow({ kind: "status-modal", deviceIdentifier });
    },
    // minersRef is stable — read at call time, not memoization time
    [],
  );

  const openMinerView = useOpenMinerView();
  const handleRowClick = useCallback((item: DeviceListItem) => openMinerView(item.miner), [openMinerView]);
  const sortColumnFromUrl = useMemo(() => {
    const parsedSort = parseSortFromURL(searchParams);
    return parsedSort ? getColumnForSortField(parsedSort.field) : undefined;
  }, [searchParams]);
  const activeSortColumn = currentSort?.field ?? sortColumnFromUrl;

  const minerColConfig = useMemo(
    () =>
      // eslint-disable-next-line react-hooks/refs -- refs are read inside the config's render-time component callbacks (not here); keeps config stable across poll-driven miners/callback identity changes
      createMinerColConfig({
        onOpenStatusFlow: handleOpenStatusFlow,
        onOpenFirmwareHistory: canViewFirmwareHistory ? handleOpenFirmwareHistory : undefined,
        availableGroups,
        errorsLoaded,
        minersRef,
        onRefetchMinersRef,
        onRefreshMinersCompleteRef,
        onWorkerNameUpdatedRef,
        onMergeMinersRef,
        onMinerRefreshStateChangeRef,
      }),
    // Open callbacks are stable (read from minersRef) — only recreate for groups/errors/permissions changes
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [availableGroups, errorsLoaded, canViewFirmwareHistory],
  );
  const activeCols = useMemo(() => buildActiveMinerColumns(columnPreferences), [columnPreferences]);

  const hasActiveFilters = useMemo(() => FILTER_URL_PARAM_KEYS.some((key) => searchParams.has(key)), [searchParams]);
  useEffect(() => {
    if (!sortColumnFromUrl || activeCols.includes(sortColumnFromUrl)) {
      return;
    }

    const params = new URLSearchParams(searchParams);
    if (!params.has("sort") && !params.has("dir")) {
      return;
    }

    encodeSortToURL(params, undefined);
    navigate({ search: params.toString() ? `?${params.toString()}` : "" }, { replace: true });
  }, [activeCols, navigate, searchParams, sortColumnFromUrl]);

  const handleSearchQueryChange = useCallback(
    (query: string) => {
      const nextSearchParams = new URLSearchParams(searchParams);
      if (query) nextSearchParams.set(MINER_SEARCH_URL_PARAM, query);
      else nextSearchParams.delete(MINER_SEARCH_URL_PARAM);
      navigate({ search: nextSearchParams.toString() ? `?${nextSearchParams.toString()}` : "" }, { replace: true });
    },
    [navigate, searchParams],
  );

  const searchQuery = searchParams.get(MINER_SEARCH_URL_PARAM) ?? currentFilter?.searchQuery ?? "";
  const selectionFilterKey = useMemo(() => {
    const encodedFilters = encodeActiveFiltersToURL(separateInventoryFilters(initialActiveFilters));
    if (searchQuery.trim()) encodedFilters.set(MINER_SEARCH_URL_PARAM, searchQuery.trim());
    return encodedFilters.toString();
  }, [initialActiveFilters, searchQuery]);
  // The SitePicker scope lives in the store, not the URL, so it isn't in
  // selectionFilterKey. Fold the effective filter's site scope in too, so
  // switching the active site resets the selection — otherwise the bulk
  // bar would stay actionable on the prior site's miners after a scope
  // change (the row data is already protected by useFleet's request-id guard).
  const siteScopeKey = useMemo(
    () => `${(currentFilter?.siteIds ?? []).map(String).join(",")}|${currentFilter?.includeUnassigned ?? false}`,
    [currentFilter],
  );
  const filterScope = [selectionFilterKey, siteScopeKey, searchParams.getAll("container"), searchParams.getAll("tank")];
  const selectionScopeKey = JSON.stringify([...filterScope, currentPage]);
  const expansionScope = JSON.stringify([...filterScope, location.key]);

  const handleClearFilters = useCallback(() => {
    const nextSearchParams = new URLSearchParams(searchParams);
    FILTER_URL_PARAM_KEYS.forEach((key) => nextSearchParams.delete(key));
    nextSearchParams.delete(VIEW_URL_PARAM);

    const nextSearch = nextSearchParams.toString();
    navigate({ search: nextSearch ? `?${nextSearch}` : "" }, { replace: true });
  }, [navigate, searchParams]);

  // Zone options come from rack metadata client-side — no separate server fetch.
  // Each rack-type DeviceSet stores its zone on typeDetails.value.zone (oneof).
  const availableZones = useMemo(() => {
    const zones = new Set<string>();
    availableRacks.forEach((rack) => {
      if (rack.typeDetails.case === "rackInfo") {
        const zone = rack.typeDetails.value.zone.trim();
        if (zone) zones.add(zone);
      }
    });
    return Array.from(zones).sort();
  }, [availableRacks]);

  const statusFilter: DropdownFilterItem = useMemo(
    () => ({
      type: "dropdown",
      title: "Status",
      pluralTitle: "statuses",
      value: "status",
      options: [
        { id: deviceStatusFilterStates.hashing, label: "Hashing" },
        { id: deviceStatusFilterStates.needsAttention, label: "Needs Attention" },
        { id: deviceStatusFilterStates.offline, label: "Offline" },
        { id: deviceStatusFilterStates.sleeping, label: "Sleeping" },
      ],
      defaultOptionIds: [],
    }),
    [],
  );

  const issuesFilter: DropdownFilterItem = useMemo(
    () => ({
      type: "dropdown",
      title: "Issues",
      pluralTitle: "issues",
      value: "issues",
      options: [
        { id: componentIssues.controlBoard, label: "Control board issue" },
        { id: componentIssues.fans, label: "Fan issue" },
        { id: componentIssues.hashBoards, label: "Hash board issue" },
        { id: componentIssues.psu, label: "PSU issue" },
      ],
      defaultOptionIds: [],
    }),
    [],
  );

  const modelFilter: DropdownFilterItem = useMemo(
    () => ({
      type: "dropdown",
      title: "Model",
      pluralTitle: "models",
      value: "model",
      options: availableModels.map((model) => ({ id: model, label: model })),
      defaultOptionIds: [],
    }),
    [availableModels],
  );

  const groupsFilter: DropdownFilterItem = useMemo(
    () => ({
      type: "dropdown",
      title: "Groups",
      pluralTitle: "groups",
      value: "group",
      options: availableGroups.map((g) => ({ id: String(g.id), label: g.label })),
      defaultOptionIds: [],
    }),
    [availableGroups],
  );

  const sitesFilter: DropdownFilterItem = useMemo(
    () => ({
      type: "dropdown",
      title: "Sites",
      pluralTitle: "sites",
      value: "site",
      options: [...availableSites, UNASSIGNED_FILTER_OPTION],
      defaultOptionIds: [],
    }),
    [availableSites],
  );

  const buildingsFilter: DropdownFilterItem = useMemo(
    () => ({
      type: "dropdown",
      title: "Buildings",
      pluralTitle: "buildings",
      value: "building",
      options: combinedInventoryOptions(
        [...availableBuildings, RACK_WITHOUT_BUILDING_FILTER_OPTION],
        "container",
        availableContainers,
      ),
      defaultOptionIds: [],
    }),
    [availableBuildings, availableContainers],
  );

  const racksFilter: DropdownFilterItem = useMemo(
    () => ({
      type: "dropdown",
      title: "Racks",
      pluralTitle: "racks",
      value: "rack",
      options: combinedInventoryOptions(
        [...availableRacks.map((r) => ({ id: String(r.id), label: r.label })), UNASSIGNED_FILTER_OPTION],
        "tank",
        availableTanks,
      ),
      defaultOptionIds: [],
    }),
    [availableRacks, availableTanks],
  );

  const poolConfigurationFilter: DropdownFilterItem = useMemo(
    () => ({
      type: "dropdown",
      title: "Pool Config",
      pluralTitle: "pool configurations",
      value: URL_PARAMS.POOL_CONFIGURATION,
      options: availablePoolConfigurations ?? [],
      defaultOptionIds: [],
    }),
    [availablePoolConfigurations],
  );

  const firmwareFilter: DropdownFilterItem = useMemo(
    () => ({
      type: "dropdown",
      title: "Firmware",
      pluralTitle: "firmware versions",
      value: "firmware",
      options: availableFirmwareVersions.map((v) => ({ id: v, label: v })),
      defaultOptionIds: [],
    }),
    [availableFirmwareVersions],
  );

  const zonesFilter: DropdownFilterItem = useMemo(
    () => ({
      type: "dropdown",
      title: "Zones",
      pluralTitle: "zones",
      value: "zone",
      options: availableZones.map((z) => ({ id: z, label: z })),
      defaultOptionIds: [],
    }),
    [availableZones],
  );

  const buildNumericFilter = useCallback(
    (key: TelemetryFilterKey, value: string): NumericRangeFilterItem => ({
      type: "numericRange",
      title: TELEMETRY_FILTER_BOUNDS[key].label,
      value,
      bounds: TELEMETRY_FILTER_BOUNDS[key],
    }),
    [],
  );

  const hashrateFilter = useMemo(() => buildNumericFilter("hashrate", "hashrate"), [buildNumericFilter]);
  const efficiencyFilter = useMemo(() => buildNumericFilter("efficiency", "efficiency"), [buildNumericFilter]);
  const powerFilter = useMemo(() => buildNumericFilter("power", "power"), [buildNumericFilter]);
  const temperatureFilter = useMemo(() => buildNumericFilter("temperature", "temperature"), [buildNumericFilter]);

  const subnetFilter: TextareaListFilterItem = useMemo(
    () => ({
      type: "textareaList",
      title: "Subnet",
      value: "subnet",
      validate: validateSubnetLine,
      normalize: normalizeSubnetLine,
      placeholder: "255.255.255.0/24\n10.0.0.10-10.0.0.20\n10.0.0.42",
      noun: "subnet",
    }),
    [],
  );

  const filters = useMemo<FilterItem[]>(
    () => [
      {
        type: "nestedFilterDropdown",
        title: "Add Filter",
        value: "filters-meta",
        prefixIcon: <Plus width="w-3" />,
        // Logical groupings — health / identity / collections / telemetry / network.
        // showGroupDivider on the last row of each group draws a thick divider after it.
        children: [
          statusFilter,
          { ...issuesFilter, showGroupDivider: true },
          modelFilter,
          ...(availablePoolConfigurations ? [poolConfigurationFilter] : []),
          { ...firmwareFilter, showGroupDivider: true },
          sitesFilter,
          buildingsFilter,
          racksFilter,
          zonesFilter,
          { ...groupsFilter, showGroupDivider: true },
          hashrateFilter,
          temperatureFilter,
          efficiencyFilter,
          { ...powerFilter, showGroupDivider: true },
          subnetFilter,
        ],
      },
    ],
    [
      statusFilter,
      issuesFilter,
      modelFilter,
      groupsFilter,
      sitesFilter,
      buildingsFilter,
      racksFilter,
      firmwareFilter,
      availablePoolConfigurations,
      poolConfigurationFilter,
      zonesFilter,
      hashrateFilter,
      efficiencyFilter,
      powerFilter,
      temperatureFilter,
      subnetFilter,
    ],
  );

  const handleServerFilter = useCallback(
    async (combinedFilters: ActiveFilters) => {
      const filters = separateInventoryFilters(combinedFilters);
      const minerFilter = create(MinerListFilterSchema, {
        errorComponentTypes: [],
      });

      const statusFilters = filters.dropdownFilters.status;
      if (statusFilters !== undefined && statusFilters.length > 0) {
        // Only apply status filtering if specific statuses are selected
        statusFilters.forEach((filter) => {
          switch (filter) {
            case deviceStatusFilterStates.hashing:
              minerFilter.deviceStatus.push(DeviceStatus.ONLINE);
              break;
            case deviceStatusFilterStates.needsAttention:
              minerFilter.deviceStatus.push(DeviceStatus.ERROR);
              minerFilter.deviceStatus.push(DeviceStatus.NEEDS_MINING_POOL);
              minerFilter.deviceStatus.push(DeviceStatus.UPDATING);
              minerFilter.deviceStatus.push(DeviceStatus.REBOOT_REQUIRED);
              break;
            case deviceStatusFilterStates.offline:
              minerFilter.deviceStatus.push(DeviceStatus.OFFLINE);
              break;
            case deviceStatusFilterStates.sleeping:
              minerFilter.deviceStatus.push(DeviceStatus.INACTIVE);
              minerFilter.deviceStatus.push(DeviceStatus.MAINTENANCE);
              break;
          }
        });
      }
      // If statusFilters is undefined or empty, don't add any status filter (show all)

      const modelFilters = filters.dropdownFilters.model;
      if (modelFilters && modelFilters.length > 0) {
        minerFilter.models.push(...modelFilters);
      }
      const issueFilters = filters.dropdownFilters.issues;
      issueFilters?.forEach((issue) => {
        switch (issue) {
          case componentIssues.controlBoard:
            minerFilter.errorComponentTypes.push(ComponentType.CONTROL_BOARD);
            break;
          case componentIssues.fans:
            minerFilter.errorComponentTypes.push(ComponentType.FAN);
            break;
          case componentIssues.hashBoards:
            minerFilter.errorComponentTypes.push(ComponentType.HASH_BOARD);
            break;
          case componentIssues.psu:
            minerFilter.errorComponentTypes.push(ComponentType.PSU);
            break;
        }
      });

      const groupFilters = filters.dropdownFilters.group;
      if (groupFilters && groupFilters.length > 0) {
        groupFilters.forEach((id) => {
          minerFilter.groupIds.push(BigInt(id));
        });
      }

      const rackFilters = filters.dropdownFilters.rack;
      if (rackFilters && rackFilters.length > 0) {
        rackFilters.forEach((id) => {
          if (id === UNASSIGNED_URL_VALUE) {
            minerFilter.includeNoRack = true;
          } else {
            minerFilter.rackIds.push(BigInt(id));
          }
        });
      }

      const buildingFilters = filters.dropdownFilters.building;
      if (buildingFilters && buildingFilters.length > 0) {
        buildingFilters.forEach((id) => {
          if (id === UNASSIGNED_URL_VALUE) {
            minerFilter.includeNoBuilding = true;
          } else {
            minerFilter.buildingIds.push(BigInt(id));
          }
        });
      }

      // `?site=<id>` deep links live in ActiveFilters.dropdownFilters.site
      // — without this branch, any subsequent visible filter change (e.g.
      // applying a Model filter) rebuilds the proto without siteIds and
      // expands the results back to the whole fleet.
      const siteFilters = filters.dropdownFilters.site;
      if (siteFilters && siteFilters.length > 0) {
        siteFilters.forEach((id) => {
          if (id === UNASSIGNED_URL_VALUE) {
            minerFilter.includeUnassigned = true;
          } else {
            minerFilter.siteIds.push(BigInt(id));
          }
        });
      }

      const firmwareFilters = filters.dropdownFilters.firmware;
      if (firmwareFilters && firmwareFilters.length > 0) {
        minerFilter.firmwareVersions.push(...firmwareFilters);
      }

      const zoneFilters = filters.dropdownFilters.zone;
      if (zoneFilters && zoneFilters.length > 0) {
        minerFilter.zones.push(...zoneFilters);
      }

      // Numeric range filters — emit one entry per active bound, in display
      // units. minInclusive/maxInclusive default to true (matches the UI).
      Object.entries(filters.numericFilters).forEach(([key, value]) => {
        if (value.min === undefined && value.max === undefined) return;
        const protoField = protoFieldForTelemetryKey[key as TelemetryFilterKey];
        if (protoField === undefined) return;
        const range = create(NumericRangeFilterSchema, {
          field: protoField,
          minInclusive: true,
          maxInclusive: true,
        });
        if (value.min !== undefined) range.min = value.min;
        if (value.max !== undefined) range.max = value.max;
        minerFilter.numericRanges.push(range);
      });

      const subnetLines = filters.textareaListFilters.subnet;
      if (subnetLines && subnetLines.length > 0) {
        // Ranges travel natively on ip_ranges; CIDRs/IPs on ip_cidrs. The
        // server OR's the two together, so all subnet lines match as one set.
        subnetLines.forEach((line) => {
          const entry = classifySubnetLine(line);
          if (!entry) return;
          if (entry.kind === "range") {
            minerFilter.ipRanges.push(create(IpRangeSchema, { startIp: entry.startIp, endIp: entry.endIp }));
          } else {
            minerFilter.ipCidrs.push(entry.cidr);
          }
        });
      }

      // Navigate with URL params instead of calling parent callback.
      // Start fresh with filter params, then preserve existing sort + active
      // view so dirtying a view doesn't lose its identity.
      const params = encodeFilterToURL(minerFilter);
      for (const key of ["tank", "container", URL_PARAMS.POOL_CONFIGURATION]) {
        (filters.dropdownFilters[key] ?? []).forEach((id) => params.append(key, id));
      }
      const searchQuery = searchParams.get(MINER_SEARCH_URL_PARAM)?.trim();
      if (searchQuery) params.set(MINER_SEARCH_URL_PARAM, searchQuery);
      const sortParam = searchParams.get("sort");
      const dirParam = searchParams.get("dir");
      const viewParam = searchParams.get(VIEW_URL_PARAM);
      if (sortParam) params.set("sort", sortParam);
      if (dirParam) params.set("dir", dirParam);
      if (viewParam) params.set(VIEW_URL_PARAM, viewParam);
      navigate(`?${params.toString()}`, { replace: true });
    },
    [navigate, searchParams],
  );

  const handleOpenManageColumns = useCallback(() => {
    setShowManageColumnsModal(true);
  }, []);
  const handleCloseManageColumns = useCallback(() => {
    setShowManageColumnsModal(false);
  }, []);
  const handleSaveManageColumns = useCallback(
    (preferences: MinerTableColumnPreferences) => {
      const activeColumns = buildActiveMinerColumns(preferences);

      setColumnPreferences(preferences);

      if (activeSortColumn && !activeColumns.includes(activeSortColumn)) {
        const params = new URLSearchParams(searchParams);
        encodeSortToURL(params, undefined);
        navigate({ search: params.toString() ? `?${params.toString()}` : "" }, { replace: true });
      }

      setShowManageColumnsModal(false);
    },
    [activeSortColumn, navigate, searchParams, setColumnPreferences],
  );

  // Show null state when no miners are paired and not loading. Prefer the
  // unfiltered count (stable across filter switches; avoids flashing during
  // refetch); fall back to totalMiners so callers that don't pass the
  // unfiltered count still get the null state.
  const referenceMinerCount = totalUnfilteredMiners ?? totalMiners;
  const showNullState = !loading && referenceMinerCount === 0 && !hasActiveFilters;

  if (showNullState && onAddMiners) {
    return (
      <div className="h-full bg-surface-base">
        <div className="h-full p-6 tablet:p-10">
          <div className="flex h-full w-full items-center rounded-xl bg-landing-page p-6 tablet:p-20">
            <div className="flex flex-col gap-12">
              <div className="flex flex-col gap-4">
                <LogoAlt width="w-[48px]" />
                <Header
                  title="You haven't paired any miners"
                  titleSize="text-heading-300 tablet:text-display-200"
                  description="Add miners to your fleet to get started."
                />
              </div>
              <div>
                <Button variant="primary" onClick={onAddMiners}>
                  Get started
                </Button>
              </div>
            </div>
          </div>
        </div>
      </div>
    );
  }

  const firstItemIndex = currentPage * pageSize + 1;
  const lastItemIndex = currentPage * pageSize + (inventoryItems?.length ?? minerIds.length);
  const shouldRenderPagination =
    !loading &&
    totalMiners !== undefined &&
    totalMiners > 0 &&
    ((inventoryItems?.length ?? minerIds.length) > 0 || currentPage > 0);

  return (
    <>
      {/* Scroll anchor for pagination. When a title is present (standalone
          /miners) it renders an <h2> with the page's top padding; in the fleet
          shell there's no title, so it collapses to a zero-height anchor rather
          than an empty padded band above the filter row (which made the Miners
          tab sit lower than the other fleet tabs). */}
      <div
        ref={topRef}
        className={clsx(
          "sticky left-0 px-6 laptop:px-10",
          title && "pt-6 laptop:pt-10",
          overflowContainer === false && PAGE_SCROLL_CHROME_WIDTH,
        )}
      >
        {title ? <h2 className="text-heading-300">{title}</h2> : null}
      </div>

      {loading ? (
        <div className="flex justify-center py-20">
          <ProgressCircular indeterminate />
        </div>
      ) : (
        <ScopedMinerListBody
          inventoryItems={inventoryItems}
          inventoryMinerCount={inventoryMinerCount}
          selectionScopeKey={selectionScopeKey}
          expansionScope={expansionScope}
          activeCols={activeCols}
          deviceItems={deviceItems}
          minerColConfig={minerColConfig}
          filters={filters}
          handleServerFilter={handleServerFilter}
          initialActiveFilters={initialActiveFilters}
          searchQuery={searchQuery}
          onSearchQueryChange={handleSearchQueryChange}
          searchScopeKey={searchParams.get(VIEW_URL_PARAM) ?? ""}
          listClassName={listClassName}
          paddingLeft={paddingLeft}
          overflowContainer={overflowContainer}
          totalMiners={totalMiners}
          totalUnfilteredMiners={totalUnfilteredMiners}
          totalDisabledMiners={totalDisabledMiners}
          totalDisabledMinersFresh={totalDisabledMinersFresh}
          itemRef={itemRef}
          hasActiveFilters={hasActiveFilters}
          onAddMiners={onAddMiners}
          onExportCsv={onExportCsv}
          exportCsvLoading={exportCsvLoading}
          onOpenManageColumns={handleOpenManageColumns}
          handleClearFilters={handleClearFilters}
          isRowDisabled={isRowDisabled}
          currentFilter={currentFilter}
          currentSortConfig={currentSortConfig}
          currentSort={currentSort}
          onSort={onSort}
          firstItemIndex={firstItemIndex}
          lastItemIndex={lastItemIndex}
          shouldRenderPagination={shouldRenderPagination}
          hasPreviousPage={hasPreviousPage}
          hasNextPage={hasNextPage}
          handlePrevPage={handlePrevPage}
          handleNextPage={handleNextPage}
          onRowClick={handleRowClick}
          miners={miners}
          minerIds={minerIds}
          onRefetchMiners={onRefetchMiners}
          onWorkerNameUpdated={onWorkerNameUpdated}
        />
      )}

      {showManageColumnsModal ? (
        <ManageColumnsModal
          preferences={columnPreferences}
          showAssignedAccount={hostedRoot}
          onDismiss={handleCloseManageColumns}
          onSave={handleSaveManageColumns}
        />
      ) : null}

      {modalFlow.kind === "authenticate-miners" ? (
        <AuthenticateMiners
          open
          onClose={closeModalFlow}
          onRefetchMiners={onRefetchMiners}
          onPairingCompleted={onPairingCompleted}
        />
      ) : null}

      {modalFlow.kind === "pool-selection" && canAssignPoolConfiguration ? (
        <PoolSelectionPageWrapper
          open
          selectedMiners={[
            {
              deviceIdentifier: modalFlow.deviceIdentifier,
            },
          ]}
          selectionMode="subset"
          onDismiss={closeModalFlow}
        />
      ) : null}

      {modalFlow.kind === "status-modal" ? (
        <ProtoFleetStatusModal
          open
          onClose={closeModalFlow}
          deviceId={modalFlow.deviceIdentifier}
          miner={miners[modalFlow.deviceIdentifier]}
          onMergeMiners={onMergeMiners}
          onAuthenticateMiner={() =>
            setModalFlow({ kind: "authenticate-miners", deviceIdentifier: modalFlow.deviceIdentifier })
          }
          onAssignPoolConfiguration={
            canAssignPoolConfiguration
              ? () => setModalFlow({ kind: "pool-selection", deviceIdentifier: modalFlow.deviceIdentifier })
              : undefined
          }
        />
      ) : null}

      {modalFlow.kind === "firmware-history" && canViewFirmwareHistory ? (
        <MinerFirmwareHistoryModal
          key={modalFlow.deviceIdentifier}
          deviceIdentifier={modalFlow.deviceIdentifier}
          minerName={modalFlow.minerName}
          onClose={closeModalFlow}
        />
      ) : null}
    </>
  );
};

export default MinerList;
