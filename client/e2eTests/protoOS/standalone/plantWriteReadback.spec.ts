import { expect, test } from "@playwright/test";
import type { V2GetContainerControlsResponse } from "../../../src/protoOS/api/adapters/mdkV2/generated/generatedApi";
import { ContainerStandalonePage } from "../pages/containerStandalone";

// The simulator on this port refuses manual fan speed writes (CT1_PLANT_WRITE_SCENARIO).
test.use({ baseURL: "http://127.0.0.1:18086" });

test("a refused manual fan speed leaves the dry cooler in Auto and says so", async ({ page, request }) => {
  const controls = async () =>
    (await (await request.get("/api/v2/power/container/controls")).json()) as V2GetContainerControlsResponse;
  const before = await controls();
  const speed = before.setpoints!.find((item) => item.name === "dry_cooler_manual_speed_percent")!.value;
  expect(before.controls!.find((item) => item.name === "dry_cooler_auto")).toMatchObject({ enabled: true });

  const dashboard = new ContainerStandalonePage(page);
  await dashboard.openSystem();
  const dialog = await dashboard.openManage("Dry cooler");
  await dashboard.selectCoolerMode("Manual");
  await dashboard.manualFanSpeed().fill(String(speed! - 15));
  const modeWrites: string[] = [];
  page.on("request", (sent) => {
    if (new URL(sent.url()).pathname.endsWith("/SetContainerControl")) modeWrites.push(sent.url());
  });
  const refused = page.waitForResponse((response) =>
    new URL(response.url()).pathname.endsWith("/mdk.v2.PowerService/SetContainerSetpoint"),
  );
  await dashboard.manageSave("Dry cooler").click();
  // The write itself succeeds; only its readback confirmation reports the mismatch.
  expect((await refused).ok()).toBe(true);

  await expect(
    dialog.getByText(
      "Controller readback did not match the requested change. Check the current setting before trying again. The mode was not changed; the dry cooler is still in Auto.",
      { exact: true },
    ),
  ).toBeVisible();
  await expect(dashboard.manageSave("Dry cooler")).toBeEnabled();
  // The mode follows only a confirmed speed, so it was never sent.
  expect(modeWrites).toHaveLength(0);
  const after = await controls();
  expect(after.controls!.find((item) => item.name === "dry_cooler_auto")).toMatchObject({ enabled: true });
  expect(after.setpoints!.find((item) => item.name === "dry_cooler_manual_speed_percent")).toMatchObject({
    value: speed,
  });
});
