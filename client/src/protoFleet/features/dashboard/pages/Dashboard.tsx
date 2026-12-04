import { useMemo } from "react";
import { MeasurementType } from "@/protoFleet/api/generated/telemetry/v1/telemetry_pb";
import { buildKnownSiteIds } from "@/protoFleet/api/sites";
import { useSitesContext } from "@/protoFleet/api/SitesContext";
import useFleetCounts from "@/protoFleet/api/useFleetCounts";
import { useOnboardedStatus } from "@/protoFleet/api/useOnboardedStatus";
import { useTelemetryMetrics } from "@/protoFleet/api/useTelemetryMetrics";
import SitePicker from "@/protoFleet/components/PageHeader/SitePicker";
import { POLL_INTERVAL_MS } from "@/protoFleet/constants/polling";
import DashboardPerformance from "@/protoFleet/features/dashboard/components/DashboardPerformance";
import FleetHealthMetrics from "@/protoFleet/features/dashboard/components/FleetHealthMetrics";
import FleetHealthSection from "@/protoFleet/features/dashboard/components/FleetHealthSection";
import SitesSection from "@/protoFleet/features/dashboard/components/SitesSection";
import MarketDataSection from "@/protoFleet/features/marketData/MarketDataSection";
import { MinersPage } from "@/protoFleet/features/onboarding";
import { CompleteSetup } from "@/protoFleet/features/onboarding/components/CompleteSetup";
import { siteFilterFromActive } from "@/protoFleet/routing/siteFilter";
import { useRouteSiteScope } from "@/protoFleet/routing/siteScope";
import { useActiveSite } from "@/protoFleet/routing/useActiveSite";
import { useDuration, useHasPermission, useSetDuration } from "@/protoFleet/store";
import ProgressCircular from "@/shared/components/ProgressCircular";
import { buildVersionInfo } from "@/shared/utils/version";

// Constants for telemetry options - stable references to prevent unnecessary re-renders
const ALL_DEVICES: string[] = [];
const ALL_MEASUREMENT_TYPES: MeasurementType[] = [
  MeasurementType.HASHRATE,
  MeasurementType.POWER,
  MeasurementType.TEMPERATURE,
  MeasurementType.EFFICIENCY,
  MeasurementType.UPTIME,
];

const Dashboard = () => {
  const { devicePaired, statusLoaded } = useOnboardedStatus();
  const duration = useDuration();
  const setDuration = useSetDuration();
  // ListSites is org-gated on site:read. Without it the shared catalog is
  // skipped (empty, never loaded), so — like the topbar picker in PageHeader —
  // the heading SitePicker is hidden. Mounting it with an empty catalog would
  // let its internal useActiveSite treat a `/:site/dashboard` route as stale
  // and strip the authorized scope. The page-level knownSiteIds guard below is
  // not enough because SitePicker recomputes its own from the `sites` prop.
  const canReadSites = useHasPermission("site:read");
  const currentYear = new Date().getFullYear();

  // The org's site catalog is owned by the shell-level SitesProvider (one
  // shared fetch). useActiveSite uses it to validate the route scope: a
  // stale/deleted site id (route or persisted activeSite) falls back to
  // all-sites instead of resolving zero devices into an empty dashboard. The
  // dashboard is the only selector now that the topbar picker is hidden here,
  // so a transient ListSites failure surfaces a retry via the heading picker
  // rather than stranding it in a loading skeleton.
  const {
    sites,
    sitesError,
    sitesSettled: siteValidationSettled,
    siteCatalogAccessGranted,
    refetchSites,
  } = useSitesContext();

  // Active site comes from the route path (`/`, `/:site`, `/unassigned`),
  // validated against knownSiteIds. All-sites yields an empty filter, so
  // `/dashboard` stays org-wide. Only treat the catalog as authoritative once
  // it has actually loaded via org-scoped site:read — otherwise `undefined`
  // keeps the set *unknown*. A site-scoped operator (who can reach
  // `/:site/dashboard` via ResolveSiteBySlug but can't org-list sites) would
  // otherwise get an empty-but-loaded set, making useActiveSite treat the
  // route site as stale and silently strip the scope to all-sites. Unknown
  // also covers the initial-load / transient-failure window.
  const knownSiteIds = useMemo(
    () => (siteCatalogAccessGranted ? buildKnownSiteIds(sites) : undefined),
    [siteCatalogAccessGranted, sites],
  );
  const { activeSite } = useActiveSite({ knownSiteIds });
  const siteFilter = useMemo(() => siteFilterFromActive(activeSite), [activeSite]);
  const routeScope = useRouteSiteScope();
  const scopedRouteReady = routeScope?.kind !== "site" || knownSiteIds !== undefined || siteValidationSettled;

  // Fleet counts — polled for fresh minerStateCounts, scoped to the active site
  const {
    totalMiners,
    stateCounts,
    hasLoaded: countsLoaded,
  } = useFleetCounts({
    enabled: scopedRouteReady,
    pollIntervalMs: POLL_INTERVAL_MS,
    siteIds: siteFilter.siteIds,
    includeUnassigned: siteFilter.includeUnassigned,
  });

  // Combined telemetry — polled, replaces data each cycle (no streaming merge)
  const telemetryOptions = useMemo(
    () => ({
      deviceIds: ALL_DEVICES,
      measurementTypes: ALL_MEASUREMENT_TYPES,
      duration,
      enabled: scopedRouteReady,
      pollIntervalMs: POLL_INTERVAL_MS,
      siteIds: siteFilter.siteIds,
      includeUnassigned: siteFilter.includeUnassigned,
    }),
    [duration, scopedRouteReady, siteFilter],
  );

  const { data: telemetryData } = useTelemetryMetrics(telemetryOptions);

  // Power and Efficiency show "X of Y miners reporting", where X counts the
  // devices behind the readings. CT1 modules are in totalMiners but report
  // through their container, so Y comes from the latest uptime bucket, which
  // counts the same devices as the readings.
  const reportingMinerTotal = useMemo(() => {
    const counts = telemetryData?.uptimeStatusCounts ?? [];
    const latest = counts[counts.length - 1];
    return latest ? latest.hashingCount + latest.brokenCount + latest.notHashingCount : 0;
  }, [telemetryData?.uptimeStatusCounts]);

  // Fleet-health tile counts, shared by both dashboard modes. undefined =
  // still loading (skeleton), null = loaded but no data (em-dash).
  const healthCounts = {
    fleetSize: countsLoaded ? totalMiners : undefined,
    healthyMiners: countsLoaded ? (stateCounts?.hashingCount ?? null) : undefined,
    needsAttentionMiners: countsLoaded ? (stateCounts?.brokenCount ?? null) : undefined,
    offlineMiners: countsLoaded ? (stateCounts?.offlineCount ?? null) : undefined,
    sleepingMiners: countsLoaded ? (stateCounts?.sleepingCount ?? null) : undefined,
  };

  // The selected site's row carries the power capacity for the Fleet health
  // performance subheading. undefined in All Sites mode (and until ListSites
  // resolves), which the section tolerates.
  const activeSiteRow = useMemo(
    () =>
      activeSite.kind === "site" ? sites?.find((s) => (s.site?.id ?? 0n).toString() === activeSite.id) : undefined,
    [sites, activeSite],
  );

  if (!statusLoaded) {
    return (
      <div className="flex h-full items-center justify-center">
        <ProgressCircular indeterminate />
      </div>
    );
  }

  return (
    <div className="h-full">
      {devicePaired ? (
        <div className="flex flex-col">
          <CompleteSetup className="p-6 laptop:p-10" />

          {/* Overview Section */}
          <section className="p-6 laptop:p-10">
            {/* Heading-style site selector — stands in for the (hidden) global
                topbar picker and replaces the former "Overview" title. */}
            <div className="-ml-2">
              {canReadSites ? (
                <SitePicker
                  sites={sites}
                  error={sitesError}
                  onRetry={refetchSites}
                  triggerClassName="text-heading-300"
                />
              ) : null}
            </div>
            <div className="mt-6">
              {activeSite.kind === "site" ? (
                <FleetHealthSection
                  activeSite={activeSite}
                  siteId={BigInt(activeSite.id)}
                  powerCapacityMw={activeSiteRow?.site?.powerCapacityMw ?? 0}
                  {...healthCounts}
                />
              ) : (
                <FleetHealthMetrics {...healthCounts} activeSite={activeSite} />
              )}
            </div>
          </section>

          <MarketDataSection />

          {/* A failed first load also leaves `sites` empty; the heading picker owns that error and retry. */}
          {activeSite.kind === "all" && canReadSites && sites?.length !== 0 ? <SitesSection sites={sites} /> : null}

          <DashboardPerformance
            duration={duration}
            onDurationChange={setDuration}
            metrics={telemetryData?.metrics}
            totalAssets={reportingMinerTotal}
            uptimeStatusCounts={telemetryData?.uptimeStatusCounts}
            temperatureStatusCounts={telemetryData?.temperatureStatusCounts}
          />

          {/* Privacy Policy */}
          <footer className="px-5 pt-20 pb-6 text-300 laptop:px-10">
            <p className="text-text-primary">
              Powerful mining tools. Built for decentralization.{" "}
              <span className="text-text-primary-50">
                Proto Fleet {buildVersionInfo.version} © {currentYear} Block, Inc.{" "}
                <a
                  href="https://proto.xyz/privacy-policy"
                  target="_blank"
                  rel="noopener noreferrer"
                  className="hover:underline"
                >
                  Privacy Notice
                </a>
              </span>
            </p>
          </footer>
        </div>
      ) : (
        <MinersPage />
      )}
    </div>
  );
};

export default Dashboard;
