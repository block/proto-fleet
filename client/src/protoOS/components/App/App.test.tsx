import type { ReactNode } from "react";
import { act, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import App from "./App";
import type { FrigateServerUpdate, FrigateUpdateStatus } from "@/protoOS/api/adapters/frigateServerUpdate";
import { toCanonicalSystemInfo } from "@/protoOS/api/adapters/mdkV2/normalize";
import { SYSTEM_INFO_POLL_INTERVAL_MS } from "@/protoOS/api/hooks/useSystemInfo";
import { useIsMiningDriverRunning, useIsWebServerRunning } from "@/protoOS/store/hooks/useSystemInfo";
import useMinerStore from "@/protoOS/store/useMinerStore";

const mocks = vi.hoisted(() => ({
  navigate: vi.fn(),
  useLocation: vi.fn(),
  useMinerHosting: vi.fn(),
  AuthenticatedShell: vi.fn(),
  LoginModal: vi.fn(),
  useHardware: vi.fn(),
  useMiningStart: vi.fn(),
  useMiningStatus: vi.fn(),
  useSystemStatus: vi.fn(),
  useAccessToken: vi.fn(),
  useDefaultPasswordActive: vi.fn(),
  useDeviceTheme: vi.fn(),
  useIsMining: vi.fn(),
  useIsMiningDriverRunning: vi.fn(),
  useIsSleeping: vi.fn(),
  useIsWarmingUp: vi.fn(),
  useIsWebServerRunning: vi.fn(),
  useMinerErrors: vi.fn(),
  useOnboarded: vi.fn(),
  usePasswordSet: vi.fn(),
  usePoolsInfoStore: vi.fn(),
  useSetDeviceTheme: vi.fn(),
  useSetDismissedLoginModal: vi.fn(),
  useSetShowLoginModal: vi.fn(),
  useShowLoginModal: vi.fn(),
  useTheme: vi.fn(),
  useWakeDialog: vi.fn(),
  fetchMiningStatus: vi.fn(),
  startMining: vi.fn(),
  prefetchRoutes: vi.fn(),
}));

vi.mock(import("react-router-dom"), async (importOriginal) => {
  const actual = await importOriginal();
  return {
    ...actual,
    useLocation: () => mocks.useLocation(),
  };
});

vi.mock("./AuthenticatedShell", () => ({
  default: (props: unknown) => {
    mocks.AuthenticatedShell(props);
    return null;
  },
}));

vi.mock("./ErrorCallout", () => ({
  default: () => null,
}));

vi.mock("./WakeCallout", () => ({
  default: () => null,
}));

vi.mock("./WarmingUpCallout", () => ({
  default: () => null,
}));

vi.mock("@/protoOS/api/hooks/useMiningStart", () => ({
  useMiningStart: () => mocks.useMiningStart(),
}));

vi.mock("@/protoOS/api/hooks/useHardware", () => ({
  useHardware: () => mocks.useHardware(),
}));

vi.mock("@/protoOS/api/hooks/useMiningStatus", () => ({
  useMiningStatus: (params: unknown) => mocks.useMiningStatus(params),
}));

vi.mock("@/protoOS/api/hooks/useSystemStatus", () => ({
  useSystemStatus: () => mocks.useSystemStatus(),
}));

vi.mock("@/protoOS/components/AppLayout", () => ({
  default: ({ children }: { children: ReactNode }) => <div>{children}</div>,
}));

vi.mock("@/protoOS/components/ContentLayout/DefaultContentLayout", () => ({
  default: () => null,
}));

vi.mock("@/protoOS/components/NavigationMenu", () => ({
  navigationMenuTypes: { app: "app" },
}));

vi.mock("@/protoOS/components/NoPoolsCallout", () => ({
  default: ({ arePoolsConfigured }: { arePoolsConfigured: boolean }) => (
    <div data-testid="no-pools-callout" data-pools-configured={String(arePoolsConfigured)} />
  ),
}));

vi.mock("@/protoOS/components/Power", () => ({
  WarnWakeDialog: () => null,
}));

vi.mock("@/protoOS/contexts/MinerHostingContext", () => ({
  useMinerHosting: () => mocks.useMinerHosting(),
}));

vi.mock("@/protoOS/features/auth/components/LoginModal", () => ({
  default: (props: { onDismiss: () => void; onSuccess: () => void }) => {
    mocks.LoginModal(props);
    return null;
  },
}));

vi.mock(import("@/protoOS/store"), async (importOriginal) => ({
  ...(await importOriginal()),
  useAccessToken: () => mocks.useAccessToken(),
  useDefaultPasswordActive: () => mocks.useDefaultPasswordActive(),
  useDeviceTheme: () => mocks.useDeviceTheme(),
  useIsMining: () => mocks.useIsMining(),
  useIsMiningDriverRunning: () => mocks.useIsMiningDriverRunning(),
  useIsSleeping: () => mocks.useIsSleeping(),
  useIsWarmingUp: () => mocks.useIsWarmingUp(),
  useIsWebServerRunning: () => mocks.useIsWebServerRunning(),
  useMinerErrors: () => mocks.useMinerErrors(),
  useOnboarded: () => mocks.useOnboarded(),
  usePasswordSet: () => mocks.usePasswordSet(),
  usePoolsInfo: () => mocks.usePoolsInfoStore(),
  useSetDeviceTheme: () => mocks.useSetDeviceTheme(),
  useSetDismissedLoginModal: () => mocks.useSetDismissedLoginModal(),
  useSetShowLoginModal: () => mocks.useSetShowLoginModal(),
  useShowLoginModal: () => mocks.useShowLoginModal(),
  useTheme: () => mocks.useTheme(),
  useWakeDialog: () => mocks.useWakeDialog(),
}));

vi.mock("@/shared/components/ErrorBoundary", () => ({
  default: ({ children }: { children: ReactNode }) => <>{children}</>,
}));

vi.mock("@/shared/components/ProgressCircular", () => ({
  default: () => <div>loading</div>,
}));

vi.mock("@/shared/components/Setup", () => ({
  BootingUp: () => <div>booting</div>,
}));

vi.mock("@/shared/features/preferences", () => ({
  useApplyTheme: (...args: unknown[]) => args,
}));

vi.mock("@/shared/features/toaster", () => ({
  STATUSES: {
    error: "error",
    success: "success",
  },
  Toaster: () => <div data-testid="protoos-toaster" />,
  pushToast: vi.fn(),
}));

vi.mock("@/shared/hooks/useNavigate", () => ({
  useNavigate: () => mocks.navigate,
}));

vi.mock("@/shared/utils/prefetchRoutes", () => ({
  prefetchRoutes: (...args: unknown[]) => mocks.prefetchRoutes(...args),
}));

describe("App auth gating", () => {
  beforeEach(() => {
    vi.clearAllMocks();

    mocks.useLocation.mockReturnValue({ pathname: "/", state: null });
    mocks.useMinerHosting.mockReturnValue({
      mode: "direct",
      isFleetHosted: false,
      resolution: { status: "ready", adapterId: "mdk-v1", adapter: {} },
    });
    mocks.useMiningStart.mockReturnValue({ startMining: mocks.startMining });
    mocks.useMiningStatus.mockReturnValue({ data: {}, fetchData: mocks.fetchMiningStatus });
    mocks.useAccessToken.mockReturnValue({ hasAccess: true });
    mocks.useDefaultPasswordActive.mockReturnValue(false);
    mocks.useDeviceTheme.mockReturnValue("light");
    mocks.useIsMining.mockReturnValue(false);
    mocks.useIsMiningDriverRunning.mockReturnValue(true);
    mocks.useIsSleeping.mockReturnValue(false);
    mocks.useIsWarmingUp.mockReturnValue(false);
    mocks.useIsWebServerRunning.mockReturnValue(true);
    mocks.useMinerErrors.mockReturnValue({ errors: [] });
    mocks.useOnboarded.mockReturnValue(true);
    mocks.usePasswordSet.mockReturnValue(true);
    mocks.usePoolsInfoStore.mockReturnValue(undefined);
    mocks.useSetDeviceTheme.mockReturnValue(vi.fn());
    mocks.useSetDismissedLoginModal.mockReturnValue(vi.fn());
    mocks.useSetShowLoginModal.mockReturnValue(vi.fn());
    mocks.useShowLoginModal.mockReturnValue(false);
    mocks.useTheme.mockReturnValue("light");
    mocks.useWakeDialog.mockReturnValue({ show: false, onClose: vi.fn(), onConfirm: vi.fn() });
    mocks.prefetchRoutes.mockReturnValue(vi.fn());
  });

  it.each([
    { label: "access validation pending", hasAccess: undefined, defaultPasswordActive: false },
    { label: "defaultPasswordActive unresolved", hasAccess: true, defaultPasswordActive: undefined },
    { label: "defaultPasswordActive true", hasAccess: true, defaultPasswordActive: true },
  ])("does not mount AuthenticatedShell when $label", ({ hasAccess, defaultPasswordActive }) => {
    // defaultPasswordActive is undefined on reload until /api/v1/system/status
    // resolves; mounting the shell in that window would fire a 403 burst on a
    // factory-password device before the redirect to the change-password flow.
    mocks.useAccessToken.mockReturnValue({ hasAccess });
    mocks.useDefaultPasswordActive.mockReturnValue(defaultPasswordActive);

    render(<App title="App" />);

    expect(mocks.AuthenticatedShell).not.toHaveBeenCalled();
  });

  it("mounts AuthenticatedShell once access validation succeeds and unmounts it if access is lost", () => {
    const { rerender } = render(<App title="App" />);

    expect(mocks.AuthenticatedShell).toHaveBeenCalled();

    mocks.AuthenticatedShell.mockClear();
    mocks.useAccessToken.mockReturnValue({ hasAccess: undefined });
    rerender(<App title="App" />);

    expect(mocks.AuthenticatedShell).not.toHaveBeenCalled();
  });

  it("suppresses child render while default password is active off the change route", () => {
    // Without this gate, page-level hooks (useTelemetry etc.) that aren't
    // wired through canAccessProtectedApi would mount and fire 403s before
    // the redirect effect navigates to /onboarding/authentication.
    mocks.useAccessToken.mockReturnValue({ hasAccess: true });
    mocks.useDefaultPasswordActive.mockReturnValue(true);

    const children = <div data-testid="route-children">hashrate</div>;
    render(<App title="App">{children}</App>);

    expect(screen.queryByTestId("route-children")).not.toBeInTheDocument();
  });

  it.each([
    { label: "hasAccess pending", hasAccess: undefined, defaultPasswordActive: false },
    { label: "defaultPasswordActive pending", hasAccess: true, defaultPasswordActive: undefined },
  ])("suppresses child render on auth-required routes when $label", ({ hasAccess, defaultPasswordActive }) => {
    // useSystemStatus stages three store writes (onboarded → passwordSet →
    // defaultPasswordActive), so route-level hooks must stay unmounted until
    // canAccessProtectedApi resolves — otherwise they fire 401/403s in the gap.
    mocks.useLocation.mockReturnValue({ pathname: "/hashrate", state: null });
    mocks.useAccessToken.mockReturnValue({ hasAccess });
    mocks.useDefaultPasswordActive.mockReturnValue(defaultPasswordActive);

    const children = <div data-testid="route-children">hashrate</div>;
    render(<App title="App">{children}</App>);

    expect(screen.queryByTestId("route-children")).not.toBeInTheDocument();
  });

  it("renders children on onboarding routes even without resolved access", () => {
    // Onboarding runs before credentials exist, so the auth gate must not
    // block it — otherwise first-boot users are stuck on a blank screen.
    mocks.useLocation.mockReturnValue({ pathname: "/onboarding/welcome", state: null });
    mocks.useAccessToken.mockReturnValue({ hasAccess: undefined });
    mocks.useOnboarded.mockReturnValue(false);
    mocks.usePasswordSet.mockReturnValue(false);

    const children = <div data-testid="route-children">welcome</div>;
    render(<App title="App">{children}</App>);

    expect(screen.getByTestId("route-children")).toBeInTheDocument();
  });

  it("fetches public hardware during onboarding before access is available", () => {
    mocks.useLocation.mockReturnValue({ pathname: "/onboarding/welcome", state: null });
    mocks.useAccessToken.mockReturnValue({ hasAccess: false });
    mocks.useOnboarded.mockReturnValue(false);
    mocks.usePasswordSet.mockReturnValue(false);

    render(<App title="App" />);

    expect(mocks.useHardware).toHaveBeenCalled();
    expect(mocks.AuthenticatedShell).not.toHaveBeenCalled();
  });

  it.each(["/", "/hashrate", "/settings/general", "/settings/hardware", "/settings/mining-pools"])(
    "dismissing the login modal from %s routes to the public authentication page",
    (pathname) => {
      // Every auth-required route is render-gated when canAccessProtectedApi
      // is false, so dismissing must land on a public route or the user is
      // trapped behind the modal with no reachable page to return to.
      mocks.useLocation.mockReturnValue({ pathname, state: null });
      mocks.useAccessToken.mockReturnValue({ hasAccess: false });
      mocks.useShowLoginModal.mockReturnValue(true);

      render(<App title="App" />);

      const calls = mocks.LoginModal.mock.calls;
      const [{ onDismiss }] = calls[calls.length - 1] as [{ onDismiss: () => void }];
      onDismiss();

      expect(mocks.navigate).toHaveBeenCalledWith("/settings/authentication");
    },
  );

  it("does not navigate away when dismissing the login modal from /settings/authentication", () => {
    // The password-reset page is public and is the dismiss target itself —
    // a redirect would be either a no-op or an infinite loop.
    mocks.useLocation.mockReturnValue({ pathname: "/settings/authentication", state: null });
    mocks.useAccessToken.mockReturnValue({ hasAccess: false });
    mocks.useShowLoginModal.mockReturnValue(true);

    render(<App title="App" />);

    const calls = mocks.LoginModal.mock.calls;
    const [{ onDismiss }] = calls[calls.length - 1] as [{ onDismiss: () => void }];
    onDismiss();

    expect(mocks.navigate).not.toHaveBeenCalled();
  });

  it("uses Fleet's login and toaster while embedded", () => {
    const setShowLoginModal = vi.fn();
    mocks.useMinerHosting.mockReturnValue({
      mode: "fleet",
      isFleetHosted: true,
      resolution: { status: "ready", adapterId: "mdk-v1", adapter: {} },
    });
    mocks.useShowLoginModal.mockReturnValue(true);
    mocks.useSetShowLoginModal.mockReturnValue(setShowLoginModal);

    render(<App title="App" />);

    expect(mocks.LoginModal).not.toHaveBeenCalled();
    expect(setShowLoginModal).toHaveBeenCalledWith(false);
    expect(screen.queryByTestId("protoos-toaster")).not.toBeInTheDocument();
  });

  it("hides the no-pools callout on the mining pools null state page", () => {
    // The Pools page renders its own null state when no pools are configured
    // ("Add up to 3 pools for your miner."). Surfacing the global "No mining
    // pools configured" banner on top of it duplicates the empty-state
    // message and CTA, so the App-level callout must defer to the page.
    mocks.useLocation.mockReturnValue({ pathname: "/settings/mining-pools", state: null });
    mocks.usePoolsInfoStore.mockReturnValue([]);

    render(<App title="App" />);

    expect(screen.queryByTestId("no-pools-callout")).not.toBeInTheDocument();
  });

  it("still shows the no-pools callout on other pages when no pools are configured", () => {
    mocks.useLocation.mockReturnValue({ pathname: "/settings/general", state: null });
    mocks.usePoolsInfoStore.mockReturnValue([]);

    render(<App title="App" />);

    const callout = screen.getByTestId("no-pools-callout");
    expect(callout).toBeInTheDocument();
    expect(callout).toHaveAttribute("data-pools-configured", "false");
  });

  it("shows the no-pools callout on the mining pools page when configured pools are all offline", () => {
    // When pools ARE configured but every one is dead, the Pools page renders
    // its normal edit UI rather than the null state — the lost-connection
    // banner is still relevant context, so it should remain visible there.
    mocks.useLocation.mockReturnValue({ pathname: "/settings/mining-pools", state: null });
    mocks.usePoolsInfoStore.mockReturnValue([{ status: "Dead", url: "stratum+tcp://primary.example:3333" }]);

    render(<App title="App" />);

    const callout = screen.getByTestId("no-pools-callout");
    expect(callout).toBeInTheDocument();
    expect(callout).toHaveAttribute("data-pools-configured", "true");
  });

  describe("direct CT1 Systems", () => {
    beforeEach(() => {
      vi.useFakeTimers();
      useMinerStore.getState().resetDeviceData();
      mocks.useLocation.mockReturnValue({ pathname: "/systems", state: null });
      mocks.useIsWebServerRunning.mockImplementation(useIsWebServerRunning);
      mocks.useIsMiningDriverRunning.mockImplementation(useIsMiningDriverRunning);
    });

    afterEach(() => {
      vi.useRealTimers();
      useMinerStore.getState().resetDeviceData();
    });

    const renderSystems = async (updateStatus: FrigateUpdateStatus) => {
      const getSystemInfo = vi
        .fn()
        .mockResolvedValueOnce(toCanonicalSystemInfo({ info: { id: "ct1-a" } }))
        .mockRejectedValueOnce(new Error("Connection refused"));
      const status = vi.fn<FrigateServerUpdate["status"]>().mockResolvedValue(updateStatus);
      const adapter = { getSystemInfo, frigateServerUpdate: { status } };
      mocks.useMinerHosting.mockReturnValue({
        mode: "direct",
        isFleetHosted: false,
        adapter,
        resolution: { status: "ready", adapterId: "mdk-v2", adapter },
      });

      render(
        <App title="Systems">
          <div>Controller readings</div>
        </App>,
      );
      expect(screen.getByText("booting")).toBeVisible();
      await act(() => vi.advanceTimersByTimeAsync(0));
      const readings = screen.getByText("Controller readings");

      await act(() => vi.advanceTimersByTimeAsync(SYSTEM_INFO_POLL_INTERVAL_MS));
      expect(getSystemInfo).toHaveBeenCalledTimes(2);
      expect(screen.getByText("Controller readings")).toBe(readings);
      expect(screen.queryByText("booting")).not.toBeInTheDocument();
      return status;
    };

    it("keeps Systems mounted when a refresh fails without a controller software update", async () => {
      const status = await renderSystems({ servedByMaintenance: false });

      expect(status).toHaveBeenCalledWith(undefined, expect.anything());
      expect(screen.queryByRole("dialog", { name: "Controller software update" })).not.toBeInTheDocument();
    });

    it("shows a followed controller software update over Systems during maintenance", async () => {
      const status = await renderSystems({
        servedByMaintenance: true,
        rollout: {
          jobId: "job",
          fromVersion: "1.0.0",
          targetVersion: "2.0.0",
          phase: "failed",
          ended: true,
          actor: "fleet",
          releaseKeyId: "sha256:key",
          retryable: true,
          cancellable: true,
          instances: [],
        },
      });

      expect(status).toHaveBeenCalledWith("job", expect.anything());
      const dialog = screen.getByRole("dialog", { name: "Controller software update" });
      expect(within(dialog).getByText(/maintenance service is answering/)).toBeVisible();
      expect(within(dialog).getByRole("button", { name: "Retry" })).toBeEnabled();
      expect(within(dialog).getByRole("button", { name: "Cancel update" })).toBeEnabled();
    });
  });

  describe("route prefetch boot gate", () => {
    it("does not call prefetchRoutes while isWebServerRunning is false", () => {
      mocks.useIsWebServerRunning.mockReturnValue(false);

      render(<App title="App" />);

      expect(mocks.prefetchRoutes).not.toHaveBeenCalled();
      expect(screen.getByText("booting")).toBeInTheDocument();
    });

    it("does not call prefetchRoutes while isMiningDriverRunning is false", () => {
      mocks.useIsMiningDriverRunning.mockReturnValue(false);

      render(<App title="App" />);

      expect(mocks.prefetchRoutes).not.toHaveBeenCalled();
      expect(screen.getByText("booting")).toBeInTheDocument();
    });

    it("calls prefetchRoutes once both flags are true", () => {
      // Defaults set both flags to true in the outer beforeEach, so this
      // is the happy-path post-boot mount.
      render(<App title="App" />);

      expect(mocks.prefetchRoutes).toHaveBeenCalledTimes(1);
      expect(screen.queryByText("booting")).not.toBeInTheDocument();
    });

    it("schedules prefetch once flags transition from false to true", () => {
      mocks.useIsWebServerRunning.mockReturnValue(false);

      const { rerender } = render(<App title="App" />);

      expect(mocks.prefetchRoutes).not.toHaveBeenCalled();

      mocks.useIsWebServerRunning.mockReturnValue(true);
      rerender(<App title="App" />);

      expect(mocks.prefetchRoutes).toHaveBeenCalledTimes(1);
    });

    it("cancels the pending idle callback when a boot flag flips back to false", () => {
      const cancel = vi.fn();
      mocks.prefetchRoutes.mockReturnValue(cancel);

      const { rerender } = render(<App title="App" />);

      expect(mocks.prefetchRoutes).toHaveBeenCalledTimes(1);

      mocks.useIsMiningDriverRunning.mockReturnValue(false);
      rerender(<App title="App" />);

      expect(cancel).toHaveBeenCalledTimes(1);
    });
  });
});
