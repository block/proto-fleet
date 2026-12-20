// Route import factories + prefetch tier definitions for protoOS. Lives
// in a router-independent module so consumers (App, layouts) can import
// tiers without creating a cycle through router.tsx — the router
// statically imports those same component files to build the route tree.
//
// To add a route: define the factory const here, add it to the relevant
// tier export below, and add a lazy() wrapper in router.tsx for the
// routerConfig entry. The tier addition isn't lint-enforced — a missed
// entry leaves the chunk un-warmed without breaking the build.

import type { RouteImporter } from "@/shared/utils/prefetchRoutes";

export const importHashrate = () => import("@/protoOS/features/kpis/components/Hashrate");
export const importEfficiency = () => import("@/protoOS/features/kpis/components/Efficiency");
export const importPowerUsage = () => import("@/protoOS/features/kpis/components/PowerUsage");
export const importTemperature = () => import("@/protoOS/features/kpis/components/Temperature");
export const importHashboardTemperature = () => import("@/protoOS/features/diagnostic/components/HashboardTemperature");
export const importDiagnosticView = () =>
  import("@/protoOS/features/diagnostic/components/DiagnosticView/DiagnosticView");
export const importLogs = () => import("@/protoOS/pages/MinerLogs");
export const importContainerModules = () => import("@/protoOS/features/modules");
export const importModuleHashboardOverlay = () => import("@/protoOS/features/modules/ModuleHashboardOverlay");
export const importContainerPools = () => import("@/protoOS/features/pools/PoolStatisticsPage");
export const importModuleOnlyHost = () => import("@/protoOS/features/tanks/ModuleOnlyHost");
export const importContainerHome = () => import("@/protoOS/features/containerHome/ContainerHomePage");
export const importOnboarding = () => import("@/protoOS/features/onboarding/components/Onboarding");
export const importOnboardingWelcome = () => import("@/protoOS/features/onboarding/components/Welcome");
export const importOnboardingVerify = () => import("@/protoOS/features/onboarding/components/Verify");
export const importOnboardingNetwork = () => import("@/protoOS/features/onboarding/components/Network");
export const importOnboardingAuthentication = () => import("@/protoOS/features/onboarding/components/Authentication");
export const importOnboardingMiningPool = () => import("@/protoOS/features/onboarding/components/MiningPool");
export const importSettingsAuthentication = () => import("@/protoOS/features/settings/components/Authentication");
export const importSettingsGeneral = () => import("@/protoOS/features/settings/components/General");
export const importSettingsMiningPools = () => import("@/protoOS/features/settings/components/MiningPools");
export const importSettingsHardware = () => import("@/protoOS/features/settings/components/Hardware");
export const importSettingsCooling = () => import("@/protoOS/features/settings/components/Cooling");

// Top-level destinations reachable from the protoOS sidebar plus the
// KPI tab-strip siblings of the default landing route. App.tsx
// triggers this at idle.
export const globalRoutePrefetch: readonly RouteImporter[] = [
  importHashrate,
  importEfficiency,
  importPowerUsage,
  importTemperature,
  importDiagnosticView,
  importLogs,
  importSettingsGeneral,
];

// Settings sub-routes; SettingsContentLayout triggers this on mount so the
// tab strip is warm by the time the user clicks across.
export const settingsRoutePrefetch: readonly RouteImporter[] = [
  importSettingsAuthentication,
  importSettingsMiningPools,
  importSettingsHardware,
  importSettingsCooling,
];

// Container destinations. App.tsx adds this tier to the global tier at
// idle when the device is a container.
export const containerRoutePrefetch: readonly RouteImporter[] = [
  importContainerHome,
  importContainerModules,
  importContainerPools,
  importModuleHashboardOverlay,
];

// Section tier for protoFleet — embeds this router under /miners/:id/*.
// EmbeddedDeviceWrapper triggers this on mount so KPI tabs, Logs,
// Systems, and per-miner Settings are warm. Composes the global,
// container, and settings tiers plus the hashboard detail screen, so
// new tier entries flow through automatically.
export const singleMinerRoutePrefetch: readonly RouteImporter[] = [
  ...globalRoutePrefetch,
  ...containerRoutePrefetch,
  importModuleOnlyHost,
  importHashboardTemperature,
  ...settingsRoutePrefetch,
];
