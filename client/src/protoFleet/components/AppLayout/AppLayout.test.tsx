import type { ReactNode } from "react";
import { MemoryRouter } from "react-router-dom";
import { fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import AppLayout from "./AppLayout";
import type { ScheduleListItem } from "@/protoFleet/api/useScheduleApi";
import type { CurtailmentPillEvent } from "@/protoFleet/components/PageHeader/CurtailmentPill";
import type { UseSchedulePillDataResult } from "@/protoFleet/components/PageHeader/useSchedulePillData";
import { useHasPermission } from "@/protoFleet/store";

const mockUseWindowDimensions = vi.fn();
const mockUseReactiveLocalStorage = vi.fn();
const mockUseCurtailmentPillData = vi.fn();
const mockUseActiveAlertsPillData = vi.fn();
const mockUseSchedulePillData = vi.fn();
const mockUseUpdateIndicator = vi.fn();
const mockUseFleetNodeUpgradeIndicator = vi.fn();
const mockUseRolloutPillData = vi.fn();
const mockUseSitesContext = vi.fn();
vi.mock("@/protoFleet/api/SitesContext", () => ({ useSitesContext: () => mockUseSitesContext() }));

vi.mock("@/protoFleet/api/ScheduleApiProvider", () => ({
  ScheduleApiProvider: ({ children }: { children: ReactNode }) => <>{children}</>,
}));

// AppLayout now wraps its content in SitesProvider; the catalog fetch isn't
// under test here (PageHeader is mocked), so stub it as a passthrough.
vi.mock("@/protoFleet/api/SitesProvider", () => ({
  SitesProvider: ({ children }: { children: ReactNode }) => <>{children}</>,
}));

vi.mock("@/protoFleet/components/NavigationMenu", () => ({
  __esModule: true,
  default: ({ isVisible }: { isVisible?: boolean }) => (isVisible ? <div>Navigation menu</div> : null),
}));

vi.mock("@/protoFleet/components/PageHeader", () => ({
  __esModule: true,
  default: ({ navigationToggle }: { navigationToggle?: ReactNode }) => <div>Page header{navigationToggle}</div>,
}));

vi.mock("@/protoFleet/components/PageHeader/useSchedulePillData", () => ({
  useSchedulePillData: () => mockUseSchedulePillData(),
}));

vi.mock("@/protoFleet/components/PageHeader/useCurtailmentPillData", () => ({
  useCurtailmentPillData: () => mockUseCurtailmentPillData(),
}));

vi.mock("@/protoFleet/components/PageHeader/useActiveAlertsPillData", () => ({
  useActiveAlertsPillData: (options: { enabled?: boolean }) => mockUseActiveAlertsPillData(options),
}));

vi.mock("@/protoFleet/features/updates/useUpdateIndicator", () => ({
  useUpdateIndicator: (options: { enabled?: boolean }) => mockUseUpdateIndicator(options),
}));

vi.mock("@/protoFleet/components/PageHeader/useFleetNodeUpgradeIndicator", () => ({
  useFleetNodeUpgradeIndicator: (options: { enabled?: boolean }) => mockUseFleetNodeUpgradeIndicator(options),
}));

vi.mock("@/protoFleet/components/PageHeader/useRolloutPillData", () => ({
  useRolloutPillData: (options: { enabled?: boolean }) => mockUseRolloutPillData(options),
}));

vi.mock("@/shared/hooks/useWindowDimensions", () => ({
  useWindowDimensions: () => mockUseWindowDimensions(),
}));

vi.mock("@/shared/hooks/useReactiveLocalStorage", () => ({
  useReactiveLocalStorage: () => mockUseReactiveLocalStorage(),
}));

vi.mock("@/protoFleet/store", () => ({
  useHasPermission: vi.fn(),
}));

const createPillSchedule = (): ScheduleListItem =>
  ({
    id: "1",
    priority: 1,
    name: "Night reboot",
    targetSummary: "Applies to all miners",
    scheduleSummary: "Weekdays · 10:00 PM",
    nextRunSummary: "Runs tomorrow at 10:00 PM",
    action: "sleep",
    status: "active",
    createdBy: "Review",
    rawSchedule: {},
  }) as ScheduleListItem;

const createSchedulePillData = (overrides: Partial<UseSchedulePillDataResult> = {}): UseSchedulePillDataResult => {
  const pillSchedule = overrides.pillSchedule ?? null;

  return {
    sections: [],
    pendingScheduleId: null,
    onToggleScheduleStatus: vi.fn(),
    ...overrides,
    pillSchedule,
    hasVisibleSchedules: pillSchedule !== null,
  };
};

const activeCurtailmentEvent: CurtailmentPillEvent = {
  reason: "Grid peak call",
  state: "curtailing",
  scopeLabel: "Whole fleet",
  selectedMiners: 48,
  estimatedReductionKw: 126.4,
  targetMetricsAvailable: true,
};

describe("AppLayout", () => {
  beforeEach(() => {
    // Without this, a `toHaveBeenCalledWith` assertion matches any earlier test's render instead of its own.
    vi.clearAllMocks();
    mockUseSitesContext.mockReturnValue({ sites: [], sitesError: null });
    mockUseWindowDimensions.mockReturnValue({
      width: 375,
      isPhone: true,
    });
    mockUseReactiveLocalStorage.mockReturnValue([false, vi.fn()]);
    mockUseCurtailmentPillData.mockReturnValue({ activeEvent: null });
    mockUseActiveAlertsPillData.mockReturnValue({ groups: [], error: null, hasMore: false, hasVisiblePill: false });
    mockUseSchedulePillData.mockReturnValue(createSchedulePillData());
    mockUseUpdateIndicator.mockReturnValue(null);
    mockUseFleetNodeUpgradeIndicator.mockReturnValue(null);
    mockUseRolloutPillData.mockReturnValue({ activeRollouts: [], hasVisiblePill: false });
    vi.mocked(useHasPermission).mockReturnValue(true);
  });

  it("collapses an empty desktop dashboard and restores its offset when a status appears", () => {
    mockUseWindowDimensions.mockReturnValue({ isPhone: false, isDesktop: true });
    mockUseSitesContext.mockReturnValue({ sites: [{ site: { name: "Site" } }], sitesError: null });
    const view = () => (
      <MemoryRouter initialEntries={["/dashboard"]}>
        <AppLayout>Body</AppLayout>
      </MemoryRouter>
    );
    const { rerender } = render(view());
    expect(screen.queryByTestId("app-header")).not.toBeInTheDocument();
    expect(screen.getByTestId("app-content")).toHaveClass("top-0");
    mockUseUpdateIndicator.mockReturnValue({ version: "v1.3.0", onClick: vi.fn() });
    rerender(view());
    expect(screen.getByTestId("app-header")).toBeInTheDocument();
    expect(screen.getByTestId("app-content")).not.toHaveClass("top-0");
    mockUseUpdateIndicator.mockReturnValue(null);
    rerender(view());
    expect(screen.queryByTestId("app-header")).not.toBeInTheDocument();
    expect(screen.getByTestId("app-content")).toHaveClass("top-0");
    expect(mockUseActiveAlertsPillData).toHaveBeenLastCalledWith({ enabled: true });
  });

  it.each([
    { sites: undefined, sitesError: null, allowed: true, visible: true },
    { sites: [], sitesError: "Unavailable", allowed: true, visible: true },
    { sites: [{ site: { name: "Site" } }], sitesError: null, allowed: true, visible: true },
    { sites: [], sitesError: null, allowed: true, visible: false },
    { sites: undefined, sitesError: null, allowed: false, visible: false },
  ])("keeps the site picker loading and retry states: %o", ({ sites, sitesError, allowed, visible }) => {
    mockUseWindowDimensions.mockReturnValue({ isPhone: false, isDesktop: true });
    mockUseSitesContext.mockReturnValue({ sites, sitesError });
    vi.mocked(useHasPermission).mockReturnValue(allowed);
    render(
      <MemoryRouter initialEntries={["/miners"]}>
        <AppLayout>Body</AppLayout>
      </MemoryRouter>,
    );
    expect(screen.queryByTestId("app-header") !== null).toBe(visible);
    expect(screen.getByTestId("app-content").classList.contains("top-0")).toBe(!visible);
  });

  it.each([{ isPhone: true }, { isTablet: true }, { isLaptop: true }])(
    "keeps navigation space when the dashboard has no widgets: %o",
    (dimensions) => {
      mockUseWindowDimensions.mockReturnValue(dimensions);
      render(
        <MemoryRouter initialEntries={["/dashboard"]}>
          <AppLayout>Body</AppLayout>
        </MemoryRouter>,
      );
      expect(screen.getByTestId("app-header")).toBeInTheDocument();
      expect(screen.getByTestId("app-content")).not.toHaveClass("top-0");
      if (!("isPhone" in dimensions)) expect(screen.getByRole("button", { name: "Expand navigation" })).toBeVisible();
    },
  );

  it("keeps the base phone content offset when the only schedule widget fits inline", () => {
    mockUseSchedulePillData.mockReturnValue(
      createSchedulePillData({
        pillSchedule: createPillSchedule(),
      }),
    );

    render(
      <MemoryRouter>
        <AppLayout>
          <div>Body content</div>
        </AppLayout>
      </MemoryRouter>,
    );

    expect(screen.getByText("Body content").parentElement).toHaveClass("phone:top-[calc(theme(spacing.1)*12)]");
  });

  it("keeps mobile content views from becoming page-level horizontal scrollers", () => {
    render(
      <MemoryRouter>
        <AppLayout>
          <div>Body content</div>
        </AppLayout>
      </MemoryRouter>,
    );

    expect(screen.getByText("Body content").parentElement).toHaveClass(
      "overflow-y-auto",
      "phone:overflow-x-hidden",
      "phone:overscroll-x-none",
      "tablet-only:overflow-x-hidden",
      "tablet-only:overscroll-x-none",
    );
    expect(screen.getByText("Body content").parentElement).not.toHaveClass("overflow-x-hidden");
  });

  it("hides the shell header and top offset when the matched route opts in", () => {
    render(
      <MemoryRouter>
        <AppLayout hideShellHeader>
          <div>Body content</div>
        </AppLayout>
      </MemoryRouter>,
    );

    expect(screen.queryByText("Page header")).not.toBeInTheDocument();
    expect(screen.getByText("Body content").parentElement).toHaveClass("top-0");
    expect(screen.getByText("Body content").parentElement).toHaveClass("pt-12");
    expect(screen.getByText("Body content").parentElement).not.toHaveClass("phone:top-[calc(theme(spacing.1)*12)]");
    expect(screen.getByTestId("navigation-menu-button")).toBeInTheDocument();
  });

  it("keeps the header toggle beside the expanded sidebar and resets it on desktop", () => {
    mockUseWindowDimensions.mockReturnValue({ isPhone: false, isTablet: true });
    const view = () => (
      <MemoryRouter>
        <AppLayout>
          <div>Body content</div>
        </AppLayout>
      </MemoryRouter>
    );
    const { rerender } = render(view());
    const toggle = screen.getByRole("button", { name: "Expand navigation" });
    fireEvent.click(toggle);
    expect(toggle).toHaveAccessibleName("Collapse navigation");
    expect(screen.getByTestId("app-header")).toHaveClass("tablet:left-50");
    expect(screen.getByTestId("app-content")).toHaveClass("tablet:left-16");
    fireEvent.click(toggle);
    expect(screen.getByTestId("app-header")).toHaveClass("tablet:left-16");
    fireEvent.click(toggle);
    mockUseWindowDimensions.mockReturnValue({ isPhone: false, isDesktop: true });
    rerender(view());
    expect(screen.queryByRole("button", { name: /^(Expand|Collapse) navigation$/ })).not.toBeInTheDocument();
    mockUseWindowDimensions.mockReturnValue({ isPhone: false, isTablet: true });
    rerender(view());
    expect(screen.getByRole("button", { name: "Expand navigation" })).toHaveAttribute("aria-expanded", "false");
  });

  it("opens navigation from the detail route mobile menu trigger", () => {
    render(
      <MemoryRouter>
        <AppLayout hideShellHeader>
          <div>Body content</div>
        </AppLayout>
      </MemoryRouter>,
    );

    expect(screen.queryByText("Navigation menu")).not.toBeInTheDocument();
    fireEvent.click(screen.getByTestId("navigation-menu-button"));

    expect(screen.getByText("Navigation menu")).toBeInTheDocument();
    expect(screen.getByTestId("navigation-menu-button")).toHaveAttribute("aria-expanded", "true");
  });

  it.each([
    { isTablet: true, isLaptop: false },
    { isTablet: false, isLaptop: true },
  ])("offers the sidebar toggle on compact detail routes without a phone menu trigger: %o", (dimensions) => {
    mockUseWindowDimensions.mockReturnValue({ isPhone: false, ...dimensions });
    render(
      <MemoryRouter>
        <AppLayout hideShellHeader>
          <div>Body content</div>
        </AppLayout>
      </MemoryRouter>,
    );
    expect(screen.getByText("Body content").parentElement).toHaveClass("tablet:left-16");
    expect(screen.queryByTestId("navigation-menu-button")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Expand navigation" })).toBeVisible();
    expect(screen.getByText("Body content").parentElement).toHaveClass("pt-12", "laptop:pt-15");
  });

  it("keeps the shell header and top offset on non-detail routes", () => {
    render(
      <MemoryRouter initialEntries={["/fleet/miners"]}>
        <AppLayout>
          <div>Body content</div>
        </AppLayout>
      </MemoryRouter>,
    );

    expect(screen.getByText("Page header")).toBeInTheDocument();
    expect(screen.getByText("Body content").parentElement).toHaveClass("top-[calc(theme(spacing.1)*12)]");
  });

  it("uses the two-widget phone content offset when all three header widgets are visible", () => {
    mockUseReactiveLocalStorage.mockReturnValue([true, vi.fn()]);
    mockUseCurtailmentPillData.mockReturnValue({ activeEvent: activeCurtailmentEvent });
    mockUseSchedulePillData.mockReturnValue(
      createSchedulePillData({
        pillSchedule: createPillSchedule(),
      }),
    );

    render(
      <MemoryRouter>
        <AppLayout>
          <div>Body content</div>
        </AppLayout>
      </MemoryRouter>,
    );

    expect(screen.getByText("Body content").parentElement).toHaveClass("phone:top-[calc(theme(spacing.1)*12+80px)]");
  });

  it("uses the single-widget phone content offset when one widget remains below the header", () => {
    mockUseReactiveLocalStorage.mockReturnValue([true, vi.fn()]);
    mockUseSchedulePillData.mockReturnValue(
      createSchedulePillData({
        pillSchedule: createPillSchedule(),
      }),
    );

    render(
      <MemoryRouter>
        <AppLayout>
          <div>Body content</div>
        </AppLayout>
      </MemoryRouter>,
    );

    expect(screen.getByText("Body content").parentElement).toHaveClass("phone:top-[calc(theme(spacing.1)*12+40px)]");
  });

  it("uses the three-widget phone content offset when the update indicator makes four widgets visible", () => {
    mockUseReactiveLocalStorage.mockReturnValue([true, vi.fn()]);
    mockUseCurtailmentPillData.mockReturnValue({ activeEvent: activeCurtailmentEvent });
    mockUseSchedulePillData.mockReturnValue(
      createSchedulePillData({
        pillSchedule: createPillSchedule(),
      }),
    );
    mockUseUpdateIndicator.mockReturnValue({ version: "v1.3.0", onClick: vi.fn() });

    render(
      <MemoryRouter>
        <AppLayout>
          <div>Body content</div>
        </AppLayout>
      </MemoryRouter>,
    );

    expect(screen.getByText("Body content").parentElement).toHaveClass("phone:top-[calc(theme(spacing.1)*12+120px)]");
  });

  it("uses the four-widget phone content offset when a firing alert makes five widgets visible", () => {
    mockUseReactiveLocalStorage.mockReturnValue([true, vi.fn()]);
    mockUseActiveAlertsPillData.mockReturnValue({
      groups: [{ key: "miner|offline" }],
      error: null,
      hasMore: false,
      hasVisiblePill: true,
    });
    mockUseCurtailmentPillData.mockReturnValue({ activeEvent: activeCurtailmentEvent });
    mockUseSchedulePillData.mockReturnValue(createSchedulePillData({ pillSchedule: createPillSchedule() }));
    mockUseUpdateIndicator.mockReturnValue({ version: "v1.3.0", onClick: vi.fn() });

    render(
      <MemoryRouter>
        <AppLayout>
          <div>Body content</div>
        </AppLayout>
      </MemoryRouter>,
    );

    // The alerts pill takes the inline slot, leaving four stacked pills that the three-row ladder would clip.
    expect(screen.getByText("Body content").parentElement).toHaveClass("phone:top-[calc(theme(spacing.1)*12+160px)]");
  });

  it("uses the five-widget phone content offset when six widgets are visible", () => {
    mockUseReactiveLocalStorage.mockReturnValue([true, vi.fn()]);
    mockUseActiveAlertsPillData.mockReturnValue({
      groups: [{ key: "miner|offline" }],
      error: null,
      hasMore: false,
      hasVisiblePill: true,
    });
    mockUseCurtailmentPillData.mockReturnValue({ activeEvent: activeCurtailmentEvent });
    mockUseSchedulePillData.mockReturnValue(createSchedulePillData({ pillSchedule: createPillSchedule() }));
    mockUseUpdateIndicator.mockReturnValue({ version: "v1.3.0", onClick: vi.fn() });
    mockUseFleetNodeUpgradeIndicator.mockReturnValue({ nodeCount: 1, onClick: vi.fn() });

    render(
      <MemoryRouter>
        <AppLayout>
          <div>Body content</div>
        </AppLayout>
      </MemoryRouter>,
    );

    expect(screen.getByText("Body content").parentElement).toHaveClass("phone:top-[calc(theme(spacing.1)*12+200px)]");
  });

  it("reserves six phone rows when Fleet Node upgrades and rollouts make all seven widgets visible", () => {
    mockUseReactiveLocalStorage.mockReturnValue([true, vi.fn()]);
    mockUseActiveAlertsPillData.mockReturnValue({
      groups: [{ key: "miner|offline" }],
      error: null,
      hasMore: false,
      hasVisiblePill: true,
    });
    mockUseCurtailmentPillData.mockReturnValue({ activeEvent: activeCurtailmentEvent });
    mockUseSchedulePillData.mockReturnValue(createSchedulePillData({ pillSchedule: createPillSchedule() }));
    mockUseUpdateIndicator.mockReturnValue({ version: "v1.3.0", onClick: vi.fn() });
    mockUseFleetNodeUpgradeIndicator.mockReturnValue({ nodeCount: 1, onClick: vi.fn() });
    mockUseRolloutPillData.mockReturnValue({ activeRollouts: [{ id: 1n }], hasVisiblePill: true });

    render(
      <MemoryRouter>
        <AppLayout>
          <div>Body content</div>
        </AppLayout>
      </MemoryRouter>,
    );

    expect(screen.getByText("Body content").parentElement).toHaveClass("phone:top-[calc(theme(spacing.1)*12+240px)]");
    expect(mockUseRolloutPillData).toHaveBeenCalledWith({ enabled: true });
  });

  it("disables update, Fleet Node, alert and rollout polling when the route hides the shell header", () => {
    render(
      <MemoryRouter>
        <AppLayout hideShellHeader>
          <div>Body content</div>
        </AppLayout>
      </MemoryRouter>,
    );

    expect(mockUseUpdateIndicator).toHaveBeenCalledWith({ enabled: false });
    expect(mockUseFleetNodeUpgradeIndicator).toHaveBeenCalledWith({ enabled: false });
    expect(mockUseActiveAlertsPillData).toHaveBeenCalledWith({ enabled: false });
    expect(mockUseRolloutPillData).toHaveBeenCalledWith({ enabled: false });
  });

  it("offsets the phone content for a firing alert so the pill has a row", () => {
    mockUseActiveAlertsPillData.mockReturnValue({
      groups: [{ key: "miner|offline" }],
      error: null,
      hasMore: false,
      hasVisiblePill: true,
    });
    mockUseSchedulePillData.mockReturnValue(createSchedulePillData({ pillSchedule: createPillSchedule() }));

    render(
      <MemoryRouter>
        <AppLayout>
          <div>Body content</div>
        </AppLayout>
      </MemoryRouter>,
    );

    // The alerts pill takes the inline slot, pushing the schedule pill into a row of its own.
    expect(screen.getByText("Body content").parentElement).toHaveClass("phone:top-[calc(theme(spacing.1)*12+40px)]");
  });

  it("keeps the base phone content offset when the only curtailment widget fits inline", () => {
    mockUseCurtailmentPillData.mockReturnValue({ activeEvent: activeCurtailmentEvent });

    render(
      <MemoryRouter>
        <AppLayout>
          <div>Body content</div>
        </AppLayout>
      </MemoryRouter>,
    );

    expect(screen.getByText("Body content").parentElement).toHaveClass("phone:top-[calc(theme(spacing.1)*12)]");
  });

  it("does not offset the phone content for active curtailment without read permission", () => {
    vi.mocked(useHasPermission).mockReturnValue(false);
    mockUseCurtailmentPillData.mockReturnValue({ activeEvent: activeCurtailmentEvent });

    render(
      <MemoryRouter>
        <AppLayout>
          <div>Body content</div>
        </AppLayout>
      </MemoryRouter>,
    );

    expect(screen.getByText("Body content").parentElement).toHaveClass("phone:top-[calc(theme(spacing.1)*12)]");
  });
});
