import { expect, test } from "@playwright/test";
import { ContainerStandalonePage } from "../pages/containerStandalone";

test("reads controller resources from the CT1 simulator", async ({ page }) => {
  const container = new ContainerStandalonePage(page);

  await test.step("open the controller diagnostics", () => container.openControllers());

  await test.step("inspect host and firmware readings alongside database health", async () => {
    await expect(container.controllerReading("Host CPU usage")).toHaveText("25%");
    await expect(container.controllerReading("Host memory used")).toHaveText("3.0 GB of 8.0 GB");
    await expect(container.controllerReading("Root disk used")).toHaveText("12.0 GB of 32.0 GB");
    await expect(container.controllerReading("Firmware CPU usage")).toHaveText("10%");
    await expect(container.controllerReading("Firmware memory used")).toHaveText("256.0 MB");
    await expect(container.controllerReading("Database")).toHaveText("Connected");
    await expect(container.unavailableReadingsNotice()).toBeVisible();
  });
});
