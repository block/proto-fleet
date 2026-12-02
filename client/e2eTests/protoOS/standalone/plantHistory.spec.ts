import { create, type DescMessage, fromBinary, type MessageInitShape, toBinary } from "@bufbuild/protobuf";
import { expect, test } from "@playwright/test";
import {
  GetContainerHealthResponseSchema,
  ListContainerPlantAlarmEpisodesRequestSchema,
  ListContainerPlantAlarmEpisodesResponseSchema,
  ListContainerPlantEventsRequestSchema,
  ListContainerPlantEventsResponseSchema,
  PlantFaultSchema,
} from "../../../src/protoOS/api/adapters/mdkV2/generated/proto/mdk/v2/telemetry_pb";
import { ContainerStandalonePage } from "../pages/containerStandalone";

function protoResponse<S extends DescMessage>(schema: S, fields?: MessageInitShape<S>) {
  return { contentType: "application/proto", body: Buffer.from(toBinary(schema, create(schema, fields))) };
}

test("inspects CT1 alarm episodes and component transitions", async ({ page }) => {
  const historyRpc = "**/mdk.v2.TelemetryService/ListContainerPlantAlarmEpisodes";
  const start = { seconds: 1_795_000_000n, nanos: 0 };
  const end = { seconds: start.seconds + 120n, nanos: 0 };
  let interlockClearedAt: typeof end | undefined;
  await page.route(historyRpc, async (route) => {
    const { pageToken } = fromBinary(ListContainerPlantAlarmEpisodesRequestSchema, route.request().postDataBuffer()!);
    const episode = pageToken
      ? { openingEventId: 2n, name: "Fan overload", startedAt: start, clearedAt: end, componentId: "fan-2" }
      : {
          openingEventId: 3n,
          name: "Coolant low pressure",
          startedAt: end,
          active: !interlockClearedAt,
          clearedAt: interlockClearedAt,
          firstSeenTruncated: true,
          componentId: "coolant-pump",
        };
    await route.fulfill(
      protoResponse(ListContainerPlantAlarmEpisodesResponseSchema, {
        episodes: [episode],
        nextPageToken: pageToken ? "" : "older",
      }),
    );
  });
  await page.route("**/mdk.v2.TelemetryService/ListContainerPlantEvents", async (route) => {
    const { category, limit, range } = fromBinary(
      ListContainerPlantEventsRequestSchema,
      route.request().postDataBuffer()!,
    );
    if (category === "fault") {
      // All records fall in one millisecond. The last record needs the exact protobuf boundary.
      const events = Array.from({ length: 51 }, (_, index) => ({
        id: BigInt(51 - index),
        name: "fault_code",
        componentId: index === 0 ? "pdu-1" : "pdu-2",
        previousNumberValue: index === 0 ? 7 : 0,
        numberValue: index === 0 ? 0 : 4,
        category,
        observedAt: { seconds: end.seconds, nanos: 50 - index },
      }));
      const matches = events.filter((event) => !range?.end || event.observedAt.nanos < range.end.nanos);
      await route.fulfill(protoResponse(ListContainerPlantEventsResponseSchema, { events: matches.slice(0, limit) }));
      return;
    }
    const event = {
      id: 8n,
      name: "Coolant low pressure",
      componentId: "alarm-1",
      affectedComponentId: "coolant-pump",
      previousBoolValue: true,
      boolValue: false,
      category: "alarm",
      observedAt: end,
    };
    await route.fulfill(protoResponse(ListContainerPlantEventsResponseSchema, { events: [event] }));
  });
  await page.route("**/mdk.v2.TelemetryService/GetContainerHealth", async (route) => {
    const response = await route.fetch();
    const health = fromBinary(GetContainerHealthResponseSchema, await response.body());
    if (health.timestamp) Object.assign(health.timestamp, start);
    health.faults = [
      create(PlantFaultSchema, { componentId: "fan-2", code: 4 }),
      create(PlantFaultSchema, { componentId: "pdu-1", code: 0 }),
    ];
    const pump = health.setpoints.find((point) => point.name === "coolant_pump_speed_hz");
    if (!pump) throw new Error("The simulator did not report its pump setpoint");
    pump.value = 49.900000000000006;
    await route.fulfill({ response, body: Buffer.from(toBinary(GetContainerHealthResponseSchema, health)) });
  });

  await new ContainerStandalonePage(page).openSystem();
  await page.getByRole("button", { name: "Alarms", exact: true }).click();
  const history = page.locator("details").filter({ has: page.getByText("Plant diagnostics history", { exact: true }) });
  await history.getByText("Plant diagnostics history", { exact: true }).click();

  await test.step("read a truncated start and page to an alarm that already cleared", async () => {
    await expect(history.getByText("Coolant low pressure", { exact: true })).toBeVisible();
    await expect(history.getByText(/Already active at/)).toBeVisible();
    await history.getByRole("button", { name: "Older alarms" }).click();
    await expect(history.getByText("Fan overload")).toBeVisible();
    await expect(history.getByText(/Cleared ·/)).toBeVisible();
    await history.getByRole("button", { name: "Newer alarms" }).click();
    await expect(history.getByText("Coolant low pressure", { exact: true })).toBeVisible();
  });

  await test.step("refresh the open history after the pressure alarm clears", async () => {
    const lastRead = history.getByText(/Active at last read · .*\d/);
    await expect(lastRead).toBeVisible();
    const previousStatus = await lastRead.innerText();
    interlockClearedAt = { seconds: end.seconds + 60n, nanos: 0 };
    await page.route(
      historyRpc,
      (route) =>
        route.fulfill({
          status: 503,
          json: { code: "unavailable", message: "temporarily unavailable" },
        }),
      { times: 1 },
    );
    await history.getByRole("button", { name: "Refresh" }).click();
    await expect(history.getByRole("alert")).toContainText("Showing the last recorded results.");
    await expect(lastRead).toHaveText(previousStatus);
    await history.getByRole("button", { name: "Retry" }).click();
    const episode = history.getByRole("listitem").filter({ hasText: "Coolant low pressure" });
    await expect(episode.getByText(/Cleared ·/)).toBeVisible();
    await expect(history.getByText(/Active at last read/)).toHaveCount(0);
  });

  await test.step("read fan fault details and a recorded PDU code change", async () => {
    await history.getByRole("button", { name: "Component faults" }).click();
    await expect(history.getByText("fan-2 · Fault code 4 · Error bitmap unavailable")).toBeVisible();
    await expect(history.getByText("pdu-1 · Fault code 0 · Error bitmap unavailable")).toBeVisible();
    await expect(history.getByText("fault code · pdu-1")).toBeVisible();
    await expect(history.getByText("7 → 0 (fault code cleared)")).toBeVisible();
    await history.getByRole("button", { name: "Older events" }).click();
    await expect(history.getByText("fault code · pdu-2", { exact: true })).toHaveCount(1);
    await expect(history.getByRole("button", { name: "Older events" })).toHaveCount(0);
    await history.getByRole("button", { name: "Newer events" }).click();
    await expect(history.getByText("fault code · pdu-1", { exact: true })).toBeVisible();
    await expect(history.getByText(/Observed .* · Stale/)).toBeVisible();
  });

  await test.step("read the pump setpoint and reported alarm transition", async () => {
    await history.getByRole("button", { name: "Plant events" }).click();
    await history.getByText("Plant operating context", { exact: true }).click();
    await expect(history.getByText("coolant pump speed hz · 49.9 Hz")).toBeVisible();
    await expect(history.getByText("Coolant low pressure · coolant-pump")).toBeVisible();
    await expect(history.getByText("Active → Cleared")).toBeVisible();
    await expect(history.getByText(/Observed .* · Stale/)).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  });

  await test.step("preserve a not-found error and allow a new read", async () => {
    await page.route(
      historyRpc,
      (route) =>
        route.fulfill({
          status: 404,
          json: { code: "not_found", message: "The device is no longer paired." },
        }),
      { times: 1 },
    );
    await history.getByRole("button", { name: "Alarm history" }).click();
    await expect(history.getByRole("alert")).toContainText("The device is no longer paired.");
    await history.getByRole("button", { name: "Retry" }).click();
    await expect(history.getByText("Coolant low pressure", { exact: true })).toBeVisible();
    await history.getByRole("button", { name: "Plant events" }).click();
  });

  await test.step("keep the active alarm panel usable when older firmware has no history route", async () => {
    await page.unroute(historyRpc);
    await page.route(historyRpc, (route) =>
      route.fulfill({
        status: 404,
        contentType: "text/plain; charset=utf-8",
        body: "404 page not found\n",
      }),
    );
    await history.getByRole("button", { name: "Alarm history" }).click();
    await expect(history.getByRole("alert")).toHaveText("Alarm history is unavailable on this connection.");
    await expect(page.getByRole("region", { name: "Container alarms", exact: true })).toBeVisible();

    await page.unroute(historyRpc);
    await page.route(historyRpc, (route) =>
      route.fulfill(protoResponse(ListContainerPlantAlarmEpisodesResponseSchema)),
    );
    await history.getByRole("button", { name: "Retry" }).click();
    await expect(history.getByText("No recorded alarms.")).toBeVisible();
    await expect(history.getByRole("alert")).toHaveCount(0);
  });
});

test.describe("plant history from the simulator", () => {
  test.use({ baseURL: "http://127.0.0.1:18085" });

  test("reads retained alarms, component faults and operating settings", async ({ page }) => {
    await new ContainerStandalonePage(page).openSystem();
    await page.getByRole("button", { name: "Alarms", exact: true }).click();
    const history = page
      .locator("details")
      .filter({ has: page.getByText("Plant diagnostics history", { exact: true }) });

    await test.step("read active and cleared episodes from the simulator", async () => {
      await history.getByText("Plant diagnostics history", { exact: true }).click();
      const active = history.getByRole("listitem").filter({ hasText: "Tank B outlet over temperature" });
      await expect(active.getByText(/Active at last read/)).toBeVisible();
      const cleared = history.getByRole("listitem").filter({ hasText: "high-pressure alarm" });
      await expect(cleared.getByText(/Cleared ·/)).toBeVisible();
    });

    await test.step("read the fault code returning to zero", async () => {
      await history.getByRole("button", { name: "Component faults" }).click();
      await expect(history.getByText("air-conditioner-2 · Fault code 7 · Error bitmap 0x8")).toBeVisible();
      await expect(history.getByText("air-conditioner-1 · Fault code 0 · Error bitmap 0x0")).toBeVisible();
      await expect(history.getByText("7 → 0 (fault code cleared)")).toBeVisible();
    });

    await test.step("inspect operating settings alongside the event history", async () => {
      await history.getByRole("button", { name: "Plant events" }).click();
      await expect(history.getByText("Active → Cleared")).toBeVisible();
      await history.getByText("Plant operating context", { exact: true }).click();
      await expect(history.getByText("coolant pump speed hz · 50 Hz")).toBeVisible();
    });
  });
});
