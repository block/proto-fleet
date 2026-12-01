import { expect, test } from "@playwright/test";
import { HashboardOverviewPage } from "../pages/hashboardOverview";

const chipCount = 312;

async function expectFittedBoard(overview: HashboardOverviewPage) {
  await expect.poll(() => overview.visibleChipCount()).toBe(chipCount);
  await expect.poll(() => overview.gridHorizontalOverflow()).toBe(0);
}

test.use({ hasTouch: true });

test("fits all CT1 chips when the board opens", async ({ page, isMobile }) => {
  await page.setViewportSize(isMobile ? { width: 320, height: 568 } : { width: 1280, height: 720 });
  const overview = new HashboardOverviewPage(page);

  await test.step("open Board 1 and see the whole grid without scrolling", async () => {
    await overview.open();
    await expect(overview.chips()).toHaveCount(chipCount);
    await expectFittedBoard(overview);
    await expect(overview.done()).toBeInViewport({ ratio: 1 });
  });

  await test.step("keep the whole grid visible on an ultrawide screen", async () => {
    await page.setViewportSize({ width: 2560, height: 1080 });
    await overview.selectVoltage();
    await expect(overview.chip("F1")).toHaveAccessibleName(/^ASIC F1, Voltage/);
    await expectFittedBoard(overview);
    await expect(overview.done()).toBeInViewport({ ratio: 1 });
  });

  await test.step("fit a short dialog inside the desktop viewport", async () => {
    await overview.resizeDialog(568, 320);
    await expectFittedBoard(overview);
    await expect.poll(async () => (await overview.minimumChipTarget()).height).toBeGreaterThanOrEqual(24);
    await expect(overview.done()).toBeInViewport({ ratio: 1 });
  });
});

for (const { width, height, rootFont } of [
  { width: 393, height: 852, rootFont: 16 },
  { width: 667, height: 375, rootFont: 16 },
  { width: 568, height: 320, rootFont: 16 },
  { width: 320, height: 480, rootFont: 16 },
  { width: 320, height: 480, rootFont: 24 },
  { width: 320, height: 568, rootFont: 24 },
  { width: 568, height: 320, rootFont: 24 },
]) {
  test(`fits all CT1 chips at ${width}×${height} with a ${rootFont} px root font`, async ({ page }) => {
    await page.setViewportSize({ width, height });
    const overview = new HashboardOverviewPage(page);

    await test.step("open Board 1 and see all chips at their minimum height", async () => {
      await overview.open(rootFont);
      await expect(overview.chips()).toHaveCount(chipCount);
      await expectFittedBoard(overview);
      await expect.poll(async () => (await overview.minimumChipTarget()).height).toBeGreaterThanOrEqual(24);
      await expect(overview.done()).toBeInViewport({ ratio: 1 });
    });

    await test.step("select voltage and keep the whole grid visible", async () => {
      await overview.selectVoltage();
      await expect(overview.chip("F1")).toHaveAccessibleName(/^ASIC F1, Voltage/);
      await expectFittedBoard(overview);
      await expect.poll(async () => (await overview.minimumChipTarget()).height).toBeGreaterThanOrEqual(24);
    });
  });
}

test("reaches the board chooser and chips by keyboard with large text", async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 480 });
  const overview = new HashboardOverviewPage(page);
  await overview.open(24);
  await expect(overview.chips()).toHaveCount(chipCount);
  await overview.done().focus();
  await page.keyboard.press("Tab");
  await expect(overview.location()).toBeFocused();
  await page.keyboard.press("Tab");
  await expect(overview.boardChooser(1)).toBeFocused();
  for (const metric of ["Temperature (°C)", "Hashrate (GH/s)", "Frequency (MHz)", "Voltage (mV)"]) {
    await page.keyboard.press("Tab");
    await expect(overview.metric(metric)).toBeFocused();
  }
  await page.keyboard.press("Enter");
  const firstChip = overview.chip("F1");
  await expect(firstChip).toHaveAccessibleName(/^ASIC F1, Voltage/);
  await expect(overview.grid()).toBeFocused();
  await expectFittedBoard(overview);
  await page.keyboard.press("Tab");
  await expect(firstChip).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(overview.liveTelemetry("F1")).toBeVisible();
});

test("selects Board 3 without scrolling the chooser in a short landscape viewport", async ({ page }) => {
  await page.setViewportSize({ width: 667, height: 375 });
  const overview = new HashboardOverviewPage(page);
  await overview.open();
  await overview.boardChooser(1).tap();
  await expect.poll(() => overview.isBoardChoiceHittable(3)).toBe(true);
  await overview.boardChoice(3).tap();
  await expect(overview.boardChooser(3)).toBeInViewport({ ratio: 1 });
  await expect(overview.chips()).toHaveCount(chipCount);
  await expectFittedBoard(overview);
});

test("enlarges chips from board history and pans the rails with the grid", async ({ page, isMobile }) => {
  await page.setViewportSize(isMobile ? { width: 320, height: 568 } : { width: 1280, height: 720 });
  const overview = new HashboardOverviewPage(page);

  await test.step("open board history and select Enlarge chips with a 12 px root font", async () => {
    await overview.open(12);
    await expect(overview.chips()).toHaveCount(chipCount);
    await overview.selectVoltage();
    await expect(overview.chip("F1")).toHaveAccessibleName(/^ASIC F1, Voltage/);
    await overview.scrollToHistory();
    await expect(overview.history()).toBeInViewport();
    await expect(overview.chip("F1")).not.toBeInViewport();
    await expect(overview.enlarge()).toBeInViewport({ ratio: 1 });
    await overview.enlarge().tap();
  });

  await test.step("show the first chip again with a readable voltage and a 44 px touch target", async () => {
    await expect(overview.chip("F1")).toBeInViewport({ ratio: 1 });
    await expect(overview.chipPosition("F1")).toBeVisible();
    await expect(overview.voltageReading("F1")).toBeVisible();
    await expect(overview.voltageReading("F1")).toBeInViewport({ ratio: 1 });
    const minimumTarget = await overview.minimumChipTarget();
    expect(minimumTarget.width).toBeGreaterThanOrEqual(44);
    expect(minimumTarget.height).toBeGreaterThanOrEqual(44);
    await expect(overview.chip("A27")).not.toBeInViewport();
  });

  await test.step("keep both rails aligned with the chip edges at each end of the pan", async () => {
    const expectRailsAligned = async (side: "left" | "right") => {
      for (const rail of ["Top", "Bottom"] as const) {
        const alignment = await overview.railAlignment(rail, side);
        expect(
          Math.abs(alignment.railEdge - alignment.chipEdge),
          `${rail} rail at the ${side} edge`,
        ).toBeLessThanOrEqual(1);
        expect(alignment.gutter, `${rail} rail gutter at the ${side} edge`).toBeGreaterThan(0);
        expect(alignment.visibleEndFits).toBe(true);
        expect(alignment.oppositeEndClipped).toBe(true);
      }
    };
    await expectRailsAligned("left");
    await overview.panRight();
    await expectRailsAligned("right");
  });

  await test.step("open the last chip's live telemetry and return to the overview", async () => {
    await overview.revealLastRow();
    await expect(overview.chip("A27")).toBeInViewport({ ratio: 1 });
    await expect(overview.chipPosition("A27")).toBeVisible();
    await expect(overview.voltageReading("A27")).toBeVisible();
    await expect(overview.voltageReading("A27")).toBeInViewport({ ratio: 1 });
    await overview.chip("A27").tap();
    await expect(overview.liveTelemetry("A27")).toBeVisible();
    await expect(overview.liveTelemetry("A27").getByText(/^385(?:\.0+)? mV$/)).toBeInViewport({ ratio: 1 });
    await overview.dismissTelemetry();
    await expect(overview.liveTelemetry("A27")).toHaveCount(0);
    await expect(overview.fit()).toBeInViewport({ ratio: 1 });
    await overview.fit().tap();
    await expectFittedBoard(overview);
  });
});
