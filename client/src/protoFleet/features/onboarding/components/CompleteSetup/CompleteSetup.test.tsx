import React from "react";
import { MemoryRouter, useLocation } from "react-router-dom";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import CompleteSetup from "./CompleteSetup";
import useAuthNeededMiners from "@/protoFleet/api/useAuthNeededMiners";
import { useMinerCommand } from "@/protoFleet/api/useMinerCommand";
import usePoolNeededCount from "@/protoFleet/api/usePoolNeededCount";
import { useClientAssetDiscrepancies } from "@/protoFleet/features/hostedAccounts/useClientAssetDiscrepancies";

vi.mock("@/protoFleet/api/useAuthNeededMiners");
vi.mock("@/protoFleet/api/usePoolNeededCount");
vi.mock("@/protoFleet/api/useMinerCommand");
vi.mock("@/protoFleet/features/hostedAccounts/useClientAssetDiscrepancies");
const mockRefetchMiners = vi.fn();
vi.mock("@/shared/hooks/useReactiveLocalStorage");
vi.mock("@/protoFleet/features/auth/components/AuthenticateMiners", () => ({
  AuthenticateMiners: ({ open }: { open?: boolean }) =>
    open ? <div data-testid="auth-miners-modal">Authenticate Miners Modal</div> : null,
}));
vi.mock("@/protoFleet/features/fleetManagement/components/ActionBar/SettingsWidget/PoolSelectionPage", () => ({
  default: ({ onApplied }: { onApplied?: () => void }) => (
    <div data-testid="pool-selection-modal">
      Pool Selection Modal
      <button onClick={onApplied}>Apply pools</button>
    </div>
  ),
}));

// Mock motion to render without animations in tests
vi.mock("motion/react", () => ({
  motion: {
    div: ({ children, ...props }: React.ComponentProps<"div">) => <div {...props}>{children}</div>,
  },
  AnimatePresence: ({ children }: { children: React.ReactNode }) => <>{children}</>,
}));

const mockRefetchAuthNeededMiners = vi.fn();
const mockRefetchPoolNeededCount = vi.fn();
const mockStreamCommandBatchUpdates = vi.fn();

beforeEach(async () => {
  vi.clearAllMocks();

  // Default mock values
  vi.mocked(useAuthNeededMiners).mockReturnValue({
    minerIds: [],
    miners: {},
    totalMiners: 0,
    hasMore: false,
    isLoading: false,
    hasInitialLoadCompleted: true,
    availableModels: [],
    loadMore: vi.fn(),
    refetch: mockRefetchAuthNeededMiners,
  });

  vi.mocked(usePoolNeededCount).mockReturnValue({
    poolNeededCount: 0,
    isLoading: false,
    hasInitialLoadCompleted: true,
    refetch: mockRefetchPoolNeededCount,
  });

  vi.mocked(useClientAssetDiscrepancies).mockReturnValue({
    clients: [],
    loading: false,
  });

  vi.mocked(useMinerCommand).mockReturnValue({
    streamCommandBatchUpdates: mockStreamCommandBatchUpdates,
    blinkLED: vi.fn(),
    startMining: vi.fn(),
    stopMining: vi.fn(),
    deleteMiners: vi.fn(),
    reboot: vi.fn(),
    setPowerTarget: vi.fn(),
    setCoolingMode: vi.fn(),
    updateMinerPassword: vi.fn(),
    checkCommandCapabilities: vi.fn(),
    downloadLogs: vi.fn(),
    firmwareUpdate: vi.fn(),
    getCommandBatchLogBundle: vi.fn(),
  });

  // Mock localStorage to return both values used in CompleteSetup
  const { useReactiveLocalStorage } = await import("@/shared/hooks/useReactiveLocalStorage");
  vi.mocked(useReactiveLocalStorage).mockImplementation((key: string) => {
    if (key === "completeSetupDismissed") {
      return [false, vi.fn()];
    }
    if (key === "configurePoolDismissed") {
      return [false, vi.fn()];
    }
    return [false, vi.fn()];
  });
});

describe("CompleteSetup", () => {
  const renderCompleteSetup = (
    props: { lastPairingCompletedAt?: number; minersChangedAt?: number; onRefetchMiners?: () => void } = {},
  ) => {
    return render(
      <MemoryRouter>
        <CompleteSetup
          lastPairingCompletedAt={props.lastPairingCompletedAt}
          minersChangedAt={props.minersChangedAt}
          onRefetchMiners={props.onRefetchMiners ?? mockRefetchMiners}
        />
      </MemoryRouter>,
    );
  };

  // Polling uses a 1 s initial delay and 2 s intervals. The tests that follow it use fake timers.
  const advanceTimers = async (ms: number) => {
    await act(async () => {
      await vi.advanceTimersByTimeAsync(ms);
    });
  };

  describe("Visibility conditions", () => {
    it("does not render when no miners need pools and no miners need auth", () => {
      vi.mocked(usePoolNeededCount).mockReturnValue({
        poolNeededCount: 0,
        isLoading: false,
        hasInitialLoadCompleted: true,
        refetch: mockRefetchPoolNeededCount,
      });

      vi.mocked(useAuthNeededMiners).mockReturnValue({
        minerIds: [],
        miners: {},
        totalMiners: 0,
        hasMore: false,
        isLoading: false,
        hasInitialLoadCompleted: true,
        availableModels: [],
        loadMore: vi.fn(),
        refetch: mockRefetchAuthNeededMiners,
      });

      renderCompleteSetup();

      expect(screen.queryByText("Complete setup")).not.toBeInTheDocument();
    });

    it("renders when miners need pools", () => {
      vi.mocked(usePoolNeededCount).mockReturnValue({
        poolNeededCount: 5,
        isLoading: false,
        hasInitialLoadCompleted: true,
        refetch: mockRefetchPoolNeededCount,
      });

      renderCompleteSetup();

      expect(screen.getByText("Complete setup")).toBeInTheDocument();
      expect(screen.getByText("Configure pools")).toBeInTheDocument();
      expect(screen.getByText("5 miners")).toBeInTheDocument();
    });

    it("renders when miners need authentication", () => {
      vi.mocked(useAuthNeededMiners).mockReturnValue({
        minerIds: ["miner1", "miner2"],
        miners: {},
        totalMiners: 2,
        hasMore: false,
        isLoading: false,
        hasInitialLoadCompleted: true,
        availableModels: [],
        loadMore: vi.fn(),
        refetch: mockRefetchAuthNeededMiners,
      });

      renderCompleteSetup();

      expect(screen.getByText("Complete setup")).toBeInTheDocument();
      expect(screen.getByText("Authenticate miners")).toBeInTheDocument();
      expect(screen.getByText("2 miners need attention")).toBeInTheDocument();
    });

    it("renders both cards when miners need pools and auth", () => {
      vi.mocked(usePoolNeededCount).mockReturnValue({
        poolNeededCount: 3,
        isLoading: false,
        hasInitialLoadCompleted: true,
        refetch: mockRefetchPoolNeededCount,
      });

      vi.mocked(useAuthNeededMiners).mockReturnValue({
        minerIds: ["miner1"],
        miners: {},
        totalMiners: 1,
        hasMore: false,
        isLoading: false,
        hasInitialLoadCompleted: true,
        availableModels: [],
        loadMore: vi.fn(),
        refetch: mockRefetchAuthNeededMiners,
      });

      renderCompleteSetup();

      expect(screen.getByText("Complete setup")).toBeInTheDocument();
      expect(screen.getByText("Configure pools")).toBeInTheDocument();
      expect(screen.getByText("3 miners")).toBeInTheDocument();
      expect(screen.getByText("Authenticate miners")).toBeInTheDocument();
      expect(screen.getByText("1 miner needs attention")).toBeInTheDocument();
    });

    it("does not render when complete setup is dismissed", async () => {
      const { useReactiveLocalStorage } = await import("@/shared/hooks/useReactiveLocalStorage");
      vi.mocked(useReactiveLocalStorage).mockImplementation((key: string) => {
        if (key === "completeSetupDismissed") {
          return [true, vi.fn()];
        }
        return [false, vi.fn()];
      });

      vi.mocked(usePoolNeededCount).mockReturnValue({
        poolNeededCount: 3,
        isLoading: false,
        hasInitialLoadCompleted: true,
        refetch: mockRefetchPoolNeededCount,
      });

      renderCompleteSetup();

      expect(screen.queryByText("Complete setup")).not.toBeInTheDocument();
    });

    it("does not render configure pools card when dismissed separately", async () => {
      const { useReactiveLocalStorage } = await import("@/shared/hooks/useReactiveLocalStorage");
      vi.mocked(useReactiveLocalStorage).mockImplementation((key: string) => {
        if (key === "configurePoolDismissed") {
          return [true, vi.fn()];
        }
        return [false, vi.fn()];
      });

      vi.mocked(usePoolNeededCount).mockReturnValue({
        poolNeededCount: 3,
        isLoading: false,
        hasInitialLoadCompleted: true,
        refetch: mockRefetchPoolNeededCount,
      });

      renderCompleteSetup();

      expect(screen.queryByText("Configure pools")).not.toBeInTheDocument();
    });
  });

  describe("Dismiss functionality", () => {
    it("dismisses complete setup when dismiss button clicked", async () => {
      const setCompleteSetupDismissed = vi.fn();
      const { useReactiveLocalStorage } = await import("@/shared/hooks/useReactiveLocalStorage");
      vi.mocked(useReactiveLocalStorage).mockImplementation((key: string) => {
        if (key === "completeSetupDismissed") {
          return [false, setCompleteSetupDismissed];
        }
        return [false, vi.fn()];
      });

      vi.mocked(usePoolNeededCount).mockReturnValue({
        poolNeededCount: 3,
        isLoading: false,
        hasInitialLoadCompleted: true,
        refetch: mockRefetchPoolNeededCount,
      });

      renderCompleteSetup();

      const dismissButton = screen.getByRole("button", { name: "Dismiss complete setup" });
      fireEvent.click(dismissButton);

      expect(setCompleteSetupDismissed).toHaveBeenCalledWith(true);
    });
  });

  describe("ConfigurePoolCard", () => {
    it("uses singular form for one miner", () => {
      vi.mocked(usePoolNeededCount).mockReturnValue({
        poolNeededCount: 1,
        isLoading: false,
        hasInitialLoadCompleted: true,
        refetch: mockRefetchPoolNeededCount,
      });

      renderCompleteSetup();

      expect(screen.getByText("1 miner")).toBeInTheDocument();
    });

    it("does not render configure pools card when no miners need pools", () => {
      vi.mocked(usePoolNeededCount).mockReturnValue({
        poolNeededCount: 0,
        isLoading: false,
        hasInitialLoadCompleted: true,
        refetch: mockRefetchPoolNeededCount,
      });

      vi.mocked(useAuthNeededMiners).mockReturnValue({
        minerIds: ["miner1"],
        miners: {},
        totalMiners: 1,
        hasMore: false,
        isLoading: false,
        hasInitialLoadCompleted: true,
        availableModels: [],
        loadMore: vi.fn(),
        refetch: mockRefetchAuthNeededMiners,
      });

      renderCompleteSetup();

      expect(screen.queryByText("Configure pools")).not.toBeInTheDocument();
    });

    it("opens pool selection modal when configure button clicked", async () => {
      vi.mocked(usePoolNeededCount).mockReturnValue({
        poolNeededCount: 5,
        isLoading: false,
        hasInitialLoadCompleted: true,
        refetch: mockRefetchPoolNeededCount,
      });

      renderCompleteSetup();

      const configureButton = screen.getByText("Configure");
      fireEvent.click(configureButton);

      await waitFor(() => {
        expect(screen.getByTestId("pool-selection-modal")).toBeInTheDocument();
      });
    });

    it("dismisses configure pools card when skip button clicked", async () => {
      const setConfigurePoolDismissed = vi.fn();
      const { useReactiveLocalStorage } = await import("@/shared/hooks/useReactiveLocalStorage");
      vi.mocked(useReactiveLocalStorage).mockImplementation((key: string) => {
        if (key === "configurePoolDismissed") {
          return [false, setConfigurePoolDismissed];
        }
        return [false, vi.fn()];
      });

      vi.mocked(usePoolNeededCount).mockReturnValue({
        poolNeededCount: 5,
        isLoading: false,
        hasInitialLoadCompleted: true,
        refetch: mockRefetchPoolNeededCount,
      });

      renderCompleteSetup();

      const skipButton = screen.getByText("Skip");
      fireEvent.click(skipButton);

      expect(setConfigurePoolDismissed).toHaveBeenCalledWith(true);
    });

    it("shows loading state when fetching miners", () => {
      vi.mocked(usePoolNeededCount).mockReturnValue({
        poolNeededCount: 5,
        isLoading: true,
        hasInitialLoadCompleted: false,
        refetch: mockRefetchPoolNeededCount,
      });

      renderCompleteSetup();

      // Check that the button is in loading state
      const configureButton = screen.getByRole("button", { name: /configure/i });
      expect(configureButton).toHaveAttribute("disabled");
    });

    it("removes entire component when configure pools card is skipped and it's the only card", async () => {
      const setConfigurePoolDismissed = vi.fn();
      const { useReactiveLocalStorage } = await import("@/shared/hooks/useReactiveLocalStorage");

      // Start with configurePoolDismissed = false
      vi.mocked(useReactiveLocalStorage).mockImplementation((key: string) => {
        if (key === "configurePoolDismissed") {
          return [false, setConfigurePoolDismissed];
        }
        return [false, vi.fn()];
      });

      vi.mocked(usePoolNeededCount).mockReturnValue({
        poolNeededCount: 5,
        isLoading: false,
        hasInitialLoadCompleted: true,
        refetch: mockRefetchPoolNeededCount,
      });

      // No auth card showing
      vi.mocked(useAuthNeededMiners).mockReturnValue({
        minerIds: [],
        miners: {},
        totalMiners: 0,
        hasMore: false,
        isLoading: false,
        hasInitialLoadCompleted: true,
        availableModels: [],
        loadMore: vi.fn(),
        refetch: mockRefetchAuthNeededMiners,
      });

      const { rerender } = renderCompleteSetup();

      expect(screen.getByText("Complete setup")).toBeInTheDocument();
      expect(screen.getByText("Configure pools")).toBeInTheDocument();

      // Click skip button
      const skipButton = screen.getByText("Skip");
      fireEvent.click(skipButton);

      expect(setConfigurePoolDismissed).toHaveBeenCalledWith(true);

      // Simulate the card being dismissed by updating the mock
      vi.mocked(useReactiveLocalStorage).mockImplementation((key: string) => {
        if (key === "configurePoolDismissed") {
          return [true, setConfigurePoolDismissed];
        }
        return [false, vi.fn()];
      });

      // Rerender to reflect the dismissed state
      rerender(
        <MemoryRouter>
          <CompleteSetup />
        </MemoryRouter>,
      );

      // Entire component should be removed since no cards are showing
      expect(screen.queryByText("Complete setup")).not.toBeInTheDocument();
    });

    it("keeps component visible when configure pools card is skipped but auth card is still showing", async () => {
      const setConfigurePoolDismissed = vi.fn();
      const { useReactiveLocalStorage } = await import("@/shared/hooks/useReactiveLocalStorage");

      vi.mocked(useReactiveLocalStorage).mockImplementation((key: string) => {
        if (key === "configurePoolDismissed") {
          return [false, setConfigurePoolDismissed];
        }
        return [false, vi.fn()];
      });

      vi.mocked(usePoolNeededCount).mockReturnValue({
        poolNeededCount: 5,
        isLoading: false,
        hasInitialLoadCompleted: true,
        refetch: mockRefetchPoolNeededCount,
      });

      // Auth card is showing
      vi.mocked(useAuthNeededMiners).mockReturnValue({
        minerIds: ["miner1"],
        miners: {},
        totalMiners: 1,
        hasMore: false,
        isLoading: false,
        hasInitialLoadCompleted: true,
        availableModels: [],
        loadMore: vi.fn(),
        refetch: mockRefetchAuthNeededMiners,
      });

      const { rerender } = renderCompleteSetup();

      expect(screen.getByText("Complete setup")).toBeInTheDocument();
      expect(screen.getByText("Configure pools")).toBeInTheDocument();
      expect(screen.getByText("Authenticate miners")).toBeInTheDocument();

      // Click skip button on configure pools card
      const skipButton = screen.getByText("Skip");
      fireEvent.click(skipButton);

      expect(setConfigurePoolDismissed).toHaveBeenCalledWith(true);

      // Simulate the card being dismissed
      vi.mocked(useReactiveLocalStorage).mockImplementation((key: string) => {
        if (key === "configurePoolDismissed") {
          return [true, setConfigurePoolDismissed];
        }
        return [false, vi.fn()];
      });

      rerender(
        <MemoryRouter>
          <CompleteSetup />
        </MemoryRouter>,
      );

      // Component should still be visible because auth card is showing
      expect(screen.getByText("Complete setup")).toBeInTheDocument();
      expect(screen.queryByText("Configure pools")).not.toBeInTheDocument();
      expect(screen.getByText("Authenticate miners")).toBeInTheDocument();
    });
  });

  describe("ReviewDiscrepanciesCard", () => {
    const client = (accountId: string, name: string) =>
      ({ accountId, name }) as ReturnType<typeof useClientAssetDiscrepancies>["clients"][number];

    const renderWithLocation = () => {
      let location = "";
      const LocationProbe = () => {
        location = useLocation().pathname + useLocation().search;
        return null;
      };
      render(
        <MemoryRouter initialEntries={["/"]}>
          <CompleteSetup />
          <LocationProbe />
        </MemoryRouter>,
      );
      return () => location;
    };

    it("does not render when no client has discrepancies", () => {
      renderCompleteSetup();
      expect(screen.queryByText("Review asset discrepancies")).not.toBeInTheDocument();
    });

    it("renders and links to the single client's review when exactly one has discrepancies", () => {
      vi.mocked(useClientAssetDiscrepancies).mockReturnValue({
        clients: [client("acct-1", "Acme Mining")],
        loading: false,
      });

      const getLocation = renderWithLocation();

      expect(screen.getByText("Complete setup")).toBeInTheDocument();
      expect(screen.getByText("Review asset discrepancies")).toBeInTheDocument();
      expect(screen.getByText("Acme Mining needs review")).toBeInTheDocument();

      fireEvent.click(screen.getByRole("button", { name: "Review" }));
      expect(getLocation()).toBe("/accounts/acct-1/manage/assets?review=1");
    });

    it("renders and links to the clients list when several have discrepancies", () => {
      vi.mocked(useClientAssetDiscrepancies).mockReturnValue({
        clients: [client("acct-1", "Acme Mining"), client("acct-2", "Beta Mining")],
        loading: false,
      });

      const getLocation = renderWithLocation();

      expect(screen.getByText("Review asset discrepancies")).toBeInTheDocument();
      expect(screen.getByText("2 clients need review")).toBeInTheDocument();

      fireEvent.click(screen.getByRole("button", { name: "Review" }));
      expect(getLocation()).toBe("/accounts");
    });
  });

  describe("AuthenticateMinersCard", () => {
    it("renders authenticate miners card when miners need auth", () => {
      vi.mocked(useAuthNeededMiners).mockReturnValue({
        minerIds: ["miner1", "miner2", "miner3"],
        miners: {},
        totalMiners: 3,
        hasMore: false,
        isLoading: false,
        hasInitialLoadCompleted: true,
        availableModels: [],
        loadMore: vi.fn(),
        refetch: mockRefetchAuthNeededMiners,
      });

      renderCompleteSetup();

      expect(screen.getByText("Authenticate miners")).toBeInTheDocument();
      expect(screen.getByText("3 miners need attention")).toBeInTheDocument();
    });

    it("uses singular form for one miner", () => {
      vi.mocked(useAuthNeededMiners).mockReturnValue({
        minerIds: ["miner1"],
        miners: {},
        totalMiners: 1,
        hasMore: false,
        isLoading: false,
        hasInitialLoadCompleted: true,
        availableModels: [],
        loadMore: vi.fn(),
        refetch: mockRefetchAuthNeededMiners,
      });

      renderCompleteSetup();

      expect(screen.getByText("1 miner needs attention")).toBeInTheDocument();
    });

    it("does not render authenticate miners card when no miners need auth", () => {
      vi.mocked(usePoolNeededCount).mockReturnValue({
        poolNeededCount: 3,
        isLoading: false,
        hasInitialLoadCompleted: true,
        refetch: mockRefetchPoolNeededCount,
      });

      vi.mocked(useAuthNeededMiners).mockReturnValue({
        minerIds: [],
        miners: {},
        totalMiners: 0,
        hasMore: false,
        isLoading: false,
        hasInitialLoadCompleted: true,
        availableModels: [],
        loadMore: vi.fn(),
        refetch: mockRefetchAuthNeededMiners,
      });

      renderCompleteSetup();

      expect(screen.queryByText("Authenticate miners")).not.toBeInTheDocument();
    });
  });

  describe("Miner change refresh", () => {
    it("refetches setup counts when fleet miners change", async () => {
      const { rerender } = renderCompleteSetup({ minersChangedAt: 0 });

      mockRefetchAuthNeededMiners.mockClear();
      mockRefetchPoolNeededCount.mockClear();

      rerender(
        <MemoryRouter>
          <CompleteSetup minersChangedAt={123} onRefetchMiners={mockRefetchMiners} />
        </MemoryRouter>,
      );

      await waitFor(() => {
        expect(mockRefetchAuthNeededMiners).toHaveBeenCalledTimes(1);
        expect(mockRefetchPoolNeededCount).toHaveBeenCalledTimes(1);
      });
    });

    it("does not refetch setup counts when complete setup is dismissed", async () => {
      const { useReactiveLocalStorage } = await import("@/shared/hooks/useReactiveLocalStorage");
      vi.mocked(useReactiveLocalStorage).mockImplementation((key: string) => {
        if (key === "completeSetupDismissed") {
          return [true, vi.fn()];
        }
        return [false, vi.fn()];
      });

      const { rerender } = renderCompleteSetup({ minersChangedAt: 0 });

      mockRefetchAuthNeededMiners.mockClear();
      mockRefetchPoolNeededCount.mockClear();

      rerender(
        <MemoryRouter>
          <CompleteSetup minersChangedAt={123} onRefetchMiners={mockRefetchMiners} />
        </MemoryRouter>,
      );

      expect(mockRefetchAuthNeededMiners).not.toHaveBeenCalled();
      expect(mockRefetchPoolNeededCount).not.toHaveBeenCalled();
    });

    it("waits to handle miner changes while pool count is loading", async () => {
      let isLoadingPoolNeeded = true;
      vi.mocked(usePoolNeededCount).mockImplementation(() => ({
        poolNeededCount: 0,
        isLoading: isLoadingPoolNeeded,
        hasInitialLoadCompleted: !isLoadingPoolNeeded,
        refetch: mockRefetchPoolNeededCount,
      }));

      const { rerender } = renderCompleteSetup({ minersChangedAt: 0 });

      mockRefetchAuthNeededMiners.mockClear();
      mockRefetchPoolNeededCount.mockClear();

      rerender(
        <MemoryRouter>
          <CompleteSetup minersChangedAt={123} onRefetchMiners={mockRefetchMiners} />
        </MemoryRouter>,
      );

      expect(mockRefetchAuthNeededMiners).not.toHaveBeenCalled();
      expect(mockRefetchPoolNeededCount).not.toHaveBeenCalled();

      isLoadingPoolNeeded = false;
      rerender(
        <MemoryRouter>
          <CompleteSetup minersChangedAt={123} onRefetchMiners={mockRefetchMiners} />
        </MemoryRouter>,
      );

      await waitFor(() => {
        expect(mockRefetchAuthNeededMiners).toHaveBeenCalledTimes(1);
        expect(mockRefetchPoolNeededCount).toHaveBeenCalledTimes(1);
      });
    });
  });

  describe("Polling after pairing completion", () => {
    beforeEach(() => {
      vi.useFakeTimers();
    });

    afterEach(() => {
      vi.useRealTimers();
    });

    it("starts polling when pairing completes", async () => {
      vi.mocked(useAuthNeededMiners).mockReturnValue({
        minerIds: ["miner1"],
        miners: {},
        totalMiners: 1,
        hasMore: false,
        isLoading: false,
        hasInitialLoadCompleted: true,
        availableModels: [],
        loadMore: vi.fn(),
        refetch: mockRefetchAuthNeededMiners,
      });

      vi.mocked(usePoolNeededCount).mockReturnValue({
        poolNeededCount: 0,
        isLoading: false,
        hasInitialLoadCompleted: true,
        refetch: mockRefetchPoolNeededCount,
      });

      const { rerender } = renderCompleteSetup();

      // Reset call counts before simulating pairing
      mockRefetchAuthNeededMiners.mockClear();
      mockRefetchPoolNeededCount.mockClear();

      // Simulate pairing completion by updating the timestamp prop
      const timestamp = Date.now();

      rerender(
        <MemoryRouter>
          <CompleteSetup lastPairingCompletedAt={timestamp} onRefetchMiners={mockRefetchMiners} />
        </MemoryRouter>,
      );

      expect(mockRefetchAuthNeededMiners).not.toHaveBeenCalled();
      expect(mockRefetchPoolNeededCount).not.toHaveBeenCalled();

      // First poll should happen after 1s initial delay
      await advanceTimers(1000);

      expect(mockRefetchAuthNeededMiners).toHaveBeenCalledTimes(1);
      expect(mockRefetchPoolNeededCount).toHaveBeenCalledTimes(1);
    });

    // Starts the polling with the given number of miners that need pools. Returns
    // a function that simulates the next result from the server.
    const startPollingAfterPairing = (initialCount = 0) => {
      vi.mocked(usePoolNeededCount).mockReturnValue({
        poolNeededCount: initialCount,
        isLoading: false,
        hasInitialLoadCompleted: true,
        refetch: mockRefetchPoolNeededCount,
      });

      const timestamp = Date.now();
      const ui = () => (
        <MemoryRouter>
          <CompleteSetup lastPairingCompletedAt={timestamp} onRefetchMiners={mockRefetchMiners} />
        </MemoryRouter>
      );
      const { rerender } = render(ui());

      return (poolNeededCount: number, isLoading = false) => {
        vi.mocked(usePoolNeededCount).mockReturnValue({
          poolNeededCount,
          isLoading,
          hasInitialLoadCompleted: true,
          refetch: mockRefetchPoolNeededCount,
        });
        rerender(ui());
      };
    };

    it("keeps polling until the pool count settles", async () => {
      const setPoolNeededCount = startPollingAfterPairing();

      // The miners report one at a time, so the count changes after each of the first two polls
      await advanceTimers(1000);
      setPoolNeededCount(1);
      expect(screen.getByText("1 miner")).toBeInTheDocument();
      await advanceTimers(2000);
      setPoolNeededCount(6);
      expect(screen.getByText("6 miners")).toBeInTheDocument();
      expect(mockRefetchPoolNeededCount).toHaveBeenCalledTimes(2);

      // The polling stops after ten more polls without a change
      await advanceTimers(20_000);
      expect(mockRefetchPoolNeededCount).toHaveBeenCalledTimes(12);
      await advanceTimers(20_000);
      expect(mockRefetchPoolNeededCount).toHaveBeenCalledTimes(12);
    });

    it("keeps the configure button enabled while the pool count settles", async () => {
      const setPoolNeededCount = startPollingAfterPairing();

      await advanceTimers(1000);
      setPoolNeededCount(1);
      expect(screen.getByRole("button", { name: /configure/i })).toBeEnabled();

      // A poll that is in progress does not disable the button
      setPoolNeededCount(1, true);
      expect(screen.getByRole("button", { name: /configure/i })).toBeEnabled();
    });

    it("keeps the configure button enabled when the pool count returns to its start value", async () => {
      const setPoolNeededCount = startPollingAfterPairing(5);
      expect(screen.getByRole("button", { name: /configure/i })).toBeDisabled();

      await advanceTimers(1000);
      setPoolNeededCount(4);
      expect(screen.getByRole("button", { name: /configure/i })).toBeEnabled();

      await advanceTimers(2000);
      setPoolNeededCount(5);
      expect(screen.getByRole("button", { name: /configure/i })).toBeEnabled();
    });

    it("stops polling when the pool count does not settle", async () => {
      const setPoolNeededCount = startPollingAfterPairing();

      await advanceTimers(1000);
      for (let poll = 1; poll < 70; poll += 1) {
        setPoolNeededCount(1 + (poll % 2));
        await advanceTimers(2000);
      }

      expect(mockRefetchPoolNeededCount).toHaveBeenCalledTimes(60);
    });

    it("replaces the active polling cycle when pools are applied", async () => {
      const setPoolNeededCount = startPollingAfterPairing();

      await advanceTimers(1000);
      setPoolNeededCount(6);
      expect(mockRefetchPoolNeededCount).toHaveBeenCalledTimes(1);

      fireEvent.click(screen.getByRole("button", { name: "Apply pools" }));

      // Only the new cycle polls: after 1s, 3s and 5s
      await advanceTimers(5000);
      expect(mockRefetchPoolNeededCount).toHaveBeenCalledTimes(4);
    });

    it("does not refetch when pairing timestamp is 0", async () => {
      vi.mocked(useAuthNeededMiners).mockReturnValue({
        minerIds: ["miner1"],
        miners: {},
        totalMiners: 1,
        hasMore: false,
        isLoading: false,
        hasInitialLoadCompleted: true,
        availableModels: [],
        loadMore: vi.fn(),
        refetch: mockRefetchAuthNeededMiners,
      });

      renderCompleteSetup();

      // A polling cycle makes its first call after 1s and its last call after 19s
      await advanceTimers(19000);

      expect(mockRefetchAuthNeededMiners).not.toHaveBeenCalled();
      expect(mockRefetchPoolNeededCount).not.toHaveBeenCalled();
    });

    it("does not start new polling if timestamp is same as previous", async () => {
      vi.mocked(useAuthNeededMiners).mockReturnValue({
        minerIds: ["miner1"],
        miners: {},
        totalMiners: 1,
        hasMore: false,
        isLoading: false,
        hasInitialLoadCompleted: true,
        availableModels: [],
        loadMore: vi.fn(),
        refetch: mockRefetchAuthNeededMiners,
      });

      const timestamp = Date.now();

      const { rerender } = renderCompleteSetup({ lastPairingCompletedAt: timestamp });

      await advanceTimers(1000);
      expect(mockRefetchAuthNeededMiners).toHaveBeenCalledTimes(1);

      // Rerender with same timestamp should not trigger new polling
      rerender(
        <MemoryRouter>
          <CompleteSetup lastPairingCompletedAt={timestamp} onRefetchMiners={mockRefetchMiners} />
        </MemoryRouter>,
      );

      // A new polling cycle makes its first call 1s after the rerender
      await advanceTimers(1500);
      expect(mockRefetchAuthNeededMiners).toHaveBeenCalledTimes(1);

      // The first polling cycle makes its second call 2s after its first call
      await advanceTimers(500);
      expect(mockRefetchAuthNeededMiners).toHaveBeenCalledTimes(2);
    });
  });

  describe("Pool assignment flow", () => {
    it("stops polling and exits loading state when pool count changes to 0", async () => {
      vi.useFakeTimers();

      try {
        const mockPoolNeededHook = vi.mocked(usePoolNeededCount);
        const setPoolNeededCount = (poolNeededCount: number) => {
          mockPoolNeededHook.mockReturnValue({
            poolNeededCount,
            isLoading: false,
            hasInitialLoadCompleted: true,
            refetch: mockRefetchPoolNeededCount,
          });
        };

        // Start with miners needing pools
        setPoolNeededCount(5);

        const { rerender } = renderCompleteSetup();

        // Trigger polling
        const timestamp = Date.now();
        const rerenderWithTimestamp = () =>
          rerender(
            <MemoryRouter>
              <CompleteSetup lastPairingCompletedAt={timestamp} onRefetchMiners={mockRefetchMiners} />
            </MemoryRouter>,
          );

        rerenderWithTimestamp();

        // Wait for polling to start
        await advanceTimers(1000);
        expect(mockRefetchPoolNeededCount).toHaveBeenCalledTimes(1);

        // Simulate pool configuration completing - count goes to 0
        setPoolNeededCount(0);
        rerenderWithTimestamp();

        // Component should be removed since no cards are showing
        expect(screen.queryByText("Complete setup")).not.toBeInTheDocument();

        // Polling should have stopped, so the next poll (2s after the first) does not run
        await advanceTimers(2000);
        expect(mockRefetchPoolNeededCount).toHaveBeenCalledTimes(1);

        // The card shows again for a later count. It is not in the loading state.
        setPoolNeededCount(2);
        rerenderWithTimestamp();

        expect(screen.getByRole("button", { name: /configure/i })).not.toHaveAttribute("disabled");
      } finally {
        vi.useRealTimers();
      }
    });

    it("exits loading state after all polls complete even when pool count unchanged", async () => {
      vi.useFakeTimers();

      try {
        const mockPoolNeededHook = vi.mocked(usePoolNeededCount);

        // Start with miners needing pools
        mockPoolNeededHook.mockReturnValue({
          poolNeededCount: 5,
          isLoading: false,
          hasInitialLoadCompleted: true,
          refetch: mockRefetchPoolNeededCount,
        });

        const { rerender } = renderCompleteSetup();

        // Trigger polling via pairing completion
        const timestamp = Date.now();

        rerender(
          <MemoryRouter>
            <CompleteSetup lastPairingCompletedAt={timestamp} onRefetchMiners={mockRefetchMiners} />
          </MemoryRouter>,
        );

        // Button should be in loading state after polling starts
        let configureButton = screen.getByRole("button", { name: /configure/i });
        expect(configureButton).toHaveAttribute("disabled");

        // Advance through all 10 polls and flush React state updates
        // Total polling time: 1000ms initial delay + 9 × 2000ms intervals = 19000ms
        await act(async () => {
          await vi.advanceTimersByTimeAsync(19000);
        });

        // After all polls complete, button should no longer be disabled
        configureButton = screen.getByRole("button", { name: /configure/i });
        expect(configureButton).not.toHaveAttribute("disabled");
      } finally {
        vi.useRealTimers();
      }
    });
  });

  it("applies custom className when provided", () => {
    vi.mocked(usePoolNeededCount).mockReturnValue({
      poolNeededCount: 3,
      isLoading: false,
      hasInitialLoadCompleted: true,
      refetch: mockRefetchPoolNeededCount,
    });

    const { container } = render(
      <MemoryRouter>
        <CompleteSetup className="custom-class" />
      </MemoryRouter>,
    );

    const outerDiv = container.firstChild as HTMLElement;
    expect(outerDiv).toHaveClass("custom-class");
  });
});
