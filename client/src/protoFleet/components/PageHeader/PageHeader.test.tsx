import { MemoryRouter } from "react-router-dom";
import { render, screen, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import userEvent from "@testing-library/user-event";
import PageHeader from "./PageHeader";
import type { UseActiveAlertsPillDataResult } from "./useActiveAlertsPillData";
import type { UseSchedulePillDataResult } from "./useSchedulePillData";
import { SiteSchema, type SiteWithCounts, SiteWithCountsSchema } from "@/protoFleet/api/generated/sites/v1/sites_pb";
import type { ScheduleListItem } from "@/protoFleet/api/useScheduleApi";
import type { ActiveAlertGroup } from "@/protoFleet/features/alerts/types";
import { activeRigRollout } from "@/protoFleet/features/settings/components/ReleaseChannels/ReleaseChannels.fixtures";
import { siteFilterFromActive } from "@/protoFleet/routing/siteFilter";
import { SiteScopeProvider } from "@/protoFleet/routing/siteScope";
import { useHasPermission } from "@/protoFleet/store";
import { DEFAULT_ACTIVE_SITE } from "@/protoFleet/store/types/activeSite";
import { useFleetStore } from "@/protoFleet/store/useFleetStore";

const mockUseWindowDimensions = vi.fn();
const mockUseReactiveLocalStorage = vi.fn();
const mockCurtailmentPill = vi.fn();
const mockListSites = vi.fn();

vi.mock("./CurtailmentPill", () => ({
  default: (props: { detailsPath?: string }) => {
    mockCurtailmentPill(props);
    return <div>Curtailment pill</div>;
  },
}));

vi.mock("./SchedulePill", () => ({
  __esModule: true,
  default: ({ pillSchedule }: { pillSchedule: { name: string } }) => <div>{pillSchedule.name}</div>,
}));

vi.mock("./ActiveAlertsPill", () => ({
  __esModule: true,
  default: ({
    groups,
    onSelectGroup,
  }: {
    groups: ActiveAlertGroup[];
    onSelectGroup: (g: ActiveAlertGroup) => void;
  }) => (
    <div>
      Active alerts pill ({groups.length})
      <button type="button" onClick={() => onSelectGroup(groups[0])}>
        Drill in
      </button>
    </div>
  ),
}));

vi.mock("@/protoFleet/features/alerts/components/AlertInstancesModal", () => ({
  __esModule: true,
  default: ({ group }: { group: ActiveAlertGroup }) => <div>Instances of {group.alert_name}</div>,
}));

vi.mock("@/protoFleet/api/sites", () => ({
  useSites: () => ({
    listSites: mockListSites,
  }),
  // SitePicker imports these; stubs keep the picker from throwing.
  buildKnownSiteIds: () => new Set<string>(),
  buildSiteSlugById: () => new Map<string, string>(),
}));

// PageHeader reads the catalog from the shell-level SitesProvider; the fetch
// itself is the provider's job (covered by its own tests). Drive the context
// directly so these tests focus on header/picker rendering.
const sitesCtx = vi.hoisted(() => ({
  current: {
    sites: [] as SiteWithCounts[] | undefined,
    sitesError: null as string | null,
    sitesLoaded: false,
    sitesSettled: false,
    sitesPermissionDenied: false,
    siteCatalogAccessGranted: false,
    refetchSites: vi.fn(),
  },
}));
vi.mock("@/protoFleet/api/SitesContext", () => ({
  useSitesContext: () => sitesCtx.current,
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

vi.mock("@/shared/assets/icons", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/shared/assets/icons")>();
  return {
    ...actual,
    // Override the menu button; the SitePicker trigger + Modal pull in other
    // icons (ChevronDown, Dismiss, …) which stay real via the spread above.
    Menu: ({ ariaLabel, testId }: { ariaLabel?: string; testId?: string }) => (
      <button aria-label={ariaLabel} data-testid={testId}>
        menu
      </button>
    ),
  };
});
const createPillSchedule = (name: string): ScheduleListItem =>
  ({
    id: "1",
    priority: 1,
    name,
    targetSummary: "Applies to all miners",
    scheduleSummary: "Weekdays · 10:00 PM",
    nextRunSummary: "Runs tomorrow at 10:00 PM",
    action: "sleep",
    status: "active",
    createdBy: "Review",
    rawSchedule: {},
  }) as ScheduleListItem;

const createSchedulePillData = (overrides: Partial<UseSchedulePillDataResult> = {}): UseSchedulePillDataResult => ({
  hasVisibleSchedules: false,
  pillSchedule: null,
  sections: [],
  pendingScheduleId: null,
  onToggleScheduleStatus: vi.fn(),
  ...overrides,
});

const createActiveAlertsPillData = (
  overrides: Partial<UseActiveAlertsPillDataResult> = {},
): UseActiveAlertsPillDataResult => {
  const groups = overrides.groups ?? [];

  return {
    error: null,
    hasMore: false,
    ...overrides,
    groups,
    hasVisiblePill: groups.length > 0,
  };
};

describe("PageHeader", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockListSites.mockReturnValue(undefined);
    sitesCtx.current = {
      sites: [],
      sitesError: null,
      sitesLoaded: true,
      sitesSettled: true,
      sitesPermissionDenied: false,
      siteCatalogAccessGranted: true,
      refetchSites: vi.fn(),
    };
    mockUseWindowDimensions.mockReturnValue({
      width: 375,
      isPhone: true,
      isTablet: false,
    });
    mockUseReactiveLocalStorage.mockReturnValue([false, vi.fn()]);
    vi.mocked(useHasPermission).mockReturnValue(true);
    useFleetStore.setState((state) => {
      state.ui.activeSite = DEFAULT_ACTIVE_SITE;
    });
  });

  it.each(["/settings/network", "/settings/schedules"])(
    "clears a deleted site selection with an empty header on %s",
    (path) => {
      mockUseWindowDimensions.mockReturnValue({ isPhone: false, isDesktop: true });
      useFleetStore.getState().ui.setActiveSite({ kind: "site", id: "99", slug: "deleted" });
      render(
        <MemoryRouter initialEntries={[path]}>
          <PageHeader schedulePillData={createSchedulePillData()} />
        </MemoryRouter>,
      );
      expect(screen.queryByTestId("page-header-content")).not.toBeInTheDocument();
      expect(useFleetStore.getState().ui.activeSite).toEqual(DEFAULT_ACTIVE_SITE);
      expect(siteFilterFromActive(useFleetStore.getState().ui.activeSite)).toEqual({
        siteIds: [],
        includeUnassigned: false,
      });
    },
  );

  it.each(["loading", "error", "permission denied"])("preserves the saved site when the catalog is %s", (state) => {
    mockUseWindowDimensions.mockReturnValue({ isPhone: false, isDesktop: true });
    if (state === "loading") sitesCtx.current.sites = undefined;
    if (state === "error") sitesCtx.current.sitesError = "Sites unavailable";
    if (state === "permission denied") vi.mocked(useHasPermission).mockReturnValue(false);
    const selectedSite = { kind: "site", id: "99", slug: "saved" } as const;
    useFleetStore.getState().ui.setActiveSite(selectedSite);
    render(
      <MemoryRouter initialEntries={["/settings/network"]}>
        <PageHeader schedulePillData={createSchedulePillData()} />
      </MemoryRouter>,
    );
    expect(useFleetStore.getState().ui.activeSite).toEqual(selectedSite);
  });

  it("omits the empty desktop header row", () => {
    mockUseWindowDimensions.mockReturnValue({ isPhone: false, isDesktop: true });
    render(
      <MemoryRouter initialEntries={["/dashboard"]}>
        <PageHeader schedulePillData={createSchedulePillData()} />
      </MemoryRouter>,
    );
    expect(screen.queryByTestId("page-header-content")).not.toBeInTheDocument();
  });

  it.each([{ isPhone: true }, { isPhone: false, isTablet: true }, { isPhone: false, isLaptop: true }])(
    "offers a menu trigger only when there is no persistent rail: %o",
    (dimensions) => {
      mockUseWindowDimensions.mockReturnValue(dimensions);
      render(
        <MemoryRouter>
          <PageHeader schedulePillData={createSchedulePillData()} />
        </MemoryRouter>,
      );
      if (dimensions.isPhone) {
        expect(screen.getByRole("button", { name: "Open navigation menu" })).toBeVisible();
      } else {
        expect(screen.queryByRole("button", { name: "Open navigation menu" })).not.toBeInTheDocument();
      }
    },
  );

  it("shows the phone header widget when schedules are available even if setup is not dismissed", () => {
    const schedulePillData = createSchedulePillData({
      hasVisibleSchedules: true,
      pillSchedule: createPillSchedule("Night reboot"),
    });

    render(
      <MemoryRouter>
        <PageHeader schedulePillData={schedulePillData} />
      </MemoryRouter>,
    );

    expect(screen.getByText("Night reboot")).toBeVisible();
  });

  it("places the first phone widget in the top row and stacks the remaining widgets", () => {
    mockUseReactiveLocalStorage.mockReturnValue([true, vi.fn()]);
    const schedulePillData = createSchedulePillData({
      hasVisibleSchedules: true,
      pillSchedule: createPillSchedule("Night reboot"),
    });

    render(
      <MemoryRouter>
        <PageHeader
          schedulePillData={schedulePillData}
          activeCurtailmentEvent={{
            reason: "Grid peak call",
            state: "curtailing",
            scopeLabel: "Whole fleet",
            selectedMiners: 48,
            estimatedReductionKw: 126.4,
            targetMetricsAvailable: true,
          }}
        />
      </MemoryRouter>,
    );

    const inlineWidgets = screen.getByTestId("page-header-inline-widgets");
    const mobileWidgets = screen.getByTestId("page-header-mobile-widgets");

    expect(screen.getByTestId("page-header-content")).toHaveClass(
      "grid",
      "grid-cols-[minmax(0,1fr)_minmax(0,min(15rem,45vw))]",
    );
    expect(screen.getByTestId("page-header-location-area")).toHaveClass("min-w-0");
    expect(screen.getByTestId("page-header-location-area")).not.toHaveClass("flex-1");
    expect(screen.getByTestId("page-header-selector-area")).toHaveClass("min-w-0", "flex-1");
    expect(within(inlineWidgets).getByText("Curtailment pill")).toBeVisible();
    expect(inlineWidgets).toHaveClass("min-w-0", "overflow-hidden");
    expect(inlineWidgets).not.toHaveClass("ml-3");
    expect(inlineWidgets).not.toHaveClass("shrink-0");
    expect(within(mobileWidgets).queryByText("Curtailment pill")).not.toBeInTheDocument();
    expect(within(mobileWidgets).getByText("Night reboot")).toBeVisible();
    expect(within(mobileWidgets).getByText("Continue setup")).toBeVisible();
    expect(mobileWidgets).toHaveClass("flex-col", "items-end", "gap-2");
    expect(mobileWidgets).not.toHaveClass("gap-3");
    expect(screen.getByTestId("phone-header-widget-row")).toHaveClass("h-[80px]");
  });

  it("constrains the setup button when it is the inline phone widget", () => {
    mockUseReactiveLocalStorage.mockReturnValue([true, vi.fn()]);

    render(
      <MemoryRouter>
        <PageHeader schedulePillData={createSchedulePillData()} />
      </MemoryRouter>,
    );

    const inlineWidgets = screen.getByTestId("page-header-inline-widgets");
    const setupButton = within(inlineWidgets).getByRole("button", { name: "Continue setup" });
    const setupLabel = within(setupButton).getByText("Continue setup");

    expect(setupButton).toHaveClass("min-w-0", "max-w-full", "overflow-hidden");
    expect(setupLabel).toHaveClass("truncate");
    expect(screen.queryByTestId("phone-header-widget-row")).not.toBeInTheDocument();
  });

  it("keeps alerts inline and gives the other six widgets space when upgrades and rollouts coexist", () => {
    mockUseReactiveLocalStorage.mockReturnValue([true, vi.fn()]);

    render(
      <MemoryRouter>
        <PageHeader
          activeAlertsPillData={createActiveAlertsPillData({ groups: [{ key: "miner|offline" } as ActiveAlertGroup] })}
          activeCurtailmentEvent={{
            reason: "Grid peak call",
            state: "curtailing",
            scopeLabel: "Whole fleet",
            selectedMiners: 48,
            estimatedReductionKw: 126.4,
            targetMetricsAvailable: true,
          }}
          fleetNodeUpgradePill={{ nodeCount: 1, required: false, onClick: vi.fn() }}
          rolloutPillData={{ activeRollouts: [activeRigRollout], hasVisiblePill: true }}
          schedulePillData={createSchedulePillData({
            hasVisibleSchedules: true,
            pillSchedule: createPillSchedule("Night reboot"),
          })}
          updatePill={{ version: "v1.3.0", onClick: vi.fn() }}
        />
      </MemoryRouter>,
    );

    const inlineWidgets = screen.getByTestId("page-header-inline-widgets");
    expect(within(inlineWidgets).getByText("Active alerts pill (1)")).toBeVisible();
    const mobileWidgets = screen.getByTestId("page-header-mobile-widgets");
    const widgetContents = [
      within(mobileWidgets).getByRole("button", {
        name: "Open node settings for 1 Fleet Node with upgrades recommended",
      }),
      within(mobileWidgets).getByText("Curtailment pill"),
      within(mobileWidgets).getByText("Night reboot"),
      within(mobileWidgets).getByRole("button", {
        name: "Firmware update in progress. View ongoing firmware updates",
      }),
      within(mobileWidgets).getByRole("button", { name: "Open update settings for v1.3.0" }),
      within(mobileWidgets).getByRole("button", { name: "Continue setup" }),
    ];
    expect(mobileWidgets.children).toHaveLength(6);
    widgetContents.forEach((widget, index) => {
      expect(widget).toBeVisible();
      if (index > 0) {
        expect(
          widgetContents[index - 1].compareDocumentPosition(widget) & Node.DOCUMENT_POSITION_FOLLOWING,
        ).toBeTruthy();
      }
    });
    expect(screen.getByTestId("phone-header-widget-row")).toHaveClass("h-[240px]");
  });

  it("places the update pill to the left of Continue setup on desktop", () => {
    mockUseWindowDimensions.mockReturnValue({
      isPhone: false,
      isTablet: false,
    });
    mockUseReactiveLocalStorage.mockReturnValue([true, vi.fn()]);

    render(
      <MemoryRouter>
        <PageHeader schedulePillData={createSchedulePillData()} updatePill={{ version: "v1.3.0", onClick: vi.fn() }} />
      </MemoryRouter>,
    );

    const widgets = screen.getByTestId("page-header-desktop-widgets");
    const updateButton = within(widgets).getByRole("button", { name: "Open update settings for v1.3.0" });
    const setupButton = within(widgets).getByRole("button", { name: "Continue setup" });

    expect(updateButton).toHaveTextContent("Update available");
    expect(updateButton.querySelector(".bg-intent-info-fill")).not.toBeNull();
    expect(updateButton.compareDocumentPosition(setupButton) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("shows the Fleet Node upgrade pill before routine header widgets", async () => {
    mockUseWindowDimensions.mockReturnValue({
      isPhone: false,
      isTablet: false,
    });
    const onClick = vi.fn();

    render(
      <MemoryRouter>
        <PageHeader
          schedulePillData={createSchedulePillData({
            hasVisibleSchedules: true,
            pillSchedule: createPillSchedule("Night reboot"),
          })}
          fleetNodeUpgradePill={{ nodeCount: 2, required: false, onClick }}
        />
      </MemoryRouter>,
    );

    const widgets = screen.getByTestId("page-header-desktop-widgets");
    const upgradeButton = within(widgets).getByRole("button", {
      name: "Open node settings for 2 Fleet Nodes with upgrades recommended",
    });
    const schedulePill = within(widgets).getByText("Night reboot");

    expect(upgradeButton).toHaveTextContent("2 Fleet Node upgrades recommended");
    expect(within(upgradeButton).getByTestId("alert-icon")).toHaveClass("text-intent-warning-fill");
    expect(upgradeButton.compareDocumentPosition(schedulePill) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

    await userEvent.click(upgradeButton);
    expect(onClick).toHaveBeenCalledOnce();
  });

  it("uses singular copy for one incompatible Fleet Node", () => {
    mockUseWindowDimensions.mockReturnValue({ isPhone: false, isTablet: false });

    render(
      <MemoryRouter>
        <PageHeader
          schedulePillData={createSchedulePillData()}
          fleetNodeUpgradePill={{ nodeCount: 1, required: true, onClick: vi.fn() }}
        />
      </MemoryRouter>,
    );

    const button = screen.getByRole("button", { name: "Open node settings for 1 Fleet Node with upgrades required" });
    expect(button).toHaveTextContent("Fleet Node upgrade required");
    expect(within(button).getByTestId("alert-icon")).toHaveClass("text-intent-critical-fill");
  });

  it("leads the desktop widgets with the active alerts pill", () => {
    mockUseWindowDimensions.mockReturnValue({
      isPhone: false,
      isTablet: false,
    });

    render(
      <MemoryRouter>
        <PageHeader
          schedulePillData={createSchedulePillData({
            hasVisibleSchedules: true,
            pillSchedule: createPillSchedule("Night reboot"),
          })}
          activeAlertsPillData={createActiveAlertsPillData({ groups: [{ key: "miner|offline" } as ActiveAlertGroup] })}
        />
      </MemoryRouter>,
    );

    const widgets = screen.getByTestId("page-header-desktop-widgets");
    const alertsPill = within(widgets).getByText("Active alerts pill (1)");
    const schedulePill = within(widgets).getByText("Night reboot");

    expect(alertsPill.compareDocumentPosition(schedulePill) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("opens the drill-in it owns, so hiding the pill cannot tear the modal down mid-read", async () => {
    mockUseWindowDimensions.mockReturnValue({
      isPhone: false,
      isTablet: false,
    });
    const group = { key: "miner|offline", alert_name: "Miner Offline" } as ActiveAlertGroup;

    const { rerender } = render(
      <MemoryRouter>
        <PageHeader
          schedulePillData={createSchedulePillData()}
          activeAlertsPillData={createActiveAlertsPillData({ groups: [group] })}
        />
      </MemoryRouter>,
    );
    await userEvent.click(screen.getByRole("button", { name: "Drill in" }));

    expect(screen.getByText("Instances of Miner Offline")).toBeInTheDocument();

    // The poll clears the last firing alert mid-read, so the header stops rendering the pill it was opened from.
    rerender(
      <MemoryRouter>
        <PageHeader schedulePillData={createSchedulePillData()} activeAlertsPillData={createActiveAlertsPillData()} />
      </MemoryRouter>,
    );

    expect(screen.queryByText(/Active alerts pill/)).not.toBeInTheDocument();
    expect(screen.queryByTestId("page-header-content")).not.toBeInTheDocument();
    expect(screen.getByText("Instances of Miner Offline")).toBeInTheDocument();
  });

  it("keeps the alerts pill out of the header when nothing is firing", () => {
    mockUseWindowDimensions.mockReturnValue({
      isPhone: false,
      isTablet: false,
    });

    render(
      <MemoryRouter>
        <PageHeader schedulePillData={createSchedulePillData()} activeAlertsPillData={createActiveAlertsPillData()} />
      </MemoryRouter>,
    );

    expect(screen.queryByText(/Active alerts pill/)).not.toBeInTheDocument();
  });

  it("keeps the phone widget row hidden when neither setup nor schedules need space", () => {
    render(
      <MemoryRouter>
        <PageHeader schedulePillData={createSchedulePillData()} />
      </MemoryRouter>,
    );

    expect(screen.queryByText("Continue setup")).not.toBeInTheDocument();
    expect(screen.queryByText("Night reboot")).not.toBeInTheDocument();
  });

  it("links the curtailment pill to the Energy page", () => {
    mockUseWindowDimensions.mockReturnValue({
      isPhone: false,
      isTablet: false,
    });

    render(
      <MemoryRouter>
        <PageHeader
          schedulePillData={createSchedulePillData()}
          activeCurtailmentEvent={{
            reason: "Grid peak call",
            state: "curtailing",
            scopeLabel: "Whole fleet",
            selectedMiners: 48,
            estimatedReductionKw: 126.4,
            targetMetricsAvailable: true,
          }}
        />
      </MemoryRouter>,
    );

    expect(mockCurtailmentPill).toHaveBeenCalledWith(expect.objectContaining({ detailsPath: "/energy" }));
  });

  it("preserves site scope for the curtailment pill Energy link", () => {
    mockUseWindowDimensions.mockReturnValue({
      isPhone: false,
      isTablet: false,
    });

    render(
      <MemoryRouter initialEntries={["/north/fleet/miners"]}>
        <SiteScopeProvider value={{ kind: "site", id: "7", slug: "north" }}>
          <PageHeader
            schedulePillData={createSchedulePillData()}
            activeCurtailmentEvent={{
              reason: "Grid peak call",
              state: "curtailing",
              scopeLabel: "Whole fleet",
              selectedMiners: 48,
              estimatedReductionKw: 126.4,
              targetMetricsAvailable: true,
            }}
          />
        </SiteScopeProvider>
      </MemoryRouter>,
    );

    expect(mockCurtailmentPill).toHaveBeenCalledWith(expect.objectContaining({ detailsPath: "/north/energy" }));
  });

  it("uses stored site scope for the curtailment pill Energy link outside scoped routes", () => {
    mockUseWindowDimensions.mockReturnValue({
      isPhone: false,
      isTablet: false,
    });
    useFleetStore.setState((state) => {
      state.ui.activeSite = { kind: "site", id: "7", slug: "north" };
    });

    render(
      <MemoryRouter initialEntries={["/settings/network"]}>
        <PageHeader
          schedulePillData={createSchedulePillData()}
          activeCurtailmentEvent={{
            reason: "Grid peak call",
            state: "curtailing",
            scopeLabel: "Whole fleet",
            selectedMiners: 48,
            estimatedReductionKw: 126.4,
            targetMetricsAvailable: true,
          }}
        />
      </MemoryRouter>,
    );

    expect(mockCurtailmentPill).toHaveBeenCalledWith(expect.objectContaining({ detailsPath: "/north/energy" }));
  });

  it("hides the curtailment pill without curtailment read permission", () => {
    vi.mocked(useHasPermission).mockReturnValue(false);
    mockUseWindowDimensions.mockReturnValue({
      isPhone: false,
      isTablet: false,
    });

    render(
      <MemoryRouter>
        <PageHeader
          schedulePillData={createSchedulePillData()}
          activeCurtailmentEvent={{
            reason: "Grid peak call",
            state: "curtailing",
            scopeLabel: "Whole fleet",
            selectedMiners: 48,
            estimatedReductionKw: 126.4,
            targetMetricsAvailable: true,
          }}
        />
      </MemoryRouter>,
    );

    expect(useHasPermission).toHaveBeenCalledWith("curtailment:read");
    expect(screen.queryByText("Curtailment pill")).not.toBeInTheDocument();
    expect(mockCurtailmentPill).not.toHaveBeenCalled();
  });

  it("hides the SitePicker without site read permission", () => {
    vi.mocked(useHasPermission).mockImplementation((permission) => permission !== "site:read");

    render(
      <MemoryRouter>
        <PageHeader schedulePillData={createSchedulePillData()} />
      </MemoryRouter>,
    );

    expect(useHasPermission).toHaveBeenCalledWith("site:read");
    expect(screen.queryByTestId("site-picker-trigger")).not.toBeInTheDocument();
    expect(screen.queryByTestId("site-picker-error")).not.toBeInTheDocument();
  });

  it("renders the SitePicker from the shared catalog when the user has site read permission", () => {
    vi.mocked(useHasPermission).mockReturnValue(true);
    mockUseWindowDimensions.mockReturnValue({ isPhone: false, isTablet: false });
    sitesCtx.current = {
      ...sitesCtx.current,
      sites: [
        create(SiteWithCountsSchema, {
          site: create(SiteSchema, { id: 7n, name: "Austin", slug: "austin" }),
        }),
      ],
    };

    render(
      <MemoryRouter>
        <PageHeader schedulePillData={createSchedulePillData()} />
      </MemoryRouter>,
    );

    expect(screen.getByTestId("site-picker-trigger")).toBeInTheDocument();
  });
});
