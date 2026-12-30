import { MemoryRouter } from "react-router-dom";
import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { POLL_INTERVAL_MS } from "./constants";
import Fleet from "./Fleet";
import useAuthNeededMiners from "@/protoFleet/api/useAuthNeededMiners";
import useExportMinerListCsv from "@/protoFleet/api/useExportMinerListCsv";
import { useTankFilterOptions } from "@/protoFleet/api/useTankFilterOptions";
import { SiteScopeProvider } from "@/protoFleet/routing/siteScope";
import { useFleetStore } from "@/protoFleet/store/useFleetStore";

const {
  mockMinerList,
  mockExportCsv,
  mockRefetchAuthNeededMiners,
  mockRefetchErrors,
  mockListAllBuildings,
  mockUseHasPermission,
  mockNotifyMinersChanged,
  mockFleetOutletContext,
} = vi.hoisted(() => ({
  mockExportCsv: vi.fn(),
  mockMinerList: vi.fn(() => <div data-testid="miner-list">MinerList</div>),
  mockRefetchAuthNeededMiners: vi.fn(),
  mockRefetchErrors: vi.fn(),
  mockListAllBuildings: vi.fn(),
  mockUseHasPermission: vi.fn((_permission: string) => true),
  mockNotifyMinersChanged: vi.fn(),
  mockFleetOutletContext: {
    sites: [],
    sitesError: null,
    sitesLoaded: true,
    siteCatalogAccessGranted: true,
    refetchSites: vi.fn(),
    notifyPairingCompleted: vi.fn(),
    notifyMinersChanged: vi.fn(),
    minersChangedAt: 0,
    publishViewFilterContext: vi.fn(),
  },
}));

vi.mock("@/protoFleet/api/useExportMinerListCsv", () => ({
  default: vi.fn(() => ({ exportCsv: mockExportCsv, isExportingCsv: false })),
}));

vi.mock("@/protoFleet/api/useContainerFilterOptions", () => ({ useContainerFilterOptions: () => [] }));
vi.mock("@/protoFleet/api/useTankFilterOptions", () => ({
  useTankFilterOptions: vi.fn(() => [{ id: "7", label: "CT1 T1 · North" }]),
}));

vi.mock("@/protoFleet/features/poolConfigurations/usePoolConfigurationFilterOptions", () => ({
  usePoolConfigurationFilterOptions: (enabled: boolean) =>
    enabled && mockUseHasPermission("pool:read") ? [] : undefined,
}));

// Mock all dependencies
vi.mock("@/protoFleet/api/useFleet", () => ({
  default: vi.fn(() => ({
    minerIds: [],
    totalMiners: 0,
    availableModels: [],
    availableFirmwareVersions: [],
    currentPage: 0,
    hasPreviousPage: false,
    isInitialLoad: false,
    hasMore: false,
    hasInitialLoadCompleted: false,
    isLoading: false,
    loadMore: vi.fn(),
    goToNextPage: vi.fn(),
    goToPrevPage: vi.fn(),
    refetch: vi.fn(),
    refreshCurrentPage: vi.fn(),
    updateMinerWorkerName: vi.fn(),
    mergeMiners: vi.fn(),
  })),
}));

vi.mock("@/protoFleet/store", () => ({
  useAuthErrors: vi.fn(() => ({ handleAuthErrors: vi.fn() })),
  useTemperatureUnit: vi.fn(() => "C"),
  useBatchStateVersion: vi.fn(() => 0),
  useStartBatchOperation: vi.fn(() => vi.fn()),
  useCompleteBatchOperation: vi.fn(() => vi.fn()),
  useRemoveDevicesFromBatch: vi.fn(() => vi.fn()),
  useCleanupStaleBatches: vi.fn(() => vi.fn()),
  usePermissions: () => ["site:read", "fleet:read", "miner:read"].filter(mockUseHasPermission),
  useHasPermission: mockUseHasPermission,
  getActiveBatches: vi.fn(() => []),
  getAllBatches: vi.fn(() => []),
}));

vi.mock("@/protoFleet/api/buildings", () => ({
  useBuildings: vi.fn(() => ({
    listAllBuildings: mockListAllBuildings,
  })),
}));

vi.mock("@/protoFleet/api/useDeviceSets", () => ({
  useDeviceSets: vi.fn(() => ({
    listGroups: vi.fn(),
    listRacks: vi.fn(),
  })),
}));

vi.mock("@/protoFleet/api/useAuthNeededMiners", () => ({
  default: vi.fn(() => ({
    totalMiners: 0,
    refetch: mockRefetchAuthNeededMiners,
    hasInitialLoadCompleted: true,
    isLoading: false,
  })),
}));

vi.mock("@/protoFleet/api/useDeviceErrors", () => ({
  useDeviceErrors: vi.fn(() => ({ refetch: mockRefetchErrors })),
}));

vi.mock("@/protoFleet/features/fleetManagement/components/MinerList", () => ({
  default: mockMinerList,
}));

// Fleet now reads pairing/refetch coordination from FleetLayout's outlet
// context; stub the hook so the component can mount without a real layout.
vi.mock("@/protoFleet/features/fleetManagement/components/FleetLayout", () => ({
  useFleetOutletContext: () => mockFleetOutletContext,
}));

vi.mock("@/protoFleet/features/onboarding/components/Miners", () => ({
  default: () => <div data-testid="miners">Miners</div>,
}));

const createFleetMock = (overrides: Record<string, unknown> = {}) => ({
  minerIds: [] as string[],
  miners: {},
  totalMiners: 0,
  hasMore: false,
  hasInitialLoadCompleted: false,
  isLoading: false,
  refetch: vi.fn() as () => void,
  refreshCurrentPage: vi.fn() as () => void,
  loadMore: vi.fn() as () => void,
  availableModels: [] as string[],
  availableFirmwareVersions: [] as string[],
  currentPage: 0,
  hasPreviousPage: false,
  goToNextPage: vi.fn() as () => void,
  goToPrevPage: vi.fn() as () => void,
  updateMinerWorkerName: vi.fn() as (deviceIdentifier: string, workerName: string) => void,
  mergeMiners: vi.fn(),
  ...overrides,
});

// Helper to render Fleet with Router context
const renderFleet = (url = "/") => {
  return render(
    <MemoryRouter initialEntries={[url]}>
      <Fleet />
    </MemoryRouter>,
  );
};

describe("Fleet - Polling", () => {
  let mockRefreshCurrentPage: ReturnType<typeof vi.fn>;

  beforeEach(async () => {
    vi.resetModules();
    vi.clearAllMocks();
    vi.useFakeTimers();
    Object.assign(mockFleetOutletContext, {
      sites: [],
      sitesError: null,
      sitesLoaded: true,
      siteCatalogAccessGranted: true,
      notifyMinersChanged: mockNotifyMinersChanged,
      minersChangedAt: 0,
    });

    mockRefreshCurrentPage = vi.fn();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("zeros the export count and blocks CSV when path and filter sites do not intersect", async () => {
    const useFleetModule = await import("@/protoFleet/api/useFleet");
    vi.mocked(useFleetModule.default).mockReturnValue(
      createFleetMock({
        inventoryItems: [],
        inventoryMinerCount: 25,
        totalMiners: 25,
        hasInitialLoadCompleted: true,
      }),
    );
    mockFleetOutletContext.siteCatalogAccessGranted = false;
    render(
      <MemoryRouter initialEntries={["/north/fleet/miners?site=2"]}>
        <SiteScopeProvider value={{ kind: "site", id: "1", slug: "north" }}>
          <Fleet />
        </SiteScopeProvider>
      </MemoryRouter>,
    );
    const calls = mockMinerList.mock.calls as unknown as Array<
      [{ inventoryMinerCount: number; totalMiners: number; onExportCsv: () => void }]
    >;
    const props = calls[calls.length - 1][0];
    expect(props.inventoryMinerCount).toBe(0);
    expect(props.totalMiners).toBe(0);
    props.onExportCsv();
    expect(mockExportCsv).not.toHaveBeenCalled();
    expect(useExportMinerListCsv).toHaveBeenLastCalledWith({ filter: undefined, enabled: false });
  });

  it("allows action refreshes during loading but stops them after leaving Fleet", async () => {
    const useFleetModule = await import("@/protoFleet/api/useFleet");
    vi.mocked(useFleetModule.default).mockReturnValue(createFleetMock({ hasInitialLoadCompleted: false }));
    const { unmount } = renderFleet();
    const calls = mockMinerList.mock.calls as unknown as Array<[{ loading: boolean; onRefetchMiners: () => void }]>;
    const props = calls[calls.length - 1][0];
    expect(props.loading).toBe(true);
    props.onRefetchMiners();
    expect(mockNotifyMinersChanged).toHaveBeenCalledOnce();
    unmount();
    props.onRefetchMiners();
    expect(mockNotifyMinersChanged).toHaveBeenCalledOnce();
  });

  it("should setup polling interval after initial load completes", async () => {
    const useFleetModule = await import("@/protoFleet/api/useFleet");

    vi.mocked(useFleetModule.default).mockReturnValue(
      createFleetMock({
        minerIds: ["miner1"],
        totalMiners: 1,
        hasInitialLoadCompleted: true,
        refreshCurrentPage: mockRefreshCurrentPage as () => void,
        currentPage: 1,
      }),
    );

    renderFleet();

    // Advance time by poll interval
    vi.advanceTimersByTime(POLL_INTERVAL_MS);

    expect(mockRefreshCurrentPage).toHaveBeenCalled();
  });

  it("should not poll before initial load completes", async () => {
    const useFleetModule = await import("@/protoFleet/api/useFleet");

    vi.mocked(useFleetModule.default).mockReturnValue(
      createFleetMock({
        refreshCurrentPage: mockRefreshCurrentPage as () => void,
        currentPage: 1,
      }),
    );

    renderFleet();

    // Advance time by poll interval
    vi.advanceTimersByTime(POLL_INTERVAL_MS);

    expect(mockRefreshCurrentPage).not.toHaveBeenCalled();
  });

  it("should poll repeatedly at the configured interval", async () => {
    const useFleetModule = await import("@/protoFleet/api/useFleet");

    vi.mocked(useFleetModule.default).mockReturnValue(
      createFleetMock({
        minerIds: ["miner1"],
        totalMiners: 1,
        hasInitialLoadCompleted: true,
        refreshCurrentPage: mockRefreshCurrentPage as () => void,
        currentPage: 1,
      }),
    );

    renderFleet();

    // First poll
    vi.advanceTimersByTime(POLL_INTERVAL_MS);
    const callsAfterFirst = mockRefreshCurrentPage.mock.calls.length;
    expect(callsAfterFirst).toBeGreaterThan(0);

    // Second poll
    vi.advanceTimersByTime(POLL_INTERVAL_MS);
    expect(mockRefreshCurrentPage.mock.calls.length).toBeGreaterThan(callsAfterFirst);
  });

  it("should cleanup polling interval on unmount", async () => {
    const useFleetModule = await import("@/protoFleet/api/useFleet");

    vi.mocked(useFleetModule.default).mockReturnValue(
      createFleetMock({
        minerIds: ["miner1"],
        totalMiners: 1,
        hasInitialLoadCompleted: true,
        refreshCurrentPage: mockRefreshCurrentPage as () => void,
        currentPage: 1,
      }),
    );

    const { unmount } = renderFleet();

    vi.advanceTimersByTime(POLL_INTERVAL_MS);
    const callsBeforeUnmount = mockRefreshCurrentPage.mock.calls.length;
    expect(callsBeforeUnmount).toBeGreaterThan(0);

    unmount();

    // Advance time again - should not poll after unmount
    vi.advanceTimersByTime(POLL_INTERVAL_MS);
    expect(mockRefreshCurrentPage.mock.calls.length).toBe(callsBeforeUnmount);
  });
});

describe("Fleet - Component Integration", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    useFleetStore.getState().auth.setPermissions([], {});
    mockMinerList.mockClear();
    mockFleetOutletContext.siteCatalogAccessGranted = true;
    mockUseHasPermission.mockReturnValue(true);
  });

  it.each(["pool:read", "site:read", "fleet:read"])(
    "blocks an unavailable pool filter until it is explicitly cleared without %s",
    async (missingPermission) => {
      const { default: useFleet } = await import("@/protoFleet/api/useFleet");
      mockUseHasPermission.mockImplementation((permission) => permission !== missingPermission);
      renderFleet("/?pool-config=private&sort=pool-config&dir=desc");
      expect(useFleet).toHaveBeenLastCalledWith(
        expect.objectContaining({
          inventory: missingPermission === "pool:read",
          poolConfigurationIds: [],
          sort: expect.objectContaining({ field: 1, direction: 1 }),
          enabled: false,
        }),
      );
      expect(screen.getByRole("alert")).toHaveTextContent("You do not have access to the Pool Config filter");
      expect(screen.queryByTestId("miner-list")).not.toBeInTheDocument();
      fireEvent.click(screen.getByRole("button", { name: "Clear Pool Config filter and show results" }));
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
      expect(screen.getByTestId("miner-list")).toBeInTheDocument();
      expect(useFleet).toHaveBeenLastCalledWith(expect.objectContaining({ enabled: true, poolConfigurationIds: [] }));
    },
  );

  it("removes the list and its actions when pool access is lost while a filtered view is open", async () => {
    const { default: useFleet } = await import("@/protoFleet/api/useFleet");
    const view = (
      <MemoryRouter initialEntries={["/?view=alpha-only&pool-config=alpha"]}>
        <Fleet />
      </MemoryRouter>
    );
    const { rerender } = render(view);
    expect(screen.getByTestId("miner-list")).toBeInTheDocument();
    mockUseHasPermission.mockImplementation((permission) => permission !== "pool:read");
    rerender(
      <MemoryRouter initialEntries={["/?view=alpha-only&pool-config=alpha"]}>
        <Fleet />
      </MemoryRouter>,
    );
    expect(screen.queryByTestId("miner-list")).not.toBeInTheDocument();
    expect(screen.getByRole("alert")).toBeInTheDocument();
    expect(useFleet).toHaveBeenLastCalledWith(expect.objectContaining({ enabled: false }));
    expect(useExportMinerListCsv).toHaveBeenLastCalledWith(expect.objectContaining({ enabled: false }));
  });

  it("uses the default sort without blocking an unfiltered view when pool sorting is unavailable", async () => {
    const { default: useFleet } = await import("@/protoFleet/api/useFleet");
    mockUseHasPermission.mockImplementation((permission) => permission !== "pool:read");
    renderFleet("/?sort=pool-config");
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(screen.getByTestId("miner-list")).toBeInTheDocument();
    expect(useFleet).toHaveBeenLastCalledWith(
      expect.objectContaining({ enabled: true, sort: expect.objectContaining({ field: 1 }) }),
    );
  });

  it("publishes tank labels to the list and saved views when inventory access is available", () => {
    renderFleet();
    const availableTanks = [{ id: "7", label: "CT1 T1 · North" }];
    expect(useTankFilterOptions).toHaveBeenLastCalledWith(true);
    expect(mockMinerList).toHaveBeenLastCalledWith(expect.objectContaining({ availableTanks }), undefined);
    expect(mockFleetOutletContext.publishViewFilterContext).toHaveBeenLastCalledWith(
      expect.objectContaining({ availableTanks }),
    );
  });

  it("hides the tank selector without inventory access", () => {
    mockUseHasPermission.mockImplementation((permission) => permission !== "fleet:read");
    renderFleet();
    expect(useTankFilterOptions).toHaveBeenLastCalledWith(false);
    expect(mockMinerList).toHaveBeenLastCalledWith(expect.objectContaining({ availableTanks: undefined }), undefined);
  });

  it("disables both rows and counts when a site removes the default miner read", async () => {
    const { default: useFleet } = await import("@/protoFleet/api/useFleet");
    mockFleetOutletContext.siteCatalogAccessGranted = false;
    useFleetStore.getState().auth.setPermissions([], { "7": { permissions: ["site:read", "fleet:read"] } });
    render(
      <MemoryRouter initialEntries={["/north/fleet/miners"]}>
        <SiteScopeProvider value={{ kind: "site", id: "7", slug: "north" }}>
          <Fleet />
        </SiteScopeProvider>
      </MemoryRouter>,
    );
    for (const pageSize of [1, 50]) {
      expect(useFleet).toHaveBeenCalledWith(expect.objectContaining({ pageSize, inventory: true, enabled: false }));
    }
    expect(useAuthNeededMiners).toHaveBeenCalledWith(expect.objectContaining({ enabled: false }));
    expect(mockMinerList).toHaveBeenLastCalledWith(
      expect.objectContaining({ minerIds: [], totalMiners: 0, totalUnfilteredMiners: 0 }),
      undefined,
    );
  });

  it("uses combined inventory for both All sites rows and counts with mixed grants", async () => {
    const { default: useFleet } = await import("@/protoFleet/api/useFleet");
    mockUseHasPermission.mockImplementation((key) => key === "fleet:read" || key === "miner:read");
    useFleetStore
      .getState()
      .auth.setPermissions([], { "7": { permissions: ["site:read", "fleet:read", "miner:read"] } });
    renderFleet("/fleet/miners");
    for (const pageSize of [1, 50]) {
      expect(useFleet).toHaveBeenCalledWith(expect.objectContaining({ pageSize, inventory: true, enabled: true }));
    }
  });

  it("uses site inventory without organization reads, pairing or export", async () => {
    const { default: useFleet } = await import("@/protoFleet/api/useFleet");
    mockUseHasPermission.mockReturnValue(false);
    useFleetStore
      .getState()
      .auth.setPermissions([], { "7": { permissions: ["site:read", "fleet:read", "miner:read"] } });
    renderFleet("/fleet/miners");
    expect(useFleet).toHaveBeenLastCalledWith(expect.objectContaining({ inventory: true, enabled: true }));
    expect(useAuthNeededMiners).toHaveBeenCalledWith(expect.objectContaining({ enabled: false }));
    expect(mockMinerList).toHaveBeenLastCalledWith(
      expect.objectContaining({ onAddMiners: undefined, onExportCsv: undefined, errorsLoaded: "unavailable" }),
      undefined,
    );
  });

  it("should call useFleet hook with correct parameters", async () => {
    const useFleetModule = await import("@/protoFleet/api/useFleet");
    const useFleet = useFleetModule.default;

    renderFleet();

    expect(useFleet).toHaveBeenCalledWith(
      expect.objectContaining({
        pageSize: 50,
      }),
    );
  });

  it("shows the loading state during sort refetches even when miners are already present", async () => {
    const useFleetModule = await import("@/protoFleet/api/useFleet");

    vi.mocked(useFleetModule.default).mockReturnValue(
      createFleetMock({
        minerIds: ["miner-1"],
        totalMiners: 1,
        isLoading: true,
      }),
    );

    renderFleet();

    expect(mockMinerList).toHaveBeenCalledWith(expect.objectContaining({ loading: true }), undefined);
  });

  it("passes a row refresh callback that keeps the current page", async () => {
    const useFleetModule = await import("@/protoFleet/api/useFleet");
    const mockRefetch = vi.fn();
    const mockRefreshCurrentPage = vi.fn();

    vi.mocked(useFleetModule.default).mockReturnValue(
      createFleetMock({
        minerIds: ["miner-1"],
        totalMiners: 1,
        refetch: mockRefetch,
        refreshCurrentPage: mockRefreshCurrentPage,
      }),
    );

    renderFleet();

    const minerListCalls = mockMinerList.mock.calls as unknown as Array<[{ onRefreshMinersComplete: () => void }]>;
    const latestMinerListProps = minerListCalls[minerListCalls.length - 1][0];
    latestMinerListProps.onRefreshMinersComplete();

    expect(mockRefreshCurrentPage).toHaveBeenCalledTimes(1);
    expect(mockRefetchErrors).toHaveBeenCalledTimes(1);
    expect(mockRefetchAuthNeededMiners).toHaveBeenCalledTimes(1);
    expect(mockRefetch).not.toHaveBeenCalled();
  });

  it("passes a miner refresh callback that pulses FleetLayout miner changes", async () => {
    const useFleetModule = await import("@/protoFleet/api/useFleet");
    const mockRefetch = vi.fn();

    vi.mocked(useFleetModule.default).mockReturnValue(
      createFleetMock({
        minerIds: ["miner-1"],
        totalMiners: 1,
        refetch: mockRefetch,
      }),
    );

    renderFleet();

    const minerListCalls = mockMinerList.mock.calls as unknown as Array<[{ onRefetchMiners: () => void }]>;
    const latestMinerListProps = minerListCalls[minerListCalls.length - 1][0];
    latestMinerListProps.onRefetchMiners();

    expect(mockNotifyMinersChanged).toHaveBeenCalledTimes(1);
    expect(mockRefetch).not.toHaveBeenCalled();
  });

  it("does not request building filter labels until org-scoped site catalog access is confirmed", async () => {
    mockUseHasPermission.mockImplementation(() => true);
    mockFleetOutletContext.siteCatalogAccessGranted = false;

    renderFleet();

    expect(mockListAllBuildings).not.toHaveBeenCalled();
  });
});

describe("Fleet - miner-only filter notice", () => {
  const notice = "These filters apply to miners. Clear them to include modules.";
  beforeEach(() => {
    vi.clearAllMocks();
    mockUseHasPermission.mockReturnValue(true);
    mockFleetOutletContext.siteCatalogAccessGranted = true;
  });

  it("does not show the notice for a status filter, which also returns modules", () => {
    renderFleet("/?status=needs-attention");
    expect(screen.queryByText(notice)).not.toBeInTheDocument();
  });

  it("shows the notice when a status filter also has a miner-only field", () => {
    renderFleet("/?status=needs-attention&model=S21");
    expect(screen.getByText(notice)).toBeInTheDocument();
  });
});
