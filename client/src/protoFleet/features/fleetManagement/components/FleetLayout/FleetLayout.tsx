import { type ReactNode, useCallback, useEffect, useMemo, useState } from "react";
import { Outlet, useLocation, useNavigate } from "react-router-dom";
import clsx from "clsx";

import { type FleetOutletContext } from "./outletContext";
import { buildKnownSiteIds } from "@/protoFleet/api/sites";
import { useSitesContext, useSitesPolling } from "@/protoFleet/api/SitesContext";
import useSiteMapCsv from "@/protoFleet/api/useSiteMapCsv";
import { PAGE_SCROLL_CHROME_WIDTH } from "@/protoFleet/constants/layout";
import { useFleetCreateFlow } from "@/protoFleet/features/fleetManagement/components/FleetCreateFlow/context";
import FleetCreateFlowProvider from "@/protoFleet/features/fleetManagement/components/FleetCreateFlow/FleetCreateFlowProvider";
import FleetViewTabs from "@/protoFleet/features/fleetManagement/components/FleetViewTabs";
import SiteMapCsvImportModal from "@/protoFleet/features/fleetManagement/components/SiteMapCsvImportModal";
import { findActiveView, type FleetTabId } from "@/protoFleet/features/fleetManagement/views/savedViews";
import useFleetViews from "@/protoFleet/features/fleetManagement/views/useFleetViews";
import { type FilterSummaryContext } from "@/protoFleet/features/fleetManagement/views/viewSummary";
import CompleteSetup from "@/protoFleet/features/onboarding/components/CompleteSetup/CompleteSetup";
import { useInventoryPermissions } from "@/protoFleet/hooks/useInventoryPermissions";
import { activeSiteFromScopablePath, scopedPath, unscopedScopablePath } from "@/protoFleet/routing/siteScope";
import { useActiveSite } from "@/protoFleet/routing/useActiveSite";
import { useHasPermission, useUsername } from "@/protoFleet/store";
import Button, { sizes, variants } from "@/shared/components/Button";
import ResponsiveActionGroup, { type ResponsiveActionButton } from "@/shared/components/ResponsiveActionGroup";
import TabStrip, { TabStripItem } from "@/shared/components/Tab/TabStrip";
import { useReactiveLocalStorage } from "@/shared/hooks/useReactiveLocalStorage";

const ROUTE_TAB_ORDER: FleetTabId[] = ["sites", "buildings", "racks", "miners", "infrastructure"];
const LAST_TAB_KEY = "fleet:lastActiveTab";

const tabLabel: Record<FleetTabId, string> = {
  miners: "Miners",
  racks: "Racks",
  buildings: "Buildings",
  sites: "Sites",
  infrastructure: "Infrastructure",
};

// Recognize all tab ids regardless of flag so a persisted `lastTab` from a
// flag-on session isn't discarded as garbage when the flag flips.
const ALL_TAB_IDS = new Set<FleetTabId>(["sites", "buildings", "racks", "miners", "infrastructure"]);
const isFleetTabId = (s: string): s is FleetTabId => ALL_TAB_IDS.has(s as FleetTabId);

const FleetImportRefreshBoundary = ({
  children,
  importModalOpen,
  onDismissImportModal,
  notifyMinersChanged,
}: {
  children: ReactNode;
  importModalOpen: boolean;
  onDismissImportModal: () => void;
  notifyMinersChanged: () => void;
}) => {
  const createFlow = useFleetCreateFlow();
  const onImported = useCallback(() => {
    createFlow?.refreshEntities();
    notifyMinersChanged();
  }, [createFlow, notifyMinersChanged]);

  return (
    <>
      {children}
      {importModalOpen ? <SiteMapCsvImportModal open onDismiss={onDismissImportModal} onImported={onImported} /> : null}
    </>
  );
};

const tabFromPath = (pathname: string): FleetTabId | undefined => {
  const m = unscopedScopablePath(pathname).match(/^\/fleet\/([^/]+)/);
  if (!m) return undefined;
  return isFleetTabId(m[1]) ? m[1] : undefined;
};

const FleetLayout = () => {
  const navigate = useNavigate();
  const location = useLocation();
  const username = useUsername();
  const viewsState = useFleetViews(username);
  const [lastTab, setLastTab] = useReactiveLocalStorage<FleetTabId | undefined>(LAST_TAB_KEY, undefined);

  // ListSites and ListBuildings both sit behind PermSiteRead server-side.
  // Reading from the catalog (instead of inferring from a failed RPC) keeps
  // transient transport errors out of the access-blocked branch.
  const canReadSites = useHasPermission("site:read");
  // CompleteSetup calls ListMinerStateSnapshots (gated on PermMinerRead) via
  // useAuthNeededMiners + usePoolNeededCount before deciding whether to show.
  // Skip the banner entirely for roles without miner:read so they don't get
  // permission-denied toasts just by opening a non-miner Fleet tab.
  const canReadMiners = useHasPermission("miner:read");
  const canReadRacks = useHasPermission("rack:read");
  const canReadFleet = useHasPermission("fleet:read");
  const canExportMinerCsv = useHasPermission("miner:export_csv");
  const canManageSites = useHasPermission("site:manage");
  const canManageRacks = useHasPermission("rack:manage");
  const { exportSiteMapCsv, isExportingSiteMapCsv } = useSiteMapCsv();
  const [showSiteMapImportModal, setShowSiteMapImportModal] = useState(false);

  // The site catalog (fetch + poll + last-good/permission-denied tracking) is
  // owned by the shell-level SitesProvider and shared with PageHeader and the
  // other routed pages, so FleetLayout just reads it and re-exposes it to its
  // tab children through the outlet context below.
  const { sites, sitesError, sitesLoaded, sitesPermissionDenied, siteCatalogAccessGranted, refetchSites } =
    useSitesContext();
  // Fleet tabs render live site tables/cards, so keep the shared catalog on the
  // 15s poll while any Fleet route is mounted. Header-only routes don't opt in,
  // so the catalog stays a one-shot fetch there.
  useSitesPolling();

  const knownSiteIds = useMemo(() => buildKnownSiteIds(sites), [sites]);
  // Key scope validation off catalog *access* (authoritative now), not
  // sitesLoaded (ever-loaded, stays true). Otherwise a mid-session
  // PermissionDenied clears `sites` to [] while sitesLoaded stays true,
  // yielding an empty-but-authoritative set that would strip a scoped
  // `/:site/fleet/...` route instead of preserving it while the org catalog
  // is denied.
  const validatedKnownSiteIds = siteCatalogAccessGranted ? knownSiteIds : undefined;
  const { activeSite } = useActiveSite({ knownSiteIds: validatedKnownSiteIds });
  // A stale "single site" selection pointing at a deleted site must keep the
  // tab visible so the operator can still create a new site.
  const sitesTabHidden = activeSite.kind === "site" && (validatedKnownSiteIds?.has(activeSite.id) ?? false);

  const currentTab = tabFromPath(location.pathname);
  const activeSavedViewId = useMemo(
    () => findActiveView(new URLSearchParams(location.search), viewsState.record, currentTab)?.id,
    [location.search, viewsState.record, currentTab],
  );
  const unscopedPath = useMemo(() => unscopedScopablePath(location.pathname), [location.pathname]);
  const onBareFleet = unscopedPath === "/fleet" || unscopedPath === "/fleet/";
  const rawPathScope = useMemo(() => activeSiteFromScopablePath(location.pathname), [location.pathname]);
  const pathScope = useMemo(() => rawPathScope ?? activeSite, [rawPathScope, activeSite]);

  const sitesAccessBlocked = !canReadSites || sitesPermissionDenied;
  const canReadRacksTab = canReadRacks;
  // The legacy miner list uses organization reads. ListInventory can also
  // serve a user with all three inventory reads at the same site.
  const { canReadHere, siteDenied } = useInventoryPermissions(activeSite);
  const canReadMinersTab = canReadHere || (!siteDenied && canReadMiners && canReadFleet);
  const canReadInfrastructureTab = !sitesAccessBlocked;

  // Permission source of truth for Fleet tabs.
  const availableTabs = useMemo(
    () =>
      ROUTE_TAB_ORDER.filter((t) => {
        if (t === "sites" && (sitesTabHidden || sitesAccessBlocked)) return false;
        if (t === "buildings" && sitesAccessBlocked) return false;
        if (t === "racks" && !canReadRacksTab) return false;
        if (t === "miners" && !canReadMinersTab) return false;
        if (t === "infrastructure" && !canReadInfrastructureTab) return false;
        return true;
      }),
    [sitesTabHidden, sitesAccessBlocked, canReadRacksTab, canReadMinersTab, canReadInfrastructureTab],
  );

  // Fallbacks must come from availableTabs so roles don't get redirected into
  // tabs whose required RPCs they cannot call. Racks stays reachable without
  // site catalog access; its site/building metadata degrades separately.
  const fallbackTab = availableTabs[0];
  const usableLastTab = lastTab && availableTabs.includes(lastTab) ? lastTab : undefined;
  const targetTab = usableLastTab ?? fallbackTab;
  const currentTabAllowed = currentTab === undefined || availableTabs.includes(currentTab);

  // Defer redirect until the initial sites load resolves so a stale
  // single-site picker selection doesn't briefly hide the Sites tab before
  // useActiveSite's known-id validation can reset it.
  useEffect(() => {
    if (sites === undefined) return;

    if (
      rawPathScope?.kind === "site" &&
      validatedKnownSiteIds !== undefined &&
      !validatedKnownSiteIds.has(rawPathScope.id)
    ) {
      navigate(scopedPath(`${unscopedPath}${location.search}${location.hash}`, { kind: "all" }), {
        replace: true,
      });
      return;
    }

    // Special shortcut: a pinned single-site picker on /fleet/sites lands on
    // that site's management detail page so legacy "Manage sites" entry
    // points stay useful.
    if (currentTab === "sites" && sitesTabHidden && activeSite.kind === "site") {
      navigate(`/sites/${activeSite.id}`, { replace: true });
      return;
    }

    const currentTabHidden = currentTab !== undefined && !availableTabs.includes(currentTab);
    if ((onBareFleet || currentTabHidden) && targetTab) {
      navigate(scopedPath(`/fleet/${targetTab}`, pathScope), { replace: true });
    }
  }, [
    sites,
    location.search,
    location.hash,
    currentTab,
    unscopedPath,
    onBareFleet,
    sitesTabHidden,
    activeSite,
    pathScope,
    rawPathScope,
    validatedKnownSiteIds,
    availableTabs,
    targetTab,
    navigate,
  ]);

  useEffect(() => {
    if (currentTab && availableTabs.includes(currentTab) && currentTab !== lastTab) {
      setLastTab(currentTab);
    }
  }, [availableTabs, currentTab, lastTab, setLastTab]);

  const onSelect = useCallback(
    (id: string) => {
      if (isFleetTabId(id)) navigate(scopedPath(`/fleet/${id}`, pathScope));
    },
    [navigate, pathScope],
  );

  const [viewFilterContext, setViewFilterContext] = useState<Required<FilterSummaryContext>>({
    availableGroups: [],
    availableRacks: [],
    availableBuildings: [],
    availableContainers: [],
    availableTanks: [],
    availablePoolConfigurations: [],
    availableSites: [],
  });
  // Partial publish: a child tab only overwrites the keys it knows about,
  // so racks publishing buildings doesn't clobber miners' group/rack lists.
  const publishViewFilterContext = useCallback<FleetOutletContext["publishViewFilterContext"]>((ctx) => {
    setViewFilterContext((prev) => {
      const next = {
        availableGroups: ctx.availableGroups ?? prev.availableGroups,
        availableRacks: ctx.availableRacks ?? prev.availableRacks,
        availableBuildings: ctx.availableBuildings ?? prev.availableBuildings,
        availableContainers: ctx.availableContainers ?? prev.availableContainers,
        availableTanks: ctx.availableTanks ?? prev.availableTanks,
        availablePoolConfigurations: ctx.availablePoolConfigurations ?? prev.availablePoolConfigurations,
        availableSites: ctx.availableSites ?? prev.availableSites,
      };
      const unchanged =
        next.availableGroups === prev.availableGroups &&
        next.availableRacks === prev.availableRacks &&
        next.availableBuildings === prev.availableBuildings &&
        next.availableContainers === prev.availableContainers &&
        next.availableTanks === prev.availableTanks &&
        next.availablePoolConfigurations === prev.availablePoolConfigurations &&
        next.availableSites === prev.availableSites;
      return unchanged ? prev : next;
    });
  }, []);

  // Pairing/refetch coordination with the Miners tab. The chrome-level
  // CompleteSetup banner outlives any single tab, so the timestamp pulses
  // live here and surface to tab children via outlet context.
  const [lastPairingCompletedAt, setLastPairingCompletedAt] = useState(0);
  const [minersChangedAt, setMinersChangedAt] = useState(0);
  const notifyPairingCompleted = useCallback(() => setLastPairingCompletedAt(Date.now()), []);
  const notifyMinersChanged = useCallback(() => setMinersChangedAt(Date.now()), []);

  const outletContext: FleetOutletContext = useMemo(
    () => ({
      sites,
      sitesError,
      sitesLoaded,
      siteCatalogAccessGranted,
      refetchSites,
      notifyPairingCompleted,
      notifyMinersChanged,
      minersChangedAt,
      publishViewFilterContext,
      activeSavedViewId,
    }),
    [
      sites,
      sitesError,
      sitesLoaded,
      siteCatalogAccessGranted,
      refetchSites,
      notifyPairingCompleted,
      notifyMinersChanged,
      minersChangedAt,
      publishViewFilterContext,
      activeSavedViewId,
    ],
  );

  // Mobile docks the views selector beside the Fleet heading to keep the
  // tab nav uncluttered on narrow widths. Desktop lifts it into the
  // TabStrip's trailing slot so it sits right-aligned across from the
  // section tabs. Mounting twice (each gated by a `laptop:` visibility
  // class) keeps the DOM simple — only one is interactive at a time.
  const viewTabs = <FleetViewTabs viewsState={viewsState} currentTab={currentTab} filterContext={viewFilterContext} />;
  const canExportSiteMapCsv = canExportMinerCsv && canReadSites && canReadRacks;
  const canImportSiteMapCsv = canManageSites && canManageRacks;
  const siteMapActionButtons = useMemo<ResponsiveActionButton[]>(
    () => [
      ...(canExportSiteMapCsv
        ? [
            {
              loading: isExportingSiteMapCsv,
              onClick: exportSiteMapCsv,
              text: "Export site map",
              variant: variants.secondary,
            },
          ]
        : []),
      ...(canImportSiteMapCsv
        ? [
            {
              onClick: () => setShowSiteMapImportModal(true),
              text: "Import site map",
              variant: variants.secondary,
            },
          ]
        : []),
    ],
    [canExportSiteMapCsv, canImportSiteMapCsv, exportSiteMapCsv, isExportingSiteMapCsv],
  );

  const outlet =
    availableTabs.length === 0 ? (
      <div className="p-6 text-300 text-text-primary-70 laptop:p-10">
        You do not have permission to view Fleet sections.
      </div>
    ) : !currentTabAllowed ? (
      <div className="p-6 text-300 text-text-primary-70 laptop:p-10">Loading...</div>
    ) : (
      <Outlet context={outletContext} />
    );

  return (
    // Desktop w-max + min-w-full: the subtree grows to the widest tab content
    // (a wide table), which gives sticky-left chrome below room to slide.
    // Mobile/tablet stay viewport-bound; expected horizontal gestures should
    // live in local controls, not the entire content view.
    <div className="flex h-full w-full min-w-0 flex-col laptop:w-max laptop:min-w-full" data-testid="fleet-layout">
      <div
        className={clsx(
          "sticky left-0 z-10 flex flex-col gap-4 bg-surface-base px-6 pt-6 laptop:px-10",
          PAGE_SCROLL_CHROME_WIDTH,
        )}
      >
        <div className="flex items-center justify-between gap-4">
          <h1 className="text-heading-300 text-text-primary">Fleet</h1>
          <div className="flex min-w-0 items-center justify-end gap-2">
            {siteMapActionButtons.length > 0 ? (
              <>
                <div className="hidden items-center gap-2 tablet:flex">
                  {canExportSiteMapCsv ? (
                    <Button
                      text="Export site map"
                      variant={variants.secondary}
                      size={sizes.compact}
                      onClick={exportSiteMapCsv}
                      loading={isExportingSiteMapCsv}
                    />
                  ) : null}
                  {canImportSiteMapCsv ? (
                    <Button
                      text="Import site map"
                      variant={variants.secondary}
                      size={sizes.compact}
                      onClick={() => setShowSiteMapImportModal(true)}
                    />
                  ) : null}
                </div>
                <ResponsiveActionGroup
                  buttons={siteMapActionButtons}
                  buttonSize={sizes.compact}
                  className="tablet:hidden"
                  primaryButtonStrategy="last"
                  primaryTestIdSuffix="mobile"
                  sheetContentTestId="site-map-action-sheet-content"
                  sheetTestId="site-map-action-sheet"
                  triggerTestId="site-map-actions-trigger"
                />
              </>
            ) : null}
            <div className="laptop:hidden" data-testid="fleet-view-tabs-mobile">
              {viewTabs}
            </div>
          </div>
        </div>
        {canReadMiners && !siteDenied ? (
          <CompleteSetup
            lastPairingCompletedAt={lastPairingCompletedAt}
            minersChangedAt={minersChangedAt}
            onPairingCompleted={notifyPairingCompleted}
            onRefetchMiners={notifyMinersChanged}
          />
        ) : null}
        <TabStrip
          activeId={currentTab}
          onSelect={onSelect}
          ariaLabel="Fleet sections"
          trailing={
            <div className="hidden pb-2 laptop:block" data-testid="fleet-view-tabs-desktop">
              {viewTabs}
            </div>
          }
        >
          {availableTabs.map((tab) => (
            <TabStripItem key={tab} id={tab} label={tabLabel[tab]} testId={`fleet-tab-${tab}`} />
          ))}
        </TabStrip>
      </div>
      <div className="min-h-0 min-w-0 flex-1">
        <FleetCreateFlowProvider
          sites={sites ?? []}
          refetchSites={refetchSites}
          notifyMinersChanged={notifyMinersChanged}
        >
          <FleetImportRefreshBoundary
            importModalOpen={showSiteMapImportModal}
            onDismissImportModal={() => setShowSiteMapImportModal(false)}
            notifyMinersChanged={notifyMinersChanged}
          >
            {outlet}
          </FleetImportRefreshBoundary>
        </FleetCreateFlowProvider>
      </div>
    </div>
  );
};

export default FleetLayout;
