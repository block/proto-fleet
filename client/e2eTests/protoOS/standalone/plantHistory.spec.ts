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
  await page
    .getByRole("group", { name: "Systems sections" })
    .getByRole("button", { name: "Alarms", exact: true })
    .click();
  const history = page.locator("details").filter({ has: page.getByText("Plant history", { exact: true }) });
  await history.getByText("Plant history", { exact: true }).click();

  await test.step("read a truncated start and page to an alarm that already cleared", async () => {
    await expect(history.getByText("Coolant low pressure", { exact: true })).toBeVisible();
    await expect(
      history
        .getByRole("group", { name: "Plant history views" })
        .getByRole("button", { name: "Alarms", pressed: true }),
    ).toBeVisible();
    await expect(history.getByText(/Already active by/)).toBeVisible();
    await history.getByRole("button", { name: "Older alarms" }).click();
    await expect(history.getByText("Fan overload")).toBeVisible();
    await expect(history.getByText(/Cleared \d/)).toBeVisible();
    await history.getByRole("button", { name: "Newer alarms" }).click();
    await expect(history.getByText("Coolant low pressure", { exact: true })).toBeVisible();
  });

  await test.step("refresh the open history after the pressure alarm clears", async () => {
    const lastRead = history.getByText(/Last checked .*\d/);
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
    await expect(history.getByRole("alert")).toContainText("Showing previous results.");
    await expect(lastRead).toHaveText(previousStatus);
    await history.getByRole("button", { name: "Try again" }).click();
    const episode = history.getByRole("listitem").filter({ hasText: "Coolant low pressure" });
    await expect(episode.getByText(/Cleared \d/)).toBeVisible();
    await expect(history.getByText(/Active at last check/)).toHaveCount(0);
  });

  await test.step("read fan fault details and a recorded PDU code change", async () => {
    await history.getByRole("button", { name: "Faults" }).click();
    const fan = history.getByRole("listitem").filter({ hasText: "Fan 2 · Fault detected" });
    await fan.getByText("Fan 2 · Fault detected", { exact: true }).click();
    await expect(fan.getByText("Fault code: 4")).toBeVisible();
    await expect(fan.getByText("Error flags: Unavailable")).toBeVisible();
    await expect(history.getByText("Power distribution unit 1 · Fault status unknown")).toBeVisible();
    await expect(history.getByText("Power distribution unit 1 · Fault cleared")).toBeVisible();
    await history.getByText("Power distribution unit 1 · Fault cleared", { exact: true }).click();
    await expect(history.getByText("Fault code: 7 to 0")).toBeVisible();
    await history.getByRole("button", { name: "Older faults" }).click();
    await expect(history.getByText("Power distribution unit 2 · Fault detected", { exact: true })).toHaveCount(1);
    await expect(history.getByRole("button", { name: "Older faults" })).toHaveCount(0);
    await history.getByRole("button", { name: "Newer faults" }).click();
    await expect(history.getByText("Power distribution unit 1 · Fault cleared", { exact: true })).toBeVisible();
    await expect(history.getByText(/Last reading .*out of date/)).toBeVisible();
  });

  await test.step("read the pump setpoint and reported alarm transition", async () => {
    await history.getByRole("button", { name: "Events" }).click();
    await history.getByText("Operating settings", { exact: true }).click();
    await expect(
      history.getByRole("term").filter({ hasText: "Coolant pump speed" }).locator("..").getByRole("definition"),
    ).toHaveText("49.9 Hz");
    await expect(history.getByText("Coolant low pressure · Coolant pump")).toBeVisible();
    await expect(history.getByText("Alarm cleared")).toBeVisible();
    await expect(history.getByText(/Last reading .*out of date/)).toBeVisible();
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
    await history.getByRole("button", { name: "Alarms", exact: true }).click();
    await expect(history.getByRole("alert")).toContainText("The device is no longer paired.");
    await history.getByRole("button", { name: "Try again" }).click();
    await expect(history.getByText("Coolant low pressure", { exact: true })).toBeVisible();
    await history.getByRole("button", { name: "Events" }).click();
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
    await history.getByRole("button", { name: "Alarms", exact: true }).click();
    await expect(history.getByRole("alert")).toHaveText("This connection does not provide alarm history.");
    await expect(page.getByRole("region", { name: "Container alarms", exact: true })).toBeVisible();

    await page.unroute(historyRpc);
    await page.route(historyRpc, (route) =>
      route.fulfill(protoResponse(ListContainerPlantAlarmEpisodesResponseSchema)),
    );
    await history.getByRole("button", { name: "Try again" }).click();
    await expect(history.getByText("No recorded alarms.")).toBeVisible();
    await expect(history.getByRole("alert")).toHaveCount(0);
  });
});

test.describe("plant history from the simulator", () => {
  test.use({ baseURL: "http://127.0.0.1:18085" });

  test("reads retained alarms, component faults and operating settings", async ({ page }) => {
    await new ContainerStandalonePage(page).openSystem();
    await page.getByRole("button", { name: "Alarms", exact: true }).click();
    const history = page.locator("details").filter({ has: page.getByText("Plant history", { exact: true }) });

    await test.step("show all three history views in one row", async () => {
      const disclosure = history.getByText("Plant history", { exact: true });
      expect(await disclosure.evaluate((el) => el.getBoundingClientRect().height)).toBeGreaterThanOrEqual(44);
      await disclosure.click();
      const buttons = history.getByRole("button", { name: /^(Alarms|Faults|Events)$/ });
      await expect(buttons).toHaveCount(3);
      const rows = await buttons.evaluateAll(
        (tabs) => new Set(tabs.map((tab) => tab.getBoundingClientRect().top)).size,
      );
      expect(rows).toBe(1);
    });

    await test.step("read active and cleared episodes from the simulator", async () => {
      const active = history.getByRole("listitem").filter({ hasText: "Tank B outlet over temperature" });
      await expect(active.getByText(/Active at last check/)).toBeVisible();
      const cleared = history.getByRole("listitem").filter({ hasText: "High-pressure alarm" });
      await expect(cleared.getByText(/Cleared \d/)).toBeVisible();
    });

    await test.step("read the fault code returning to zero", async () => {
      await history.getByRole("button", { name: "Faults" }).click();
      const component = history.getByRole("listitem").filter({ hasText: "Air conditioner 2 · Low-pressure alarm" });
      const flags = component.getByText("Error flags: 0x8");
      await expect(flags).toBeHidden();
      await component.getByText("Air conditioner 2 · Low-pressure alarm", { exact: true }).click();
      await expect(component.getByText("Fault code: 7")).toBeVisible();
      await expect(flags).toBeVisible();
      await expect(history.getByText("Air conditioner 1 · No faults reported")).toBeVisible();
      const cleared = history.getByRole("listitem").filter({ hasText: "Air conditioner 1 · Fault cleared" });
      await expect(cleared).toHaveCount(1);
      await expect(cleared.getByText("Error flags: 0x4 to 0x0")).toBeHidden();
      await cleared.getByText("Air conditioner 1 · Fault cleared", { exact: true }).click();
      await expect(cleared.getByText("Error flags: 0x4 to 0x0")).toBeVisible();
      await expect(cleared.getByText("Fault code: 7 to 0")).toBeVisible();
    });

    await test.step("inspect operating settings alongside the event history", async () => {
      await history.getByRole("button", { name: "Events" }).click();
      const detected = history.getByRole("listitem").filter({ hasText: "Air conditioner 2 · Fault detected" });
      await expect(detected).toHaveCount(1);
      await expect(detected.getByText("Error flags: 0x0 to 0x8")).toBeHidden();
      await detected.getByText("Air conditioner 2 · Fault detected", { exact: true }).click();
      await expect(detected.getByText("Error flags: 0x0 to 0x8")).toBeVisible();
      await expect(history.getByText("Alarm cleared")).toBeVisible();
      await history.getByText("Operating settings", { exact: true }).click();
      await expect(
        history.getByRole("term").filter({ hasText: "Coolant pump speed" }).locator("..").getByRole("definition"),
      ).toHaveText("50 Hz");
    });
  });
});
