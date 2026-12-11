/* eslint-disable react-refresh/only-export-components -- lazy() route components colocated with route config; not HMR-relevant */
import { ComponentType, lazy, ReactNode } from "react";
import { createBrowserRouter, Navigate, Outlet, redirect, RouteObject } from "react-router-dom";

import {
  importContainerHome,
  importContainerModules,
  importContainerPools,
  importDiagnosticView,
  importEfficiency,
  importHashboardTemperature,
  importHashrate,
  importLogs,
  importModuleHashboardOverlay,
  importModuleOnlyHost,
  importOnboarding,
  importOnboardingAuthentication,
  importOnboardingMiningPool,
  importOnboardingNetwork,
  importOnboardingVerify,
  importOnboardingWelcome,
  importPowerUsage,
  importSettingsAuthentication,
  importSettingsCooling,
  importSettingsGeneral,
  importSettingsHardware,
  importSettingsMiningPools,
  importTemperature,
} from "./routePrefetch";
import App from "@/protoOS/components/App";
import FullScreenContentLayout from "@/protoOS/components/ContentLayout/FullScreenContentLayout";
import ListContentInset from "@/protoOS/components/ContentLayout/ListContentInset";
import ListContentLayout from "@/protoOS/components/ContentLayout/ListContentLayout";
import SettingsContentLayout from "@/protoOS/components/ContentLayout/SettingsContentLayout";
import { ContentLayoutProps } from "@/protoOS/components/ContentLayout/types";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import ContainerHomeLayout from "@/protoOS/features/containerHome/ContainerHomeLayout";
import type { HomeTab } from "@/protoOS/features/containerHome/types";
import KpiLayout from "@/protoOS/features/kpis/components/KpiLayout";
import type { ModuleOnlyHostProps } from "@/protoOS/features/tanks/ModuleOnlyHost";
import { settingsRouteMetadata } from "@/protoOS/routeAuth";
import { useSystemInfo, useSystemInfoError } from "@/protoOS/store";
import ProgressCircular from "@/shared/components/ProgressCircular";

// Route import factories live in `routePrefetch.ts` so consumers can
// import the tier arrays from there without a cycle through this file.

const Hashrate = lazy(importHashrate);
const ContainerHome = lazy(importContainerHome);
const Efficiency = lazy(importEfficiency);
const PowerUsage = lazy(importPowerUsage);
const Temperature = lazy(importTemperature);
const HashboardTemperature = lazy(importHashboardTemperature);
const DiagnosticView = lazy(importDiagnosticView);
const Logs = lazy(importLogs);
const ContainerModules = lazy(importContainerModules);
const ModuleHashboardOverlay = lazy(importModuleHashboardOverlay);
const ContainerPools = lazy(importContainerPools);
const ModuleOnlyHost = lazy(importModuleOnlyHost);
const Onboarding = lazy(importOnboarding);
const OnboardingWelcome = lazy(importOnboardingWelcome);
const OnboardingVerify = lazy(importOnboardingVerify);
const OnboardingNetwork = lazy(importOnboardingNetwork);
const OnboardingAuthentication = lazy(importOnboardingAuthentication);
const OnboardingMiningPool = lazy(importOnboardingMiningPool);
const SettingsAuthentication = lazy(importSettingsAuthentication);
const SettingsGeneral = lazy(importSettingsGeneral);
const SettingsMiningPools = lazy(importSettingsMiningPools);
const SettingsHardware = lazy(importSettingsHardware);
const SettingsCooling = lazy(importSettingsCooling);

const RigSettingsRoute = ({
  children,
  allowUnknownDevice = false,
}: {
  children: ReactNode;
  allowUnknownDevice?: boolean;
}) => {
  const systemInfo = useSystemInfo();
  const systemInfoError = useSystemInfoError();
  const { minerRoot } = useMinerHosting();
  // Password recovery must remain reachable before system info loads.
  if (!systemInfo && allowUnknownDevice) return children;
  if (!systemInfo && !systemInfoError) return <ProgressCircular indeterminate />;
  if (!systemInfo || systemInfo.identity.deviceType === "container") {
    return <Navigate to={`${minerRoot}/settings/general`} replace />;
  }
  return children;
};

const ContainerRoute = ({ children }: { children: ReactNode }) => {
  const systemInfo = useSystemInfo();
  const systemInfoError = useSystemInfoError();
  const { minerRoot } = useMinerHosting();

  if (systemInfo) {
    return systemInfo.identity.deviceType === "container" ? (
      children
    ) : (
      <Navigate to={`${minerRoot}/hashrate`} replace />
    );
  }

  if (systemInfoError) return <Navigate to={`${minerRoot}/hashrate`} replace />;

  return (
    <div className="flex h-full min-h-64 items-center justify-center">
      <ProgressCircular indeterminate />
    </div>
  );
};

const useSupportsContainerHome = () => {
  const systemInfo = useSystemInfo();
  const { adapter } = useMinerHosting();
  return systemInfo?.identity.deviceType === "container" && typeof adapter?.getContainerHistory === "function";
};

const HomeIndexRoute = () => {
  const systemInfo = useSystemInfo();
  const systemInfoError = useSystemInfoError();
  const supportsContainerHome = useSupportsContainerHome();

  if (systemInfo) {
    return supportsContainerHome ? <ContainerHome tab="overview" /> : <Navigate to="hashrate" replace />;
  }

  if (systemInfoError) return <Navigate to="hashrate" replace />;

  return (
    <div className="flex h-full min-h-64 items-center justify-center">
      <ProgressCircular indeterminate />
    </div>
  );
};

const HomeContentLayout = ({ callout }: ContentLayoutProps) => {
  const systemInfo = useSystemInfo();
  const error = useSystemInfoError();
  const supportsContainerHome = useSupportsContainerHome();
  if (!systemInfo && !error)
    return (
      <div className="flex min-h-64 items-center justify-center">
        <ProgressCircular indeterminate />
      </div>
    );
  return supportsContainerHome ? <ContainerHomeLayout callout={callout} /> : <KpiLayout callout={callout} />;
};

const HomeMetricRoute = ({ tab, children }: { tab: HomeTab; children: ReactNode }) => {
  const supportsContainerHome = useSupportsContainerHome();
  return supportsContainerHome ? <ContainerHome tab={tab} /> : children;
};

// Helper to create route objects with App wrapper
interface CreateRouteOptions {
  title: string;
  fullscreen?: boolean;
  hideErrors?: boolean;
  calloutTopSpacing?: boolean;
  CalloutLayout?: ComponentType<ContentLayoutProps>;
  ContentLayout?: ComponentType<ContentLayoutProps>;
}

const createRoute = (path: string, children: ReactNode, options: CreateRouteOptions) => ({
  path,
  element: (
    <App
      title={options.title}
      fullscreen={options.fullscreen}
      hideErrors={options.hideErrors}
      calloutTopSpacing={options.calloutTopSpacing}
      CalloutLayout={options.CalloutLayout}
      ContentLayout={options.ContentLayout}
    >
      {children}
    </App>
  ),
});

const kpiRoutes: RouteObject[] = [
  {
    path: "hashrate",
    element: (
      <HomeMetricRoute tab="hashrate">
        <Hashrate />
      </HomeMetricRoute>
    ),
  },
  {
    path: "efficiency",
    element: (
      <HomeMetricRoute tab="efficiency">
        <Efficiency />
      </HomeMetricRoute>
    ),
  },
  {
    path: "power-usage",
    element: (
      <HomeMetricRoute tab="power">
        <PowerUsage />
      </HomeMetricRoute>
    ),
  },
  {
    path: "temperature",
    element: (
      <HomeMetricRoute tab="temperature">
        <Temperature />
      </HomeMetricRoute>
    ),
  },
];

export const routerConfig: RouteObject[] = [
  {
    ...createRoute("", <Outlet />, {
      title: "Home",
      ContentLayout: HomeContentLayout,
    }),
    children: [
      {
        index: true,
        element: <HomeIndexRoute />,
      },
      ...kpiRoutes,
    ],
  },
  createRoute("temperature/:serial", <HashboardTemperature />, {
    title: "Temperature",
    fullscreen: true,
  }),
  createRoute("logs", <Logs />, {
    title: "Logs",
    hideErrors: true,
    calloutTopSpacing: true,
    ContentLayout: FullScreenContentLayout,
  }),
  createRoute(
    "pools",
    <ContainerRoute>
      <ContainerPools />
    </ContainerRoute>,
    {
      title: "Pools",
      hideErrors: true,
      ContentLayout: FullScreenContentLayout,
    },
  ),
  createRoute("systems", <DiagnosticView />, {
    title: "Systems",
    hideErrors: true,
    // Full width with the page's own padding, like Home and Pools.
    ContentLayout: FullScreenContentLayout,
  }),
  createRoute("systems/:serial", <HashboardTemperature />, {
    title: "Systems",
    fullscreen: true,
  }),
  {
    ...createRoute(
      "modules",
      <ContainerRoute>
        <ContainerModules />
      </ContainerRoute>,
      { title: "Modules", hideErrors: true, ContentLayout: ListContentLayout, CalloutLayout: ListContentInset },
    ),
    children: [
      {
        path: ":tankId/:moduleId",
        element: <Outlet />,
        children: [{ path: ":serial", element: <ModuleHashboardOverlay /> }],
      },
    ],
  },
  // Note: Onboarding renders AppLayout directly in fullscreen mode
  createRoute("onboarding", <Onboarding />, {
    title: "Onboarding",
    fullscreen: true,
  }),
  createRoute("onboarding/welcome", <OnboardingWelcome />, {
    title: "Welcome",
    fullscreen: true,
  }),
  createRoute("onboarding/verify", <OnboardingVerify />, {
    title: "Verify",
    fullscreen: true,
  }),
  createRoute("onboarding/network", <OnboardingNetwork />, {
    title: "Network",
    fullscreen: true,
  }),
  createRoute("onboarding/authentication", <OnboardingAuthentication />, {
    title: "Authentication",
    fullscreen: true,
  }),
  createRoute("onboarding/mining-pool", <OnboardingMiningPool />, {
    title: "Mining Pool",
    fullscreen: true,
  }),
  {
    ...createRoute("settings", <Outlet />, {
      title: "Settings",
      ContentLayout: SettingsContentLayout,
    }),
    children: [
      {
        index: true,
        loader: () => redirect("general"),
      },
      {
        path: settingsRouteMetadata.authentication.path,
        element: (
          <RigSettingsRoute allowUnknownDevice>
            <SettingsAuthentication />
          </RigSettingsRoute>
        ),
      },
      {
        path: settingsRouteMetadata.general.path,
        element: <SettingsGeneral />,
      },
      {
        path: settingsRouteMetadata.miningPools.path,
        element: <SettingsMiningPools />,
      },
      {
        path: settingsRouteMetadata.hardware.path,
        element: <SettingsHardware />,
      },
      {
        path: settingsRouteMetadata.cooling.path,
        element: (
          <RigSettingsRoute>
            <SettingsCooling />
          </RigSettingsRoute>
        ),
      },
    ],
  },
];

const MODULE_ONLY_OPTIONS: CreateRouteOptions = { title: "Module", fullscreen: true };

// Host-only route (not in the direct-mode tree): one module without the ProtoOS
// navigation. ProtoFleet adds it under /miners/:id for module rows.
export const embeddedModuleRoute: RouteObject = createRoute(
  "module/:tankId/:moduleId",
  <ContainerRoute>
    <ModuleOnlyHost />
  </ContainerRoute>,
  MODULE_ONLY_OPTIONS,
);

/**
 * The host-only module view for a host that gives the slots as props. The host's own adapter
 * supplies the topology, and ModuleOnlyHost reports a device that is not a container.
 */
export const ModuleOnlyView = (props: ModuleOnlyHostProps) =>
  createRoute("", <ModuleOnlyHost {...props} />, MODULE_ONLY_OPTIONS).element;

export const createRouter = () => createBrowserRouter(routerConfig);
