import { fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, type Mock, test, vi } from "vitest";

import AppNavigationItems from "./AppNavigationItems";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import { useDeviceType } from "@/protoOS/store";

vi.mock("@/protoOS/contexts/MinerHostingContext", () => ({
  useMinerHosting: vi.fn(),
}));

vi.mock("@/protoOS/store", () => ({
  useDeviceType: vi.fn(),
}));

describe("AppNavigationItems", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    (useDeviceType as Mock).mockReturnValue("rig");
  });

  const renderExpanded = () =>
    // pageName under "settings" opens the settings accordion on mount.
    render(<AppNavigationItems onClick={vi.fn()} pageName="settings/general" />);

  test("container settings show General, Hardware, Pools without rig-only settings", () => {
    (useMinerHosting as Mock).mockReturnValue({ isFleetHosted: false });
    (useDeviceType as Mock).mockReturnValue("container");
    renderExpanded();
    const general = screen.getByText("General");
    const hardware = screen.getByText("Hardware");
    const pools = screen.getAllByText("Pools")[1];
    expect(general.compareDocumentPosition(hardware) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(hardware.compareDocumentPosition(pools) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(screen.queryByText("Authentication")).not.toBeInTheDocument();
    expect(screen.queryByText("Cooling")).not.toBeInTheDocument();
  });

  test("direct mode shows the Fleet-managed settings", () => {
    (useMinerHosting as Mock).mockReturnValue({ mode: "direct", isFleetHosted: false });

    renderExpanded();

    expect(screen.getByText("Authentication")).toBeInTheDocument();
    expect(screen.getByText("Pools")).toBeInTheDocument();
    expect(screen.getByText("General")).toBeInTheDocument();
  });

  test("fleet-hosted mode hides Authentication but keeps Pools (read-only view)", () => {
    (useMinerHosting as Mock).mockReturnValue({ mode: "fleet", isFleetHosted: true });

    renderExpanded();

    // Authentication has no useful read-only view in fleet mode.
    expect(screen.queryByText("Authentication")).not.toBeInTheDocument();
    // Pools stays visible so operators can see the miner's current pools.
    expect(screen.getByText("Pools")).toBeInTheDocument();
    expect(screen.getByText("General")).toBeInTheDocument();
    expect(screen.getByText("Hardware")).toBeInTheDocument();
    expect(screen.getByText("Cooling")).toBeInTheDocument();
  });

  test("shows module and pool destinations without Tanks for containers", () => {
    (useMinerHosting as Mock).mockReturnValue({ mode: "direct", isFleetHosted: false });
    (useDeviceType as Mock).mockReturnValue("container");

    render(<AppNavigationItems onClick={vi.fn()} pageName="hashrate" />);

    expect(screen.queryByText("Tanks")).not.toBeInTheDocument();
    expect(screen.getByText("Modules")).toBeInTheDocument();
    expect(screen.getByText("Pools")).toBeInTheDocument();
  });

  test("uses the container index route for Home in container mode", () => {
    (useMinerHosting as Mock).mockReturnValue({ mode: "direct", isFleetHosted: false });
    (useDeviceType as Mock).mockReturnValue("container");
    const onClick = vi.fn();

    render(<AppNavigationItems onClick={onClick} pageName="" />);

    fireEvent.click(screen.getByText("Home"));

    expect(onClick).toHaveBeenCalledWith("");
  });

  test("hides Logs for a fleet-hosted container without a controller log source", () => {
    (useMinerHosting as Mock).mockReturnValue({ mode: "fleet", isFleetHosted: true, adapter: {} });
    (useDeviceType as Mock).mockReturnValue("container");
    const { rerender } = render(<AppNavigationItems onClick={vi.fn()} pageName="hashrate" />);
    expect(screen.queryByText("Logs")).not.toBeInTheDocument();
    expect(screen.getByText("Settings")).toBeInTheDocument();

    (useMinerHosting as Mock).mockReturnValue({
      mode: "fleet",
      isFleetHosted: true,
      adapter: { getControllerLogs: vi.fn() },
    });
    rerender(<AppNavigationItems onClick={vi.fn()} pageName="hashrate" />);
    expect(screen.getByText("Logs")).toBeInTheDocument();

    (useMinerHosting as Mock).mockReturnValue({
      mode: "fleet",
      isFleetHosted: true,
      adapter: {},
      controllerRecords: { readLogs: vi.fn() },
    });
    rerender(<AppNavigationItems onClick={vi.fn()} pageName="hashrate" />);
    expect(screen.getByText("Logs")).toBeInTheDocument();
  });

  test("keeps Logs for a fleet-hosted rig", () => {
    (useMinerHosting as Mock).mockReturnValue({ mode: "fleet", isFleetHosted: true, adapter: {} });
    render(<AppNavigationItems onClick={vi.fn()} pageName="hashrate" />);
    expect(screen.getByText("Logs")).toBeInTheDocument();
  });

  test("keeps the rig navigation unchanged", () => {
    (useMinerHosting as Mock).mockReturnValue({ mode: "direct", isFleetHosted: false });

    render(<AppNavigationItems onClick={vi.fn()} pageName="hashrate" />);

    expect(screen.queryByText("Tanks")).not.toBeInTheDocument();
    expect(screen.queryByText("Modules")).not.toBeInTheDocument();
    expect(screen.queryByText("Pools")).not.toBeInTheDocument();
  });
});
