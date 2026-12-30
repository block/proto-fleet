import { useCallback, useEffect, useMemo, useState } from "react";
import { useLocation, useNavigate, useSearchParams } from "react-router-dom";
import { create } from "@bufbuild/protobuf";
import { POLL_INTERVAL_MS } from "./constants";
import { useBuildings } from "@/protoFleet/api/buildings";
import type { FilterLabelSource } from "@/protoFleet/api/filterLabelSource";
import { miningFilterExcludesModules } from "@/protoFleet/api/fleetInventory";
import { FLEET_VISIBLE_PAIRING_STATUSES } from "@/protoFleet/api/fleetVisiblePairingFilter";
import {
  type SortConfig,
  SortConfigSchema,
  SortDirection,
  SortField,
} from "@/protoFleet/api/generated/common/v1/sort_pb";
import type { DeviceSet } from "@/protoFleet/api/generated/device_set/v1/device_set_pb";
import {
  type MinerListFilter,
  MinerListFilterSchema,
} from "@/protoFleet/api/generated/fleetmanagement/v1/fleetmanagement_pb";
import { buildKnownSiteIds } from "@/protoFleet/api/sites";
import useAuthNeededMiners from "@/protoFleet/api/useAuthNeededMiners";
import { useContainerFilterOptions } from "@/protoFleet/api/useContainerFilterOptions";
import { useDeviceErrors } from "@/protoFleet/api/useDeviceErrors";
import { useDeviceSets } from "@/protoFleet/api/useDeviceSets";
import useExportMinerListCsv from "@/protoFleet/api/useExportMinerListCsv";
import useFleet from "@/protoFleet/api/useFleet";
import { useTankFilterOptions } from "@/protoFleet/api/useTankFilterOptions";
import { useFleetOutletContext } from "@/protoFleet/features/fleetManagement/components/FleetLayout";
import MinerList from "@/protoFleet/features/fleetManagement/components/MinerList";
import { type MinerColumn } from "@/protoFleet/features/fleetManagement/components/MinerList/constants";
import { MINERS_PAGE_SIZE } from "@/protoFleet/features/fleetManagement/components/MinerList/constants";
import {
  getColumnForSortField,
  getSortField,
} from "@/protoFleet/features/fleetManagement/components/MinerList/sortConfig";
import { useBatchOperations } from "@/protoFleet/features/fleetManagement/hooks/useBatchOperations";
import { hasReachedExpectedStatus } from "@/protoFleet/features/fleetManagement/utils/batchStatusCheck";
import { parseFilterFromURL, URL_PARAMS } from "@/protoFleet/features/fleetManagement/utils/filterUrlParams";
import { inventoryAncestorsFromURL } from "@/protoFleet/features/fleetManagement/utils/inventoryFilterUrl";
import { encodeSortToURL, parseSortFromURL } from "@/protoFleet/features/fleetManagement/utils/sortUrlParams";
import Miners from "@/protoFleet/features/onboarding/components/Miners";
import { usePoolConfigurationFilterOptions } from "@/protoFleet/features/poolConfigurations/usePoolConfigurationFilterOptions";
import { useInventoryPermissions } from "@/protoFleet/hooks/useInventoryPermissions";
import { intersectSiteFilters, isMatchNoneSiteFilter, siteFilterFromActive } from "@/protoFleet/routing/siteFilter";
import { isPathScopable } from "@/protoFleet/routing/siteScope";
import { useActiveSite } from "@/protoFleet/routing/useActiveSite";
import { useHasPermission } from "@/protoFleet/store";
import Button, { variants } from "@/shared/components/Button";
import ErrorBoundary from "@/shared/components/ErrorBoundary";
import { SORT_ASC, SORT_DESC } from "@/shared/components/List/types";
import { useMountedCallback } from "@/shared/hooks/useMountedCallback";

// Default sort: Name ascending (alphabetical A-Z)
const DEFAULT_SORT_CONFIG: SortConfig = create(SortConfigSchema, {
  field: SortField.NAME,
  direction: SortDirection.ASC,
});

// The path prefix is the view scope, while `?site=` remains a list filter.
// Compose them as scope ∩ filter so `/fleet/miners?site=7` still means
// all-sites scope filtered to 7, and `/8/fleet/miners?site=7` is empty.
const applySiteScopeToMinerFilter = (
  urlFilter: MinerListFilter | undefined,
  scopeSiteIds: bigint[],
  scopeIncludeUnassigned: boolean,
): { filter: MinerListFilter | undefined; matchNone: boolean } => {
  const siteFilter = intersectSiteFilters(
    { siteIds: scopeSiteIds, includeUnassigned: scopeIncludeUnassigned },
    { siteIds: urlFilter?.siteIds ?? [], includeUnassigned: urlFilter?.includeUnassigned ?? false },
  );
  if (isMatchNoneSiteFilter(siteFilter)) {
    return { filter: undefined, matchNone: true };
  }
  const siteFilterIsEmpty = siteFilter.siteIds.length === 0 && !siteFilter.includeUnassigned;

  if (!urlFilter) {
    return { filter: siteFilterIsEmpty ? undefined : create(MinerListFilterSchema, siteFilter), matchNone: false };
  }

  return {
    filter: create(MinerListFilterSchema, {
      ...urlFilter,
      siteIds: siteFilter.siteIds,
      includeUnassigned: siteFilter.includeUnassigned,
    }),
    matchNone: false,
  };
};

const NO_DEVICE_IDS: string[] = [];

const Fleet = () => {
  const navigate = useNavigate();
  // ListDeviceSets (racks + groups) is rack:read-gated; skip those fetches
  // without it so the miner list opens cleanly (filters just degrade to empty).
  const canReadRacks = useHasPermission("rack:read");
  const canReadMinerSnapshots = useHasPermission("miner:read");
  const canReadDeviceErrors = useHasPermission("fleet:read");
  const canExportMiners = useHasPermission("miner:export_csv");
  const canPairMiners = useHasPermission("miner:pair");
  const { listGroups, listRacks } = useDeviceSets();
  const { listAllBuildings } = useBuildings();
  const [availableGroups, setAvailableGroups] = useState<DeviceSet[]>([]);
  const [availableRacks, setAvailableRacks] = useState<DeviceSet[]>([]);
  const {
    sites,
    siteCatalogAccessGranted,
    notifyPairingCompleted,
    notifyMinersChanged,
    minersChangedAt,
    publishViewFilterContext,
  } = useFleetOutletContext();
  const refreshAfterAction = useMountedCallback(notifyMinersChanged);
  // Validate scope against catalog *access* (authoritative now), not
  // sitesLoaded — a mid-session PermissionDenied clears `sites` to [] while
  // sitesLoaded stays true, which would otherwise strip a reachable scoped
  // route.
  const knownSiteIds = useMemo(
    () => (siteCatalogAccessGranted ? buildKnownSiteIds(sites) : undefined),
    [siteCatalogAccessGranted, sites],
  );
  const { activeSite } = useActiveSite({ knownSiteIds });
  const { canReadHere, siteDenied } = useInventoryPermissions(activeSite);
  const useInventory = canReadHere || siteDenied;
  const availablePoolConfigurations = usePoolConfigurationFilterOptions(useInventory);
  const { siteIds: activeSiteIds, includeUnassigned: activeIncludeUnassigned } = useMemo(
    () => siteFilterFromActive(activeSite),
    [activeSite],
  );
  const [availableBuildings, setAvailableBuildings] = useState<FilterLabelSource[]>([]);
  const readableAvailableBuildings = useMemo(
    () => (siteCatalogAccessGranted ? availableBuildings : []),
    [availableBuildings, siteCatalogAccessGranted],
  );

  useEffect(() => {
    if (!canReadRacks) return;
    listGroups({
      onSuccess: (deviceSets) => {
        setAvailableGroups(deviceSets);
      },
    });
    listRacks({
      onSuccess: (deviceSets) => {
        setAvailableRacks(deviceSets);
      },
    });
  }, [canReadRacks, listGroups, listRacks]);

  useEffect(() => {
    if (!siteCatalogAccessGranted) return;

    listAllBuildings({
      onSuccess: (buildings) => {
        setAvailableBuildings(
          buildings
            .filter((row) => row.building !== undefined)
            .map((row) => ({ id: row.building!.id.toString(), label: row.building!.name })),
        );
      },
    });
  }, [listAllBuildings, siteCatalogAccessGranted]);

  const { pathname } = useLocation();
  const insideFleetShell = isPathScopable(pathname);

  // Get filter and sort from URL - memoize to avoid recreating on every render
  const [searchParams] = useSearchParams();
  const inventoryAncestors = useMemo(() => inventoryAncestorsFromURL(searchParams), [searchParams]);
  const availableContainers = useContainerFilterOptions(useInventory);
  const availableTanks = useTankFilterOptions(useInventory);
  const urlFilter = useMemo(() => parseFilterFromURL(searchParams), [searchParams]);
  // currentFilter folds the SitePicker's active site into the URL filter so
  // every downstream query (list, count, auth-needed, CSV) is scoped.
  const currentScopedFilter = useMemo(
    () => applySiteScopeToMinerFilter(urlFilter, activeSiteIds, activeIncludeUnassigned),
    [urlFilter, activeSiteIds, activeIncludeUnassigned],
  );
  const currentFilter = currentScopedFilter.filter;
  const canUsePoolConfigurations = availablePoolConfigurations !== undefined;
  const unavailablePoolFilter = !canUsePoolConfigurations && searchParams.has(URL_PARAMS.POOL_CONFIGURATION);
  const siteScopeMatchesNoRows =
    siteDenied ||
    currentScopedFilter.matchNone ||
    (!useInventory && inventoryAncestors.length > 0) ||
    unavailablePoolFilter;
  const currentSortConfig = useMemo(() => {
    const sort = parseSortFromURL(searchParams) ?? DEFAULT_SORT_CONFIG;
    return !canUsePoolConfigurations && sort.field === SortField.POOL_CONFIGURATION ? DEFAULT_SORT_CONFIG : sort;
  }, [searchParams, canUsePoolConfigurations]);
  const hasPoolConfigurationQuery =
    canUsePoolConfigurations &&
    (searchParams.has(URL_PARAMS.POOL_CONFIGURATION) || currentSortConfig.field === SortField.POOL_CONFIGURATION);

  // Convert proto SortField to MinerColumn for UI component
  const currentSort = useMemo(() => {
    if (!currentSortConfig) return undefined;
    const column = getColumnForSortField(currentSortConfig.field);
    if (!column) return undefined;
    return {
      field: column,
      direction: currentSortConfig.direction === SortDirection.ASC ? SORT_ASC : SORT_DESC,
    } as const;
  }, [currentSortConfig]);

  // Count of miners requiring authentication. Refetched in the polling loop
  // below so the bulk-action gate releases promptly after a fleet-wide auth
  // resolves (otherwise the count is stale-positive until the next manual
  // refresh). `hasInitialLoadCompleted` is sticky across refetches, so it
  // alone can't tell us the count matches the current filter — combine with
  // `isLoading` to gate while any refetch is in flight.
  const {
    totalMiners: totalAuthNeededMiners,
    refetch: refetchAuthNeededMiners,
    hasInitialLoadCompleted: totalAuthNeededMinersInitialLoadCompleted,
    isLoading: totalAuthNeededMinersLoading,
  } = useAuthNeededMiners({
    pageSize: 1,
    filter: currentFilter,
    // ListMinerStateSnapshots requires the organization grant even for a site filter.
    enabled: canReadMinerSnapshots && !siteScopeMatchesNoRows && inventoryAncestors.length === 0,
  });
  const totalAuthNeededMinersFresh = totalAuthNeededMinersInitialLoadCompleted && !totalAuthNeededMinersLoading;
  const { exportCsv, isExportingCsv } = useExportMinerListCsv({
    filter: currentFilter,
    enabled: canExportMiners && !siteScopeMatchesNoRows && inventoryAncestors.length === 0,
  });

  // Fetch unfiltered total count for the "X of Y miners" header display.
  // "Unfiltered" here means "no chip / saved-view filter applied"; the
  // active-site path scope still applies so Y reflects the current site.
  // When a `?site=` list filter is also present, the denominator follows
  // the same scope ∩ filter rule as the visible rows.
  const siteScopedTotalFilter = useMemo(() => {
    const urlSiteFilter =
      urlFilter && ((urlFilter.siteIds.length ?? 0) > 0 || urlFilter.includeUnassigned)
        ? create(MinerListFilterSchema, {
            siteIds: urlFilter.siteIds,
            includeUnassigned: urlFilter.includeUnassigned,
          })
        : undefined;
    return applySiteScopeToMinerFilter(urlSiteFilter, activeSiteIds, activeIncludeUnassigned).filter;
  }, [urlFilter, activeSiteIds, activeIncludeUnassigned]);
  const { totalMiners: totalUnfilteredMiners, refreshCurrentPage: refreshUnfilteredCount } = useFleet({
    inventory: useInventory,
    pageSize: 1,
    filter: siteScopedTotalFilter,
    pairingStatuses: FLEET_VISIBLE_PAIRING_STATUSES,
    enabled: !siteScopeMatchesNoRows,
  });

  // Fetch all devices (both paired and unpaired) with a single API call
  const {
    inventoryItems,
    inventoryMinerCount,
    minerIds,
    miners,
    totalMiners,
    hasMore,
    hasInitialLoadCompleted,
    refetch,
    refreshCurrentPage,
    updateMinerWorkerName,
    mergeMiners,
    availableModels,
    availableFirmwareVersions,
    currentPage,
    hasPreviousPage,
    goToNextPage,
    goToPrevPage,
  } = useFleet({
    inventory: useInventory,
    ancestors: inventoryAncestors,
    poolConfigurationIds: canUsePoolConfigurations ? searchParams.getAll(URL_PARAMS.POOL_CONFIGURATION) : [],
    pageSize: MINERS_PAGE_SIZE,
    filter: currentFilter,
    sort: currentSortConfig,
    pairingStatuses: FLEET_VISIBLE_PAIRING_STATUSES,
    enabled: !siteScopeMatchesNoRows,
  });

  // Fetch errors for all loaded miners
  const {
    errorsByDevice,
    hasLoaded: errorsLoaded,
    refetch: refetchErrors,
  } = useDeviceErrors(canReadDeviceErrors ? minerIds : NO_DEVICE_IDS);

  // Batch operations (ephemeral UI state)
  const {
    completeBatchOperation,
    removeDevicesFromBatch,
    cleanupStaleBatches,
    getAllBatches,
    getActiveBatches,
    batchStateVersion,
  } = useBatchOperations();

  // Poll for miner and error updates to keep data fresh on the current page.
  // Both are needed: minerIds is stabilized (same-content → same reference),
  // so the useDeviceErrors effect won't re-fire from polling alone.
  useEffect(() => {
    if (!hasInitialLoadCompleted) return;
    const intervalId = setInterval(() => {
      refreshCurrentPage();
      refetchErrors();
      refetchAuthNeededMiners();
    }, POLL_INTERVAL_MS);
    return () => clearInterval(intervalId);
  }, [hasInitialLoadCompleted, refreshCurrentPage, refetchErrors, refetchAuthNeededMiners]);

  // Cleanup stale batch operations at the same interval as polling
  useEffect(() => {
    const interval = setInterval(() => {
      cleanupStaleBatches();
    }, POLL_INTERVAL_MS);
    return () => clearInterval(interval);
  }, [cleanupStaleBatches]);

  // Remove devices from batches once they've reached expected status.
  // Only checks visible devices (useFleet keeps one page in memory).
  // Off-page devices stay in the batch until they become visible or stale cleanup runs.
  useEffect(() => {
    for (const batch of getAllBatches()) {
      const transitionedIds = batch.deviceIdentifiers.filter((id) => {
        const miner = miners[id];
        return miner && hasReachedExpectedStatus(batch.action, miner.deviceStatus, batch.startedAt);
      });
      if (transitionedIds.length === 0) continue;

      if (transitionedIds.length === batch.deviceIdentifiers.length) {
        // All devices transitioned — complete the entire batch
        completeBatchOperation(batch.batchIdentifier);
      } else {
        // Only some devices transitioned — remove them, keep batch for the rest
        removeDevicesFromBatch(batch.batchIdentifier, transitionedIds);
      }
    }
  }, [miners, batchStateVersion, getAllBatches, completeBatchOperation, removeDevicesFromBatch]);

  // Chrome-level coordination: CompleteSetup lives in FleetLayout and pulses
  // these timestamps. We forward our pairing completion up, and refetch when
  // an in-banner flow (e.g. pool assignment) signals the miner list is stale.
  const availableSites = useMemo<FilterLabelSource[]>(
    () =>
      (sites ?? [])
        .filter((row) => row.site !== undefined)
        .map((row) => ({ id: row.site!.id.toString(), label: row.site!.name })),
    [sites],
  );

  // Push our DeviceSet metadata up to FleetLayout so the saved-view modal
  // (mounted in the top tab strip) can show human-readable labels for any
  // group/rack ids referenced by an active filter.
  useEffect(() => {
    publishViewFilterContext({
      availableGroups,
      availableRacks,
      availableBuildings: readableAvailableBuildings,
      availableSites,
      availableContainers,
      availableTanks,
      availablePoolConfigurations,
    });
  }, [
    publishViewFilterContext,
    availablePoolConfigurations,
    availableGroups,
    availableRacks,
    readableAvailableBuildings,
    availableSites,
    availableContainers,
    availableTanks,
  ]);

  const refetchAll = useCallback(() => {
    refetch();
    refetchErrors();
    refreshUnfilteredCount();
    refetchAuthNeededMiners();
  }, [refetch, refetchErrors, refreshUnfilteredCount, refetchAuthNeededMiners]);

  const refreshVisibleRows = useCallback(() => {
    refreshCurrentPage();
    refetchErrors();
    refetchAuthNeededMiners();
  }, [refreshCurrentPage, refetchErrors, refetchAuthNeededMiners]);

  useEffect(() => {
    if (minersChangedAt > 0) refetchAll();
  }, [minersChangedAt, refetchAll]);

  const [showAddMinersModal, setShowAddMinersModal] = useState(false);

  const handleAddMinersClose = () => {
    refetchAll();
    notifyPairingCompleted();
    setShowAddMinersModal(false);
  };

  const handleSort = useCallback(
    (column: MinerColumn, direction: "asc" | "desc") => {
      const sortField = getSortField(column);
      if (!sortField) return;

      const sortDirection = direction === SORT_ASC ? SortDirection.ASC : SortDirection.DESC;
      const newSortConfig = create(SortConfigSchema, { field: sortField, direction: sortDirection });

      // Update URL with new sort params (preserves existing filter params)
      const params = new URLSearchParams(searchParams);
      encodeSortToURL(params, newSortConfig);
      navigate(`?${params.toString()}`, { replace: true });
    },
    [searchParams, navigate],
  );

  return (
    <>
      {!useInventory && inventoryAncestors.length > 0 ? (
        <p className="px-6 pt-4 text-300 text-text-primary-70 laptop:px-10">
          Container and tank filters require access to container inventory.
        </p>
      ) : null}
      {useInventory && miningFilterExcludesModules(currentFilter, inventoryAncestors) ? (
        <p className="px-6 pt-4 text-300 text-text-primary-70 laptop:px-10">
          These filters apply to miners. Clear them to include modules.
        </p>
      ) : null}
      {unavailablePoolFilter ? (
        <div className="flex flex-col items-start gap-3 px-6 pt-4 laptop:px-10">
          <p role="alert" className="text-300 text-text-primary-70">
            You do not have access to the Pool Config filter in this view. Clear it to show results from other pools.
          </p>
          <Button
            text="Clear Pool Config filter and show results"
            variant={variants.secondary}
            onClick={() => {
              const params = new URLSearchParams(searchParams);
              params.delete(URL_PARAMS.POOL_CONFIGURATION);
              navigate(`?${params.toString()}`, { replace: true });
            }}
          />
        </div>
      ) : (
        <ErrorBoundary>
          <MinerList
            inventoryItems={siteScopeMatchesNoRows ? [] : inventoryItems}
            inventoryMinerCount={siteScopeMatchesNoRows ? 0 : inventoryMinerCount}
            title={insideFleetShell ? undefined : "Miners"}
            minerIds={siteScopeMatchesNoRows ? [] : minerIds}
            miners={siteScopeMatchesNoRows ? {} : miners}
            errorsByDevice={siteScopeMatchesNoRows || !canReadDeviceErrors ? {} : errorsByDevice}
            errorsLoaded={canReadDeviceErrors ? siteScopeMatchesNoRows || errorsLoaded : "unavailable"}
            getActiveBatches={getActiveBatches}
            batchStateVersion={batchStateVersion}
            totalMiners={siteScopeMatchesNoRows ? 0 : totalMiners}
            totalUnfilteredMiners={siteScopeMatchesNoRows ? 0 : totalUnfilteredMiners}
            totalDisabledMiners={siteScopeMatchesNoRows ? 0 : totalAuthNeededMiners}
            totalDisabledMinersFresh={siteScopeMatchesNoRows ? true : totalAuthNeededMinersFresh}
            paddingLeft={{
              phone: "24px",
              tablet: "24px",
              laptop: "40px",
              desktop: "40px",
            }}
            // Fleet shell owns the scroll: page scrolls, sticky header pins to it.
            overflowContainer={false}
            onAddMiners={canPairMiners ? () => setShowAddMinersModal(true) : undefined}
            loading={siteScopeMatchesNoRows ? false : !hasInitialLoadCompleted}
            pageSize={MINERS_PAGE_SIZE}
            currentPage={currentPage}
            hasPreviousPage={hasPreviousPage}
            hasNextPage={siteScopeMatchesNoRows ? false : hasMore}
            onNextPage={goToNextPage}
            onPrevPage={goToPrevPage}
            currentSort={currentSort}
            onSort={handleSort}
            availablePoolConfigurations={availablePoolConfigurations}
            availableModels={availableModels}
            availableFirmwareVersions={availableFirmwareVersions}
            availableGroups={availableGroups}
            availableRacks={availableRacks}
            availableSites={availableSites}
            availableBuildings={readableAvailableBuildings}
            availableContainers={useInventory ? availableContainers : undefined}
            availableTanks={useInventory ? availableTanks : undefined}
            currentFilter={currentFilter}
            currentSortConfig={currentSortConfig}
            onExportCsv={
              !canExportMiners || inventoryAncestors.length > 0 || hasPoolConfigurationQuery
                ? undefined
                : siteScopeMatchesNoRows
                  ? () => undefined
                  : exportCsv
            }
            exportCsvLoading={siteScopeMatchesNoRows ? false : isExportingCsv}
            onRefetchMiners={refreshAfterAction}
            onRefreshMinersComplete={refreshVisibleRows}
            onWorkerNameUpdated={updateMinerWorkerName}
            onMergeMiners={mergeMiners}
            onPairingCompleted={notifyPairingCompleted}
          />
        </ErrorBoundary>
      )}

      {showAddMinersModal ? (
        <Miners
          mode="pairing"
          onExit={handleAddMinersClose}
          onPairingCompleted={notifyPairingCompleted}
          onRefetchMiners={refetchAll}
        />
      ) : null}
    </>
  );
};

export default Fleet;
