import { expect, test } from "@playwright/test";
import { HashboardOverviewPage } from "../pages/hashboardOverview";

test("runs, recovers, cancels and compares hashboard performance tests", async ({ page, isMobile }) => {
  test.setTimeout(100_000);
  const board = new HashboardOverviewPage(page);
  // Each project uses its own board on the shared CT1 simulator.
  await board.open(undefined, isMobile ? 2 : 1);
  await board.openPerformanceTests();

  await test.step("cancel a running test after a reload", async () => {
    // Keep the run active through a full reload on slower CI workers.
    const run = await board.startPerformanceTest("900, 1000, 1100, 1200", "25, 30, 35, 40");
    // A previous attempt can still hold the simulator for 32 seconds. Allow one status poll after it finishes.
    await expect(run.card).toHaveAccessibleName(/^(Queued|Running) performance test$/);
    await expect(run.card).toHaveAccessibleName("Running performance test", { timeout: 50_000 });
    await page.reload();
    await board.openPerformanceTests();
    await run.cancel();
    await expect(run.card).toHaveAccessibleName("Canceled performance test");
  });

  await test.step("compare retained measurements for two power targets at the selected temperature", async () => {
    const run = await board.startPerformanceTest("1000, 1200", "30");
    await expect(run.card).toHaveAccessibleName("Complete performance test", { timeout: 20000 });
    await page.reload();
    await board.openPerformanceTests();
    await run.compare();
    await expect(run.point("1,000 30 40 980 24.5")).toBeVisible();
    await expect(run.point("1,200 30 46 1,190 25.87")).toBeVisible();
  });
});
