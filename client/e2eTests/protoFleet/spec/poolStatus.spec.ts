import { expect, test } from "@playwright/test";
import { mockPoolStatuses } from "../helpers/poolStatusMocks";
import { PoolStatusPage } from "../pages/poolStatus";

for (const theme of ["light", "dark"] as const) {
  test(`pool comparison and recovery remain independent (${theme})`, async ({ context, page }, testInfo) => {
    await page.emulateMedia({ colorScheme: theme });
    const mock = await mockPoolStatuses(context);
    const miners = new PoolStatusPage(page);
    await page.goto("/fleet/miners");
    await expect(page.locator("body")).toHaveAttribute("data-theme", theme);
    await miners.expectPool("Verified miner", "Production");
    await miners.expectPool("Different settings miner", "Settings differ");
    await miners.expectPool("Failed update miner", "Not verified");
    await miners.expectPool("Updating miner", "Updating…");
    await miners.expectPool("Recovery required miner", "Production");
    await expect(miners.row("Updating miner").getByTestId("pool-configuration-progress")).toBeVisible();
    await expect(miners.row("Recovery required miner").getByTestId("status")).toHaveText("Needs attention");
    await expect(page.getByText("Update failed", { exact: true })).toHaveCount(0);
    expect(mock.readings.flatMap((batch) => batch.targets.map((target) => target.targetId)).sort()).toEqual([
      "42",
      "43",
      "44",
      "46",
    ]);
    await miners.row("Recovery required miner").getByTestId("poolConfiguration").scrollIntoViewIfNeeded();
    await page.screenshot({
      path: testInfo.outputPath(`pool-status-${theme}.png`),
      fullPage: true,
      animations: "disabled",
    });
    await miners.openRecovery();
    await page.screenshot({
      path: testInfo.outputPath(`pool-recovery-${theme}.png`),
      fullPage: true,
      animations: "disabled",
    });
    expect(mock.workspace.unexpected).toEqual([]);
  });
}

test("automatically compares a failed update after active work ends", async ({ context, page }) => {
  const mock = await mockPoolStatuses(context);
  const miners = new PoolStatusPage(page);
  await page.goto("/fleet/miners");
  await miners.expectPool("Updating miner", "Updating…");
  mock.finishUpdate();
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await miners.expectPool("Updating miner", "Settings differ");
  await expect(miners.row("Updating miner").getByTestId("pool-configuration-progress")).toHaveCount(0);
  expect(mock.readings.some((batch) => batch.targets.some((target) => target.targetId === "45"))).toBe(true);
  expect(mock.workspace.unexpected).toEqual([]);
});
