import { MemoryRouter } from "react-router-dom";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { beforeEach, expect, test, vi } from "vitest";
import PoolConfigurationStatisticsPage from "./PoolConfigurationStatisticsPage";
import type { PoolConfigurationStatisticsService } from "@/protoOS/api/adapters/poolStatistics";
import type { MinerAdapter } from "@/protoOS/api/adapters/types";
import { asPoolId } from "@/protoOS/store/contract";

const mode = vi.hoisted(() => ({
  adapter: undefined as Pick<MinerAdapter, "getControllerLogs"> | undefined,
  enabled: true,
  recordedSharesUnavailable: false,
  error: undefined as string | undefined,
  staleId: undefined as string | undefined,
}));
beforeEach(() => {
  mode.adapter = undefined;
  mode.enabled = true;
  mode.recordedSharesUnavailable = false;
  mode.error = undefined;
  mode.staleId = undefined;
});
const items = ["Client A", "Client B"].map((name, index) => ({
  id: String(index),
  name,
  revision: "1",
  assignedCount: 3,
  pools: [
    {
      id: asPoolId(`pool:${10 + index}`),
      name: "Primary",
      url: "stratum+tcp://same.pool:3333",
      username: index ? "account.b.worker" : "account.a.worker",
      priority: 0,
      status: "Active",
    },
  ],
}));
vi.mock("./usePoolConfigurationStatistics", async (original) => ({
  ...(await original<typeof import("./usePoolConfigurationStatistics")>()),
  usePoolConfigurationStatistics: (_service: unknown, _duration: unknown, _page: unknown, id?: string) => ({
    enabled: mode.enabled,
    error: mode.error,
    configurations: items,
    selected: items.find((item) => item.id === id),
    readings: (id ? items.filter((item) => item.id === id) : items).map((item) =>
      item.id === mode.staleId
        ? { ...item, pools: [], stale: true }
        : { ...item, recordedSharesUnavailable: mode.recordedSharesUnavailable },
    ),
    history: {
      byPool: {
        "pool:10": { accepted: 9, rejected: 1, acceptanceRate: 0.9, partial: false },
        "pool:11": { accepted: 1, rejected: 9, acceptanceRate: 0.1, partial: false },
      },
      unavailable: [],
    },
    page: 0,
  }),
}));
vi.mock("@/protoOS/contexts/MinerHostingContext", () => ({
  useMinerHosting: () => ({ minerRoot: "/miners/ct1", adapter: mode.adapter }),
}));
vi.mock("@/shared/hooks/useWindowDimensions", () => ({ useWindowDimensions: () => ({ isPhone: false }) }));
const service = {} as PoolConfigurationStatisticsService;
test("summarizes configurations separately, then opens only the selected configuration", () => {
  render(
    <MemoryRouter initialEntries={["/miners/ct1/pools?keep=1"]}>
      <PoolConfigurationStatisticsPage service={service} legacy={<p>Legacy</p>} />
    </MemoryRouter>,
  );
  expect(screen.getByText("90.0%")).toBeInTheDocument();
  expect(screen.getByText("10.0%")).toBeInTheDocument();
  expect(screen.queryByRole("region", { name: "Primary" })).not.toBeInTheDocument();
  fireEvent.click(within(screen.getByRole("row", { name: /Client A/ })).getByText("90.0%"));
  const detail = screen.getByRole("region", { name: "Primary" });
  expect(within(detail).getByText("Username: account.a.worker")).toBeInTheDocument();
  expect(screen.queryByText("Username: account.b.worker")).not.toBeInTheDocument();
  expect(screen.getByRole("link", { name: "Configure pools" })).toHaveAttribute(
    "href",
    "/miners/ct1/settings/mining-pools",
  );
  const breadcrumb = screen.getByRole("navigation", { name: "Breadcrumb" });
  expect(breadcrumb).toHaveTextContent("Pools/Client A");
  const poolsLink = within(breadcrumb).getByRole("link", { name: "Pools" });
  expect(poolsLink).toHaveAttribute("href", "/miners/ct1/pools?keep=1");
  fireEvent.click(poolsLink);
  expect(screen.getByRole("row", { name: /Client B/ })).toBeInTheDocument();
  expect(screen.queryByRole("navigation", { name: "Breadcrumb" })).not.toBeInTheDocument();
});

test("a changed configuration shows its own status while other rows show current statistics", () => {
  mode.staleId = "0";
  render(
    <MemoryRouter>
      <PoolConfigurationStatisticsPage service={service} legacy={<p>Legacy</p>} />
    </MemoryRouter>,
  );
  const stale = within(screen.getByRole("row", { name: /Client A/ }));
  expect(stale.getByText("Configuration changed")).toBeInTheDocument();
  expect(stale.getByText("Unknown")).toBeInTheDocument();
  expect(stale.queryByText("90.0%")).not.toBeInTheDocument();
  expect(within(screen.getByRole("row", { name: /Client B/ })).getByText("10.0%")).toBeInTheDocument();
  fireEvent.click(stale.getByText("Client A"));
  expect(screen.getByRole("alert")).toHaveTextContent("Configuration changed. Waiting for current statistics.");
  expect(screen.queryByText(/No pools configured/)).not.toBeInTheDocument();
});

test("an uncertain mode read does not present legacy-only statistics as complete", async () => {
  mode.enabled = false;
  mode.error = "Could not refresh configurations.";
  render(
    <MemoryRouter>
      <PoolConfigurationStatisticsPage service={service} legacy={<p>Legacy statistics</p>} />
    </MemoryRouter>,
  );
  expect(screen.queryByText("Legacy statistics")).not.toBeInTheDocument();
  fireEvent.click(screen.getByText("Pool switch history"));
  expect(await screen.findByText("Connecting to the controller…")).toBeVisible();
  expect(screen.getByRole("alert")).toHaveTextContent(mode.error);
});

test("keeps the open history and its records when a configuration read fails and recovers", async () => {
  const getControllerLogs = vi.fn<NonNullable<MinerAdapter["getControllerLogs"]>>().mockResolvedValue({
    entries: [
      {
        component: "frigate",
        severity: "warn",
        message: "active pool notify timeout, failing over pool=Part",
        truncated: true,
      },
    ],
    coverage: { state: "retained" },
    limit: 1000,
    fetchedAt: "2026-12-02T10:00:00Z",
    controllerId: "ct1",
  });
  mode.adapter = { getControllerLogs };
  mode.enabled = false;
  const page = () => (
    <MemoryRouter>
      <PoolConfigurationStatisticsPage service={service} legacy={<p>Legacy statistics</p>} />
    </MemoryRouter>
  );
  const { rerender } = render(page());
  expect(screen.getByText("Legacy statistics")).toBeVisible();
  fireEvent.click(screen.getByText("Pool switch history"));
  expect(await screen.findByText("Stopped using a pool")).toBeVisible();

  mode.error = "Could not refresh configurations.";
  rerender(page());
  expect(screen.getByRole("alert")).toHaveTextContent(mode.error);
  expect(screen.getByText("Stopped using a pool")).toBeVisible();

  mode.error = undefined;
  rerender(page());
  expect(screen.getByText("Legacy statistics")).toBeVisible();
  expect(screen.getByText("Stopped using a pool")).toBeVisible();
  expect(getControllerLogs).toHaveBeenCalledTimes(1);

  getControllerLogs.mockResolvedValueOnce({
    entries: [{ component: "frigate", severity: "warn", message: "active pool", truncated: true }],
    coverage: { state: "retained" },
    limit: 1000,
    fetchedAt: "2026-12-02T10:01:00Z",
    controllerId: "ct1",
  });
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  expect(
    await screen.findByText("No pool switches could be identified. Some log entries were cut short."),
  ).toBeVisible();
});

test("shows available pool status alongside a failed share lookup", () => {
  mode.recordedSharesUnavailable = true;
  render(
    <MemoryRouter initialEntries={["/pools?configuration=0"]}>
      <PoolConfigurationStatisticsPage service={service} legacy={<p>Legacy</p>} />
    </MemoryRouter>,
  );
  expect(screen.getByRole("status")).toHaveTextContent("This update did not include the latest share results.");
  expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  expect(within(screen.getByRole("region", { name: "Primary" })).getByText("Active")).toBeInTheDocument();
});
