import { MemoryRouter } from "react-router-dom";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, test, vi } from "vitest";

import GlobalActionsWidgetWrapper from "./GlobalActions";
import PowerWidgetWrapper from "./Power";
import { V1_COMMANDS } from "@/protoOS/api/adapters/mdkV1/normalize";
import { CT1_COMMANDS, toCanonicalSystemInfo } from "@/protoOS/api/adapters/mdkV2/normalize";
import { WarnWakeDialog } from "@/protoOS/components/Power";
import { useWakeDialog } from "@/protoOS/store";
import { type MinerAdapterId, type MiningStatus, ROOT_MODULE_ID } from "@/protoOS/store/contract";
import useMinerStore from "@/protoOS/store/useMinerStore";

const useMinerHosting = vi.hoisted(() => vi.fn());
vi.mock("@/protoOS/contexts/MinerHostingContext", () => ({ useMinerHosting }));

const adapter = {
  commands: CT1_COMMANDS,
  startMining: vi.fn(() => Promise.resolve()),
  stopMining: vi.fn(() => Promise.resolve()),
  rebootSystem: vi.fn(() => Promise.resolve()),
  locateSystem: vi.fn(() => Promise.resolve()),
  getSystemLogs: vi.fn(() => Promise.resolve(undefined)),
  // Status polls after a command stay pending so they do not change the store under test.
  getMiningStatus: vi.fn(() => new Promise(() => {})),
};

const host = (adapterId: MinerAdapterId, commands = adapter.commands) =>
  useMinerHosting.mockReturnValue({
    mode: "direct",
    isFleetHosted: false,
    minerRoot: "",
    resolution: { status: "ready", adapterId },
    adapter: { ...adapter, commands },
  });

const seed = ({ container, miningStatus }: { container: boolean; miningStatus: MiningStatus }) => {
  const store = useMinerStore.getState();
  // Without system info the device type is "rig".
  if (container) store.systemInfo.setSystemInfo(toCanonicalSystemInfo({ info: { id: "ct1", product: "CT1" } }));
  store.minerStatus.setMiningStatus({
    owner: { kind: "module", id: ROOT_MODULE_ID },
    resource: { status: "ready", updatedAtMs: Date.now() },
    miningStatus,
  });
};

// App renders the wake confirmation; mirror it so the wake flow can finish here.
const AppWakeDialog = () => {
  const wakeDialog = useWakeDialog();
  return <WarnWakeDialog open={wakeDialog.show} onClose={wakeDialog.onClose} onSubmit={wakeDialog.onConfirm} />;
};

const renderHeaderActions = () =>
  render(
    <MemoryRouter>
      <PowerWidgetWrapper />
      <GlobalActionsWidgetWrapper />
      <AppWakeDialog />
    </MemoryRouter>,
  );

describe("page header actions", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    useMinerStore.getState().resetDeviceData();
    useMinerStore.getState().minerStatus.setPasswordSet(true);
    useMinerStore.getState().ui.setShowLoginModal(false);
    useMinerStore.getState().ui.setPausedAuthAction(null);
  });

  describe("on a direct CT1 container", () => {
    beforeEach(() => host("mdk-v2", CT1_COMMANDS));

    test("offers no Reboot, Blink LEDs or Download logs", () => {
      seed({ container: true, miningStatus: "mining" });
      renderHeaderActions();

      expect(screen.queryByTestId("global-actions-widget")).not.toBeInTheDocument();
      fireEvent.click(screen.getByTestId("power-button"));
      expect(screen.queryByTestId("popover-reboot-button")).not.toBeInTheDocument();
      expect(screen.getByTestId("popover-sleep-button")).toHaveTextContent("Stop mining");
      expect(screen.queryByText(/sleep/i)).not.toBeInTheDocument();
    });

    test("Stop mining calls stopMining without a login challenge", async () => {
      seed({ container: true, miningStatus: "mining" });
      renderHeaderActions();

      fireEvent.click(screen.getByTestId("power-button"));
      expect(screen.getByTestId("popover-sleep-button")).toHaveTextContent("Stop mining");
      fireEvent.click(screen.getByTestId("popover-sleep-button"));
      expect(screen.getByTestId("warn-sleep-dialog")).toHaveTextContent("Stop mining?");
      fireEvent.click(screen.getByTestId("sleep-button"));

      await waitFor(() => expect(adapter.stopMining).toHaveBeenCalledTimes(1));
      expect(useMinerStore.getState().ui.showLoginModal).toBe(false);
    });

    test("Start mining calls startMining without a login challenge", async () => {
      seed({ container: true, miningStatus: "stopped" });
      renderHeaderActions();

      fireEvent.click(screen.getByTestId("power-button"));
      expect(screen.getByTestId("popover-wake-up-button")).toHaveTextContent("Start mining");
      fireEvent.click(screen.getByTestId("popover-wake-up-button"));
      expect(screen.getByTestId("warn-wake-up-dialog")).toHaveTextContent("Start mining?");
      fireEvent.click(screen.getByTestId("wake-up-button"));

      await waitFor(() => expect(adapter.startMining).toHaveBeenCalledTimes(1));
      expect(useMinerStore.getState().ui.showLoginModal).toBe(false);
    });
  });

  describe("on a direct MDK v1 miner", () => {
    beforeEach(() => host("mdk-v1", V1_COMMANDS));

    test("keeps every action and asks for access before a command runs", () => {
      seed({ container: false, miningStatus: "mining" });
      renderHeaderActions();

      fireEvent.click(screen.getByTestId("power-button"));
      expect(screen.getByTestId("popover-reboot-button")).toBeInTheDocument();
      expect(screen.getByText("Reboot or put your miner into sleep mode.")).toBeInTheDocument();
      expect(screen.getByTestId("popover-sleep-button")).toHaveTextContent("Sleep");
      fireEvent.click(screen.getByTestId("popover-sleep-button"));

      expect(useMinerStore.getState().ui.showLoginModal).toBe(true);
      expect(screen.queryByTestId("warn-sleep-dialog")).not.toBeInTheDocument();
      expect(adapter.stopMining).not.toHaveBeenCalled();

      fireEvent.click(screen.getByTestId("global-actions-widget"));
      expect(screen.getByTestId("global-action-blink-leds")).toBeInTheDocument();
      expect(screen.getByTestId("global-action-download-logs")).toBeInTheDocument();
    });
  });
});
