import { useCallback, useEffect, useMemo, useState } from "react";
import { useNavigate } from "react-router-dom";
import { create } from "@bufbuild/protobuf";
import { useCardCarousel } from "./useCardCarousel";
import { useBuildings } from "@/protoFleet/api/buildings";
import { type BuildingWithCounts } from "@/protoFleet/api/generated/buildings/v1/buildings_pb";
import { type Container } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import { type DeviceSet } from "@/protoFleet/api/generated/device_set/v1/device_set_pb";
import { EntityKind, type InventoryItem } from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";
import { MinerListFilterSchema } from "@/protoFleet/api/generated/fleetmanagement/v1/fleetmanagement_pb";
import { DeviceStatus } from "@/protoFleet/api/generated/telemetry/v1/telemetry_pb";
import { useComponentErrors } from "@/protoFleet/api/useComponentErrors";
import { useContainers } from "@/protoFleet/api/useContainers";
import { useDeviceSets } from "@/protoFleet/api/useDeviceSets";
import { useInventoryRacks } from "@/protoFleet/api/useInventoryRacks";
import { POLL_INTERVAL_MS } from "@/protoFleet/constants/polling";
import BuildingCard from "@/protoFleet/features/buildings/components/BuildingCard";
import { tankPath } from "@/protoFleet/features/containers/buildTankOverview";
import ContainerCard from "@/protoFleet/features/containers/ContainerCard";
import TankInventoryCard from "@/protoFleet/features/containers/TankInventoryCard";
import { RackCard } from "@/protoFleet/features/fleetManagement/components/RackCard";
import { encodeFilterToURL } from "@/protoFleet/features/fleetManagement/utils/filterUrlParams";
import { mapRackToCardProps } from "@/protoFleet/features/fleetManagement/utils/rackCardMapper";
import FleetErrors from "@/protoFleet/features/kpis/components/FleetErrors";
import { type DeviceSetSiteFilter, useDeviceSetListState } from "@/protoFleet/hooks/useDeviceSetListState";
import { scopedPath } from "@/protoFleet/routing/siteScope";
import { useHasPermission, useTemperatureUnit } from "@/protoFleet/store";
import { type ActiveSite } from "@/protoFleet/store/types/activeSite";
import { Alert, ChevronDown } from "@/shared/assets/icons";
import Button, { sizes, variants } from "@/shared/components/Button";
import Callout from "@/shared/components/Callout";
import DurationSelector from "@/shared/components/DurationSelector";
import SkeletonBar from "@/shared/components/SkeletonBar";

// Tab labels double as the selector values (the DurationSelector renders the
// value as the button text).
type TabKey = "Buildings" | "Racks" | "Components";
const TABS: readonly TabKey[] = ["Buildings", "Racks", "Components"];

// Statuses that count as "needs attention" — the Components "View all" links
// to the miner list filtered to these, mirroring the SiteCard badge.
const NEEDS_ATTENTION_STATUSES = [
  DeviceStatus.ERROR,
  DeviceStatus.NEEDS_MINING_POOL,
  DeviceStatus.UPDATING,
  DeviceStatus.REBOOT_REQUIRED,
];

// One page of racks is plenty for the gallery; the operator drills into
// /fleet/racks for the full, paginated view.
const RACKS_PAGE_SIZE = 24;

// Filter that resolves to "match nothing" so useDeviceSetListState skips the
// network call entirely while the Racks tab is inactive.
const MATCH_NONE: DeviceSetSiteFilter = { siteIds: [], includeUnassigned: false, matchNone: true };

interface SiteResourcePanelProps {
  siteId: bigint;
  activeSite: ActiveSite;
}

// The bottom half of the Fleet health module: a button selector switching
// between the site's Buildings, Racks, and Components. Buildings/Racks render
// as a horizontal card gallery that overflows the card and slides via the
// chevrons in the toolbar; Components renders the FleetErrors breakdown.
const SiteResourcePanel = ({ siteId, activeSite }: SiteResourcePanelProps) => {
  const [tab, setTab] = useState<TabKey>("Buildings");
  const navigate = useNavigate();
  const temperatureUnit = useTemperatureUnit();

  // Buildings — fetched only while the Buildings tab is active.
  const { listBuildingsBySite } = useBuildings();
  const [buildings, setBuildings] = useState<BuildingWithCounts[] | undefined>(undefined);
  const [buildingsError, setBuildingsError] = useState<string | null>(null);
  const fetchBuildings = useCallback(
    (signal?: AbortSignal) =>
      listBuildingsBySite({
        siteId,
        signal,
        onSuccess: (rows) => {
          setBuildings(rows);
          setBuildingsError(null);
        },
        // Record the error but keep any last-good rows, and don't collapse to
        // an empty "no buildings" state — distinguish a fetch failure from a
        // genuinely empty site so the gallery can offer a retry.
        onError: (msg) => setBuildingsError(msg),
      }),
    [siteId, listBuildingsBySite],
  );
  useEffect(() => {
    if (tab !== "Buildings" || siteId === 0n) return;
    const controller = new AbortController();
    void fetchBuildings(controller.signal);
    return () => controller.abort();
  }, [tab, siteId, fetchBuildings]);

  // CT1 containers sit beside buildings, as on the site detail page.
  const containersEnabled = tab === "Buildings" && siteId !== 0n;
  const {
    containers: polledContainers,
    loading: containersLoading,
    error: containersError,
    refetch: refetchContainers,
  } = useContainers([siteId], false, containersEnabled);
  // A failed poll returns no containers. Keep the last list loaded for this
  // site so the cards and carousel position stay put while the error notice
  // offers a retry.
  const [loadedContainers, setLoadedContainers] = useState<{ siteId: bigint; containers: Container[] }>();
  if (
    containersEnabled &&
    !containersLoading &&
    !containersError &&
    loadedContainers?.containers !== polledContainers
  ) {
    setLoadedContainers({ siteId, containers: polledContainers });
  }
  const containers =
    containersError && loadedContainers?.siteId === siteId ? loadedContainers.containers : polledContainers;
  const facilities = useMemo(() => {
    if (buildings === undefined || containersLoading) return undefined;
    const buildingCards = buildings.map((building) => ({
      key: `building:${building.building?.id ?? 0n}`,
      label: building.building?.name ?? "",
      content: <BuildingCard building={building} showMetrics={false} />,
    }));
    const containerCards = containers.map((container) => ({
      key: `container:${container.deviceIdentifier}`,
      label: container.name,
      content: <ContainerCard container={container} onUnpaired={refetchContainers} />,
    }));
    return [...buildingCards, ...containerCards].sort((a, b) => a.label.localeCompare(b.label));
  }, [buildings, containers, containersLoading, refetchContainers]);

  // Racks — gated via the site filter: an inactive tab resolves to matchNone,
  // which short-circuits the fetch inside useDeviceSetListState. Like the Fleet
  // Racks page, readers with the inventory permissions get the equipment-group
  // inventory, which also holds CT1 tanks.
  const racksActive = tab === "Racks";
  const canReadSiteCatalog = useHasPermission("site:read");
  const canReadInventoryFleet = useHasPermission("fleet:read");
  const canReadInventoryMiners = useHasPermission("miner:read");
  const useInventory = canReadSiteCatalog && canReadInventoryFleet && canReadInventoryMiners;
  const inventory = useInventoryRacks(useInventory && racksActive);
  const { listRacks } = useDeviceSets();
  const getSiteFilter = useCallback<() => DeviceSetSiteFilter>(
    () => (racksActive ? { siteIds: [siteId], includeUnassigned: false } : MATCH_NONE),
    [racksActive, siteId],
  );
  const {
    deviceSets: racks,
    statsMap,
    isLoading: racksFetching,
    error: racksError,
    resetAndFetch: refetchRacks,
  } = useDeviceSetListState(
    useInventory ? inventory.listRacks : listRacks,
    RACKS_PAGE_SIZE,
    undefined,
    undefined,
    undefined,
    getSiteFilter,
    undefined,
    undefined,
    undefined,
    undefined,
    undefined,
    !useInventory,
  );
  const rackEntries: (InventoryItem | DeviceSet)[] = useInventory ? inventory.items : racks;
  const rackStats = useInventory ? inventory.statsMap : statsMap;

  // useDeviceSetListState keeps its matchNone "completed/empty" state for the
  // first render after we switch to Racks (its refetch fires in an effect), so
  // gate on the real fetch having actually started — otherwise a site that has
  // racks briefly flashes "No racks in this site yet." `racksFetchStarted`
  // flips true once the hook reports loading and resets when we leave the tab.
  const [racksFetchStarted, setRacksFetchStarted] = useState(false);
  if (!racksActive && racksFetchStarted) setRacksFetchStarted(false);
  else if (racksActive && racksFetching && !racksFetchStarted) setRacksFetchStarted(true);
  // Loading while the real fetch is running, or while the list is empty and the
  // real fetch hasn't started yet (the stale matchNone frame). An empty list
  // only reads as "no racks" once a real fetch has actually started.
  const racksLoading = racksActive && (racksFetching || (rackEntries.length === 0 && !racksFetchStarted));

  // Component errors — fetched only while the Components tab is active.
  const {
    controlBoardErrors,
    fanErrors,
    hashboardErrors,
    psuErrors,
    hasLoaded: componentsLoaded,
    error: componentsError,
    refetch: refetchComponents,
  } = useComponentErrors({
    siteIds: [siteId],
    includeUnassigned: false,
    enabled: tab === "Components",
    pollIntervalMs: POLL_INTERVAL_MS,
  });

  // Re-key the carousel whenever the visible row changes so it re-measures and
  // resets to the start.
  const galleryKey =
    tab === "Buildings"
      ? `buildings:${facilities?.length ?? "loading"}`
      : `racks:${rackEntries.length}:${racksLoading}`;
  const carousel = useCardCarousel(galleryKey);

  // "View all" target per tab — the fleet page for buildings/racks, and the
  // needs-attention-filtered miner list for components. All scoped to the site.
  const viewAllHref = useMemo(() => {
    if (tab === "Buildings") return scopedPath("/fleet/buildings", activeSite);
    if (tab === "Racks") return scopedPath("/fleet/racks", activeSite);
    const params = encodeFilterToURL(create(MinerListFilterSchema, { deviceStatus: NEEDS_ATTENTION_STATUSES }));
    return scopedPath(`/fleet/miners?${params.toString()}`, activeSite);
  }, [tab, activeSite]);

  const renderGallery = () => {
    if (tab === "Buildings") {
      if (buildings === undefined && buildingsError) {
        return <GalleryError label="Couldn't load buildings." onRetry={() => fetchBuildings()} />;
      }
      if (facilities === undefined) return <GallerySkeleton itemClassName="h-44 w-[300px]" />;
      // The containers error notice above the gallery stands in for the empty
      // state, so a failed first load never reads as an empty site.
      if (facilities.length === 0)
        return containersError ? null : <GalleryEmpty label="No buildings in this site yet." />;
      return facilities.map((facility) => (
        <div key={facility.key} className="w-[300px] shrink-0">
          {facility.content}
        </div>
      ));
    }
    // Racks. Error takes precedence over the (error-induced) loading state so a
    // failed fetch surfaces a retry instead of a permanent skeleton.
    if (racksError && rackEntries.length === 0)
      return <GalleryError label="Couldn't load racks." onRetry={refetchRacks} />;
    if (racksLoading) return <GallerySkeleton itemClassName="h-44 w-[300px]" />;
    if (rackEntries.length === 0) return <GalleryEmpty label="No racks in this site yet." />;
    return rackEntries.map((entry) => {
      if ("ref" in entry && entry.ref?.kind === EntityKind.TANK) {
        const tankId = entry.ref.id;
        const { deviceIdentifier } = entry;
        return (
          <div key={`tank:${tankId}`} className="w-[300px] shrink-0">
            <TankInventoryCard
              item={entry}
              onClick={() => {
                // A tank whose controller identifier is missing has no route.
                if (deviceIdentifier) navigate(tankPath(deviceIdentifier, tankId.toString()));
              }}
            />
          </div>
        );
      }
      const rack = "details" in entry ? (entry.details.case === "rack" ? entry.details.value : undefined) : entry;
      if (!rack) return null;
      return (
        <div key={rack.id.toString()} className="w-[300px] shrink-0">
          <RackCard
            label={rack.label}
            {...mapRackToCardProps(rack, rackStats.get(rack.id), temperatureUnit)}
            showMetrics={false}
            onClick={() => navigate(`/racks/${rack.id}`)}
          />
        </div>
      );
    });
  };

  return (
    <div className="mt-10">
      {/* Full-width divider between the health summary and this panel. */}
      <div className="-mx-10 mb-6 h-px bg-border-5 phone:-mx-6" />

      <div className="flex items-center justify-between gap-4">
        <DurationSelector ariaLabel="Site resources" duration={tab} durations={TABS} onSelect={setTab} />
        <div className="flex items-center gap-2">
          {tab !== "Components" && carousel.hasOverflow ? (
            <div className="flex items-center gap-1">
              <Button
                variant={variants.secondary}
                size={sizes.compact}
                ariaLabel="Previous"
                disabled={!carousel.canPrev}
                onClick={carousel.prev}
                prefixIcon={<ChevronDown className="rotate-90" />}
                testId="site-resource-prev"
              />
              <Button
                variant={variants.secondary}
                size={sizes.compact}
                ariaLabel="Next"
                disabled={!carousel.canNext}
                onClick={carousel.next}
                prefixIcon={<ChevronDown className="-rotate-90" />}
                testId="site-resource-next"
              />
            </div>
          ) : null}
          <Button
            to={viewAllHref}
            variant={variants.secondary}
            size={sizes.compact}
            text="View all"
            testId="site-resource-view-all"
          />
        </div>
      </div>

      {tab === "Buildings" && containersError ? (
        <Callout
          className="mt-6"
          intent="danger"
          prefixIcon={<Alert />}
          title="Couldn't load containers"
          subtitle={containersError}
          buttonText="Retry"
          buttonOnClick={refetchContainers}
          testId="site-resource-containers-error"
        />
      ) : null}

      <div className="mt-6">
        {tab === "Components" ? (
          // Surface a first-load failure (counts stay undefined → permanent
          // skeletons) with a retry instead of the FleetErrors grid.
          componentsError && !componentsLoaded ? (
            <GalleryError label="Couldn't load component errors." onRetry={refetchComponents} />
          ) : (
            <FleetErrors
              controlBoardErrors={controlBoardErrors}
              fanErrors={fanErrors}
              hashboardErrors={hashboardErrors}
              psuErrors={psuErrors}
              activeSite={activeSite}
            />
          )
        ) : (
          // Outer clip breaks out to the card's edges so cards stay visible
          // through the padding as they slide (cut off only at the card edge).
          // The measured viewport stays at content width (mx = card padding),
          // so the slide clamps with the last card flush to the content edge —
          // not the card edge — leaving the gutter clear at the end.
          <div className="-mx-10 -my-4 overflow-hidden py-4 phone:-mx-6" data-testid="site-resource-gallery">
            <div ref={carousel.viewportRef} className="mx-10 phone:mx-6">
              <div
                ref={carousel.trackRef}
                className="flex items-stretch gap-4 transition-transform duration-300 ease-out"
                style={{ transform: `translateX(-${carousel.translatePx}px)` }}
              >
                {renderGallery()}
              </div>
            </div>
          </div>
        )}
      </div>
    </div>
  );
};

const GallerySkeleton = ({ itemClassName }: { itemClassName: string }) => (
  <>
    {Array.from({ length: 4 }).map((_, i) => (
      <SkeletonBar key={i} className={`shrink-0 rounded-xl ${itemClassName}`} />
    ))}
  </>
);

const GalleryEmpty = ({ label }: { label: string }) => (
  <div className="w-full rounded-xl border border-dashed border-border-5 p-6 text-center text-300 text-text-primary-70">
    {label}
  </div>
);

const GalleryError = ({ label, onRetry }: { label: string; onRetry: () => void }) => (
  <div
    className="flex w-full flex-col items-center gap-3 rounded-xl border border-dashed border-border-5 p-6 text-center"
    data-testid="site-resource-error"
  >
    <span className="text-300 text-text-primary-70">{label}</span>
    <Button variant={variants.secondary} size={sizes.compact} text="Retry" onClick={onRetry} />
  </div>
);

export default SiteResourcePanel;
