import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { expect, test } from "@playwright/test";
import {
  MiningState,
  TimeSeriesMetric,
} from "../../../src/protoOS/api/adapters/mdkV2/generated/proto/mdk/v2/common_pb";
import {
  GetContainerMapResponseSchema,
  GetHashboardResponseSchema,
} from "../../../src/protoOS/api/adapters/mdkV2/generated/proto/mdk/v2/hashboard_pb";
import {
  QueryTimeSeriesRequestSchema,
  QueryTimeSeriesResponseSchema,
} from "../../../src/protoOS/api/adapters/mdkV2/generated/proto/mdk/v2/telemetry_pb";
import { HashboardOverviewPage } from "../pages/hashboardOverview";

test("reads each board's performance by MAC and can inspect the period before an outage", async ({ page }) => {
  const overview = new HashboardOverviewPage(page);
  const history = overview.performanceHistory();
  const queries: { mac: string; metric: TimeSeriesMetric; start?: bigint; end?: bigint }[] = [];
  page.on("request", (request) => {
    if (!request.url().endsWith("/mdk.v2.TelemetryService/QueryTimeSeries")) return;
    const body = request.postDataBuffer();
    if (!body) return;
    const query = fromBinary(QueryTimeSeriesRequestSchema, body);
    if (query.identifier)
      queries.push({
        mac: query.identifier,
        metric: query.metric,
        start: query.range?.start?.seconds,
        end: query.range?.end?.seconds,
      });
  });

  const boards = await overview.open();
  const boardMac = (slot: number) => boards.find((board) => board.slot === slot)?.identifier;

  await test.step("see Board 1's numeric history and last health observation", async () => {
    await expect(history.getByRole("figure", { name: /History in TH\/s/ })).toBeVisible();
    await expect(history.locator("time")).toHaveAttribute("datetime", /^\d{4}-\d{2}-\d{2}T/);
    expect(queries[0].mac).toBe(boardMac(1));
  });

  await test.step("inspect the preceding window for the same board", async () => {
    await history.getByRole("button", { name: "Earlier" }).click();
    await expect
      .poll(() => queries.some((query) => query.mac === boardMac(1) && query.end === queries[0].start))
      .toBe(true);
    await expect(history.getByRole("button", { name: "Later" })).toBeEnabled();
    await expect(history.getByRole("figure", { name: /History in TH\/s/ })).toBeVisible();
  });

  await test.step("stop at the simulator's retention limit and return to the oldest available readings", async () => {
    const earlier = history.getByRole("button", { name: "Earlier" });
    const later = history.getByRole("button", { name: "Later" });
    const chart = history.getByRole("figure", { name: /History in TH\/s/ });
    await history.getByRole("button", { name: "5d", exact: true }).click();
    await expect(later).toBeDisabled();
    await expect(chart).toBeVisible();
    await earlier.click();
    await expect(later).toBeEnabled();
    await expect(chart).toBeVisible();
    await earlier.click();
    await expect(history.getByText("This window is older than the history on this controller.")).toBeVisible();
    await expect(earlier).toBeDisabled();
    await expect(chart).toHaveCount(0);
    await later.click();
    await expect(chart).toBeVisible();
  });

  await test.step("switch to Board 2 and see its own live window", async () => {
    await overview.boardChooser(1).click();
    await overview.boardChoice(2).click();
    await expect(history.getByRole("figure", { name: /History in TH\/s/ })).toBeVisible();
    await expect(history.getByRole("button", { name: "Later" })).toBeDisabled();
    expect(queries[queries.length - 1].mac).toBe(boardMac(2));
    await overview.selectHistoryMetric("Board power");
    await expect(history.getByRole("figure", { name: /History in W / })).toBeVisible();
    expect(queries).toContainEqual(expect.objectContaining({ mac: boardMac(2), metric: TimeSeriesMetric.POWER }));
    await overview.selectHistoryMetric("Board temperature");
    await expect(history.getByRole("figure", { name: /History in °C / })).toBeVisible();
    expect(queries).toContainEqual(expect.objectContaining({ mac: boardMac(2), metric: TimeSeriesMetric.TEMPERATURE }));
  });
});

test("opens an offline board with its retained health time and gaps in its history", async ({ page }) => {
  const overview = new HashboardOverviewPage(page);
  const history = overview.performanceHistory();
  const lastOnline = new Date(Math.floor(Date.now() / 1000 - 5 * 60) * 1000).toISOString();
  let offlineMac: string;

  await page.route("**/mdk.v2.HashboardService/GetContainerMap", async (route) => {
    const response = await route.fetch();
    const map = fromBinary(GetContainerMapResponseSchema, await response.body());
    const board = map.containerMap?.tanks
      .find((tank) => tank.id === 1)
      ?.modules.find((module) => module.id === 1)
      ?.slots.find((slot) => slot.hashboard?.location?.hashboardPosition === 1)?.hashboard;
    if (!board) throw new Error("The simulator is missing Board 1 in Tank 1, Module 1.");
    offlineMac = board.macAddress;
    board.health = undefined;
    board.miningState = MiningState.DISCONNECTED;
    await route.fulfill({ response, body: Buffer.from(toBinary(GetContainerMapResponseSchema, map)) });
  });
  await page.route("**/mdk.v2.HashboardService/GetHashboard", async (route) => {
    const response = await route.fetch();
    const detail = fromBinary(GetHashboardResponseSchema, await response.body());
    if (detail.hashboard?.macAddress === offlineMac && detail.hashboard.health?.timestamp) {
      detail.hashboard.health.timestamp.seconds = BigInt(Date.parse(lastOnline) / 1000);
      detail.hashboard.health.timestamp.nanos = 0;
    }
    await route.fulfill({ response, body: Buffer.from(toBinary(GetHashboardResponseSchema, detail)) });
  });
  await page.route("**/mdk.v2.TelemetryService/QueryTimeSeries", async (route) => {
    const query = fromBinary(QueryTimeSeriesRequestSchema, route.request().postDataBuffer()!);
    if (!offlineMac || query.identifier !== offlineMac) return route.continue();
    const end = query.range!.end!.seconds;
    const sparse = create(QueryTimeSeriesResponseSchema, {
      metric: query.metric,
      unit: "TH/s",
      buckets: [
        { time: { seconds: end - 1800n }, avg: 51, count: 1n },
        { time: { seconds: end - 900n }, avg: 0, count: 1n },
      ],
    });
    await route.fulfill({
      contentType: "application/proto",
      body: Buffer.from(toBinary(QueryTimeSeriesResponseSchema, sparse)),
    });
  });

  await overview.open();
  await expect(history.getByRole("time")).toHaveAttribute("datetime", lastOnline);
  await expect(history.getByText(/Last confirmed online/)).toContainText("stale reading");
  await expect(history.getByText("Gaps show periods with missing readings.")).toBeVisible();
  await expect(history.getByRole("list", { name: "Latest series values" })).toContainText("0.0 TH/s");
});
