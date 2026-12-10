import { act, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";

import ControllerDiagnostics from "./ControllerDiagnostics";
import type { ControllerDiagnosticsResult } from "@/protoOS/api/adapters/controllerDiagnostics";
import { toCanonicalSystemInfo } from "@/protoOS/api/adapters/mdkV2/normalize";
import type { MinerAdapter } from "@/protoOS/api/adapters/types";
import { useSystemInfo } from "@/protoOS/api/hooks/useSystemInfo";
import type { SystemInfoData } from "@/protoOS/store/contract";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { MinerHostingStub } from "@/protoOS/tests/MinerHostingStub";
import { createDeferred } from "@/tests/deferred";

const hosting = { adapter: {} as MinerAdapter, isFleetHosted: false };

const renderDiagnostics = (view = <ControllerDiagnostics />) =>
  render(view, {
    wrapper: ({ children }) => (
      <MinerHostingStub adapter={hosting.adapter} fleetHosted={hosting.isFleetHosted}>
        {children}
      </MinerHostingStub>
    ),
  });

const now = Date.now();

const withDiagnostics = (getControllerDiagnostics: () => Promise<ControllerDiagnosticsResult>) => {
  hosting.adapter = { getControllerDiagnostics } as unknown as MinerAdapter;
};

const noHaDiagnostics = async (): Promise<ControllerDiagnosticsResult> => ({
  ha: { status: "unsupported" },
  status: { status: "reported", databaseConnected: true },
  controllers: [],
});

const reportResources = ({
  id,
  hostname,
  serialNumber,
  cpu,
}: {
  id?: string;
  hostname?: string;
  serialNumber?: string;
  cpu?: number;
}) =>
  act(() =>
    useMinerStore.getState().systemInfo.setSystemInfo(
      toCanonicalSystemInfo({
        info: {
          id,
          hostname,
          controlBoard: { serialNumber },
          resources: cpu === undefined ? undefined : { hostCpuUsagePercent: cpu },
        },
      }),
    ),
  );

const card = (heading: string) => screen.getByRole("heading", { name: heading }).parentElement!.parentElement!;

describe("ControllerDiagnostics", () => {
  beforeEach(() => {
    hosting.adapter = {} as MinerAdapter;
    hosting.isFleetHosted = false;
    useMinerStore.getState().systemInfo.reset();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  test("renders nothing for adapters without controller diagnostics", () => {
    hosting.adapter = {} as MinerAdapter;
    const { container } = renderDiagnostics();
    expect(container).toBeEmptyDOMElement();
  });

  test("stays hidden and never polls when ProtoOS is embedded in Fleet", () => {
    const getControllerDiagnostics = vi.fn();
    hosting.adapter = { getControllerDiagnostics } as unknown as MinerAdapter;
    hosting.isFleetHosted = true;

    const { container } = renderDiagnostics();

    expect(container).toBeEmptyDOMElement();
    expect(getControllerDiagnostics).not.toHaveBeenCalled();
  });

  test("shows both controllers and keeps stale and missing observations distinct from healthy", async () => {
    withDiagnostics(async () => ({
      ha: {
        status: "reported",
        enabled: true,
        clusterId: "cluster-1",
        identityState: "confirmed",
        inventoryReady: true,
        observedAtMs: now,
        conflicts: [],
      },
      status: { status: "reported", databaseConnected: true },
      controllers: [
        {
          id: "ct1-a",
          local: true,
          reported: true,
          hostname: "controller-a",
          version: "4.2.0",
          role: "primary",
          writePrimary: true,
          roleObservation: { freshness: "fresh", observedAtMs: now },
          reachable: true,
          reachabilityObservation: { freshness: "fresh", observedAtMs: now },
          recovery: { state: "steady", phase: "steady" },
        },
        {
          id: "ct1-b",
          local: false,
          reported: true,
          role: "standby",
          writePrimary: false,
          roleObservation: { freshness: "stale", observedAtMs: now - 300_000 },
          reachable: false,
          recovery: { state: "reconciling", phase: "assignments", expectedBoards: 288, reconciledBoards: 120 },
        },
      ],
    }));

    renderDiagnostics();

    await screen.findByRole("heading", { name: "controller-a" });
    const local = card("controller-a");
    expect(within(local).getByText("This controller")).toBeInTheDocument();
    expect(within(local).getByText("4.2.0")).toBeInTheDocument();
    expect(local.querySelectorAll('[data-observation="fresh"]')).toHaveLength(3);
    expect(within(local).getByTestId("controller-role-status")).toHaveAttribute("data-status", "normal");
    expect(within(local).getByTestId("controller-reachability-status")).toHaveAttribute("data-status", "normal");

    const peer = card("ct1-b");
    expect(within(peer).getByText("Peer controller")).toBeInTheDocument();
    expect(within(peer).getByText("Unreachable")).toBeInTheDocument();
    // Role and write authority share one observation, so both read as stale.
    expect(within(peer).getAllByText("Stale")).toHaveLength(2);
    expect(within(peer).getByText("Not observed")).toBeInTheDocument();
    // A stale or missing observation never borrows the healthy colour of its last value.
    expect(within(peer).getByTestId("controller-role-status")).toHaveAttribute("data-status", "warning");
    expect(within(peer).getByTestId("controller-reachability-status")).toHaveAttribute("data-status", "inactive");
    expect(within(peer).getByText("Reconciling · Board assignments · 120 of 288 boards")).toBeInTheDocument();
    // Only the answering controller reports its own version.
    expect(within(peer).getAllByText("Not reported")).not.toHaveLength(0);
    expect(screen.getByText("Config store").nextSibling).toHaveTextContent("Not reported");
  });

  test("keeps the local controller and names the peer as unreported when HA status is unsupported", async () => {
    withDiagnostics(async () => ({
      ha: { status: "unsupported" },
      status: { status: "reported", databaseConnected: true },
      controllers: [
        { id: "ct1-a", local: true, reported: true, version: "4.2.0", role: "primary", writePrimary: true },
        { local: false, reported: false, role: "unknown" },
      ],
    }));

    renderDiagnostics();

    expect(
      await screen.findByText("This controller does not report HA status, so its peer cannot be shown."),
    ).toBeInTheDocument();
    expect(screen.getByText("High availability").nextSibling).toHaveTextContent("Not supported");
    expect(screen.getByRole("heading", { name: "ct1-a" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Peer controller" })).toBeInTheDocument();
    // Without an HA report the live role is shown without an observation to age.
    expect(document.querySelector("[data-observation]")).toBeNull();
  });

  test("qualifies an unreachable former primary's write authority as last reported", async () => {
    withDiagnostics(async () => ({
      ha: { status: "reported", enabled: true, identityState: "confirmed", inventoryReady: true, conflicts: [] },
      status: { status: "reported", databaseConnected: true },
      controllers: [
        {
          id: "ct1-b",
          local: true,
          reported: true,
          role: "primary",
          writePrimary: true,
          roleObservation: { freshness: "fresh", observedAtMs: now },
        },
        {
          id: "ct1-a",
          local: false,
          reported: true,
          role: "primary",
          writePrimary: true,
          roleObservation: { freshness: "stale", observedAtMs: now - 120_000 },
          reachable: false,
        },
        { id: "ct1-c", local: false, reported: true, role: "primary", writePrimary: true },
      ],
    }));

    renderDiagnostics();

    await screen.findByRole("heading", { name: "ct1-a" });
    const former = card("ct1-a");
    expect(within(former).getByText("Authorized")).toBeInTheDocument();
    expect(within(former).getByTestId("controller-writes-status")).toHaveAttribute("data-status", "warning");
    expect(within(former).getAllByText("Stale")).toHaveLength(2);

    const unobserved = card("ct1-c");
    expect(within(unobserved).getByTestId("controller-writes-status")).toHaveAttribute("data-status", "inactive");
    expect(within(unobserved).getAllByText("Not observed")).toHaveLength(3);

    expect(within(card("ct1-b")).getByTestId("controller-writes-status")).toHaveAttribute("data-status", "normal");
  });

  test("shows the live role without observations when HA is not enabled", async () => {
    useMinerStore.getState().systemInfo.setSystemInfo(toCanonicalSystemInfo({ info: { id: "ct1-a" } }));
    withDiagnostics(async () => ({
      ha: { status: "reported", enabled: false, identityState: "unknown", inventoryReady: false, conflicts: [] },
      status: { status: "reported", databaseConnected: true },
      controllers: [
        { id: "ct1-a", local: true, reported: true, version: "4.2.0", role: "primary", writePrimary: true },
      ],
    }));

    renderDiagnostics();

    await screen.findByRole("heading", { name: "ct1-a" });
    expect(screen.getByText("High availability").nextSibling).toHaveTextContent("Not enabled");
    expect(screen.getByText("Primary")).toBeInTheDocument();
    expect(screen.getByText("No resource readings available.")).toBeVisible();
    expect(document.querySelector("[data-observation]")).toBeNull();
    expect(screen.queryByText("Not observed")).not.toBeInTheDocument();
  });

  test("keeps the first resource failure visible through a retry until a response arrives", async () => {
    vi.useFakeTimers();
    withDiagnostics(noHaDiagnostics);
    const firstRead = createDeferred<SystemInfoData>();
    const retry = createDeferred<SystemInfoData>();
    const refresh = createDeferred<SystemInfoData>();
    const getSystemInfo = vi
      .fn<MinerAdapter["getSystemInfo"]>()
      .mockReturnValueOnce(firstRead.promise)
      .mockReturnValueOnce(retry.promise)
      .mockReturnValueOnce(refresh.promise);
    hosting.adapter.getSystemInfo = getSystemInfo;
    const PollingDiagnostics = () => {
      useSystemInfo({ poll: true, pollIntervalMs: 1_000 });
      return <ControllerDiagnostics />;
    };

    renderDiagnostics(<PollingDiagnostics />);
    expect(screen.getByText("Loading controller resources…")).toBeVisible();
    await act(async () => firstRead.reject(new Error("Request timed out")));
    expect(screen.getByRole("alert")).toHaveTextContent("Could not read controller resources.");

    await act(() => vi.advanceTimersByTimeAsync(1_000));
    expect(getSystemInfo).toHaveBeenCalledTimes(2);
    expect(useMinerStore.getState().systemInfo.resource.status).toBe("loading");
    expect(screen.getByRole("alert")).toHaveTextContent("Could not read controller resources.");
    expect(screen.queryByText("Loading controller resources…")).not.toBeInTheDocument();

    await act(async () => retry.resolve(toCanonicalSystemInfo({ info: { id: "ct1-a" } })));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(screen.getByText("No resource readings available.")).toBeVisible();

    await act(() => vi.advanceTimersByTimeAsync(1_000));
    expect(getSystemInfo).toHaveBeenCalledTimes(3);
    expect(screen.getByText("No resource readings available.")).toBeVisible();
  });

  test("uses controller time for old resource readings and distinguishes zero from missing capacity", async () => {
    const observedAtMs = Date.parse("2026-11-13T10:00:00Z");
    useMinerStore.getState().systemInfo.setSystemInfo(
      toCanonicalSystemInfo({
        info: {
          id: "ct1-b",
          resources: {
            observedAt: new Date(observedAtMs).toISOString(),
            hostCpuUsagePercent: 0,
            hostDiskUsedBytes: "0",
            hostDiskTotalBytes: "0",
            hostMemoryUsedBytes: "0",
            hostMemoryTotalBytes: "1024",
          },
        },
      }),
    );
    withDiagnostics(async () => {
      throw new Error("health read unavailable");
    });
    let controllerNow = NaN;
    hosting.adapter.telemetryNow = () => controllerNow;
    const view = renderDiagnostics();
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not read controller health.");
    const lastReading = screen.getByText(/ct1-b · Last reading/);
    expect(lastReading).toHaveTextContent("Freshness unknown");
    controllerNow = observedAtMs;
    view.rerender(<ControllerDiagnostics />);
    expect(lastReading).not.toHaveTextContent("Freshness unknown");
    expect(lastReading).not.toHaveTextContent("Stale");
    controllerNow += 90_000;
    view.rerender(<ControllerDiagnostics />);
    expect(lastReading).toHaveTextContent("Stale");
    expect(screen.getByText("Host CPU usage").nextElementSibling).toHaveTextContent("0%");
    expect(screen.getByText("Root disk used").nextElementSibling).toHaveTextContent("Not reported");
    expect(screen.getByText("Host memory used").nextElementSibling).toHaveTextContent("0 B of 1.0 KB");
  });

  test("retains omitted readings for the same controller ID and serial number", async () => {
    withDiagnostics(noHaDiagnostics);
    const controller = { id: "ct1-a", serialNumber: "board-a" };
    reportResources({ ...controller, cpu: 12 });
    renderDiagnostics();
    await screen.findByText("High availability");
    const cpu = () => screen.getByText("Host CPU usage").nextElementSibling;

    reportResources(controller);
    expect(cpu()).toHaveTextContent("12%");
    expect(screen.getByRole("alert")).toHaveTextContent(/^Latest resource reading unavailable\.$/);
    reportResources(controller);
    expect(cpu()).toHaveTextContent("12%");
    expect(screen.getByText(/ct1-a · Reading time unknown/)).toBeVisible();

    reportResources({ ...controller, cpu: 18 });
    expect(cpu()).toHaveTextContent("18%");
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  test("retains the last sample through a failed read and retry", async () => {
    withDiagnostics(noHaDiagnostics);
    reportResources({ id: "ct1-a", serialNumber: "board-a", cpu: 12 });
    renderDiagnostics();
    await screen.findByText("High availability");

    act(() => useMinerStore.getState().systemInfo.setError("Request timed out"));
    expect(screen.getByText(/Latest resource reading unavailable/)).toBeVisible();
    act(() => useMinerStore.getState().systemInfo.setPending(true));
    expect(screen.getByText(/Latest resource reading unavailable/)).toBeVisible();
    expect(screen.getByText("Host CPU usage").nextElementSibling).toHaveTextContent("12%");
  });

  test.each([
    {
      change: "the ID changes",
      previous: { id: "ct1-a", serialNumber: "board-a" },
      current: { id: "ct1-b", serialNumber: "board-a" },
    },
    {
      change: "the serial number changes under the same ID",
      previous: { id: "ct1-a", serialNumber: "board-a" },
      current: { id: "ct1-a", serialNumber: "board-b" },
    },
    {
      change: "both reports have only a hostname",
      previous: { hostname: "controller-a", serialNumber: "  " },
      current: { hostname: "controller-a", serialNumber: "  " },
    },
  ])("clears the last reading when $change", async ({ previous, current }) => {
    withDiagnostics(noHaDiagnostics);
    reportResources({ ...previous, cpu: 12 });
    renderDiagnostics();
    await screen.findByText("High availability");
    expect(screen.getByText(`${previous.id ?? previous.hostname} · Reading time unknown`)).toBeVisible();
    expect(screen.getByText("Host CPU usage").nextElementSibling).toHaveTextContent("12%");

    reportResources(current);
    expect(screen.queryByText("Host CPU usage")).not.toBeInTheDocument();
    expect(screen.getByText("No resource readings available.")).toBeVisible();
  });

  test("keeps the last result on screen and lets it go stale when a refresh fails", async () => {
    vi.useFakeTimers();
    const observedAtMs = Date.now();
    const getControllerDiagnostics = vi
      .fn()
      .mockResolvedValueOnce({
        ha: { status: "reported", enabled: true, identityState: "confirmed", inventoryReady: true, conflicts: [] },
        status: { status: "reported", databaseConnected: true },
        controllers: [
          {
            id: "ct1-a",
            local: true,
            reported: true,
            role: "primary",
            roleObservation: { freshness: "fresh", observedAtMs },
            reachable: true,
            reachabilityObservation: { freshness: "fresh", observedAtMs },
          },
        ],
      } satisfies ControllerDiagnosticsResult)
      .mockRejectedValue(Object.assign(new Error("offline"), { status: 503 }));
    hosting.adapter = { getControllerDiagnostics } as unknown as MinerAdapter;

    renderDiagnostics();
    await act(() => vi.advanceTimersByTimeAsync(0));
    expect(screen.getByRole("heading", { name: "ct1-a" })).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();

    await act(() => vi.advanceTimersByTimeAsync(6_000));

    expect(getControllerDiagnostics).toHaveBeenCalledTimes(2);
    expect(screen.getByRole("alert")).toHaveTextContent(
      "Could not refresh controller health. Showing the last health report.",
    );
    expect(screen.getByRole("heading", { name: "ct1-a" })).toBeInTheDocument();
    expect(document.querySelectorAll('[data-observation="fresh"]')).toHaveLength(3);
    expect(screen.queryByText("Stale")).not.toBeInTheDocument();

    // Past the 15-second limit the retained observations read as stale.
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(document.querySelectorAll('[data-observation="stale"]')).toHaveLength(3);
    expect(screen.getAllByText("Stale")).toHaveLength(3);
  });

  test("reports a failed first load", async () => {
    withDiagnostics(() => Promise.reject(Object.assign(new Error("offline"), { status: 503 })));
    renderDiagnostics();
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not read controller health.");
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });
});
