import { fromBinary } from "@bufbuild/protobuf";
import { expect, type Locator, type Page } from "@playwright/test";
import { EnqueueRunInCampaignResponseSchema } from "../../../src/protoOS/api/adapters/mdkV2/generated/proto/mdk/v2/runin_pb";
import { ContainerStandalonePage } from "./containerStandalone";

type GridSide = "left" | "right";

export class HashboardOverviewPage {
  constructor(private readonly page: Page) {}

  async open(rootFont?: number, board = 1) {
    const boards = await new ContainerStandalonePage(this.page).openModule();
    if (rootFont !== undefined) {
      await this.page.addStyleTag({ content: `html { font-size: ${rootFont}px !important; }` });
      await expect(this.page.locator("html")).toHaveCSS("font-size", `${rootFont}px`);
    }
    await this.page
      .getByRole("dialog", { name: "Modules", exact: true })
      .getByRole("article", { name: `Board ${board}`, exact: true })
      .getByRole("button", { name: "View", exact: true })
      .click();
    return boards;
  }

  dialog() {
    return this.page.getByRole("dialog", { name: "Hashboards", exact: true });
  }

  async openPerformanceTests() {
    await this.dialog().getByText("Performance tests", { exact: true }).click();
    await expect(this.dialog().getByLabel("Minutes per point")).toBeVisible();
  }

  async startPerformanceTest(watts: string, temperatures: string) {
    await this.dialog().getByLabel("Power targets (W)").fill(watts);
    await this.dialog().getByLabel("Inlet targets (°C, optional)").fill(temperatures);
    const enqueued = this.page.waitForResponse(
      (r) => new URL(r.url()).pathname === "/mdk.v2.RunInService/EnqueueRunInCampaign",
    );
    await this.dialog().getByRole("button", { name: "Start test", exact: true }).click();
    const response = await enqueued;
    expect(response.ok()).toBe(true);
    const { campaign } = fromBinary(EnqueueRunInCampaignResponseSchema, await response.body());
    if (!campaign?.id) throw new Error("No campaign ID in the start response.");
    const card = this.dialog().getByTestId(`performance-run-${campaign.id}`);
    return {
      card,
      cancel: () => card.getByRole("button", { name: "Cancel test" }).click(),
      compare: () => card.getByRole("button", { name: "Compare measurements" }).click(),
      point: (name: string) =>
        card.getByRole("table", { name: "Measured operating points" }).getByRole("row", { name, exact: true }),
    };
  }

  grid() {
    return this.dialog().getByRole("region", { name: "ASIC grid", exact: true });
  }

  chips() {
    return this.grid().getByRole("button", { name: /^ASIC / });
  }

  chip(label: string) {
    return this.grid().getByRole("button", { name: new RegExp(`^ASIC ${label},`) });
  }

  chipPosition(label: string) {
    return this.chip(label).getByText(label, { exact: true });
  }

  voltageReading(label: string) {
    return this.chip(label).getByText(/^\d+(?:\.\d+)?$/);
  }

  location() {
    return this.dialog().getByRole("group", { name: "Board location" });
  }

  metric(name: string) {
    return this.dialog().getByRole("button", { name, exact: true });
  }

  async selectVoltage() {
    const strip = this.dialog().getByTestId("segmented-control").locator("..");
    await expect.poll(() => this.horizontalOverflow(strip)).toBe(0);
    const voltage = this.metric("Voltage (mV)");
    await voltage.tap();
    await expect(voltage).toHaveAttribute("aria-pressed", "true");
  }

  enlarge() {
    return this.dialog().getByRole("button", { name: "Enlarge chips", exact: true });
  }

  fit() {
    return this.dialog().getByRole("button", { name: "Fit board", exact: true });
  }

  done() {
    return this.dialog().getByRole("button", { name: "Done", exact: true });
  }

  boardChooser(board: number) {
    return this.dialog().getByRole("button", { name: `Board ${board}`, exact: true, expanded: false });
  }

  boardChoice(board: number) {
    return this.page.getByRole("button", { name: `Board ${board}`, exact: true, pressed: false });
  }

  async isBoardChoiceHittable(board: number) {
    return this.isCenterHittable(this.boardChoice(board));
  }

  performanceHistory() {
    return this.dialog().getByRole("region", { name: "Board performance history", exact: true });
  }

  async selectHistoryMetric(name: string) {
    await this.performanceHistory().getByRole("button", { name: "Metric", exact: true }).click();
    await this.page.getByRole("option", { name, exact: true }).click();
  }

  history() {
    return this.dialog().getByRole("region", { name: "Board history", exact: true });
  }

  liveTelemetry(label: string) {
    return this.page.getByRole("region", { name: `ASIC ${label} live telemetry`, exact: true });
  }

  async resizeDialog(width: number, height: number) {
    await this.dialog().evaluate(
      (dialog, size) => {
        dialog.style.width = `${size.width}px`;
        dialog.style.height = `${size.height}px`;
      },
      { width, height },
    );
  }

  async scrollToHistory() {
    await this.history().evaluate((history) => history.scrollIntoView());
  }

  async revealLastRow() {
    await this.chip("A27").evaluate((lastChip) => lastChip.scrollIntoView({ block: "end", inline: "nearest" }));
  }

  async dismissTelemetry() {
    await this.page.keyboard.press("Escape");
  }

  async panRight() {
    const grid = this.grid();
    const distance = await this.horizontalOverflow(grid);
    await this.wheelOver(this.chip("F1"), distance, 0);
    await expect.poll(() => grid.evaluate(({ scrollLeft }) => scrollLeft)).toBeGreaterThanOrEqual(distance - 1);
  }

  gridHorizontalOverflow() {
    return this.horizontalOverflow(this.grid());
  }

  private horizontalOverflow(locator: Locator) {
    return locator.evaluate(({ scrollWidth, clientWidth }) => scrollWidth - clientWidth);
  }

  private isCenterHittable(locator: Locator) {
    return locator.evaluate((element) => {
      const { x, y, width, height } = element.getBoundingClientRect();
      return element.contains(document.elementFromPoint(x + width / 2, y + height / 2));
    });
  }

  private async wheelOver(locator: Locator, deltaX: number, deltaY: number) {
    const box = await locator.boundingBox();
    if (!box) throw new Error(`Cannot scroll at ${locator}`);
    await this.page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
    await this.page.mouse.wheel(deltaX, deltaY);
  }

  async visibleChipCount() {
    return this.chips().evaluateAll(
      (buttons) =>
        buttons.filter((button) => {
          const { left, right, top, bottom, width, height } = button.getBoundingClientRect();
          const centerX = left + width / 2;
          const centerY = top + height / 2;
          // Hit the center of each edge to detect clipping and overlap by sticky controls.
          const hitsChip = (x: number, y: number) => button.contains(document.elementFromPoint(x, y));
          return (
            hitsChip(left + 1, centerY) &&
            hitsChip(right - 1, centerY) &&
            hitsChip(centerX, top + 1) &&
            hitsChip(centerX, bottom - 1)
          );
        }).length,
    );
  }

  async minimumChipTarget() {
    return this.chips().evaluateAll((buttons) => {
      const bounds = buttons.map((button) => button.getBoundingClientRect());
      return {
        width: Math.min(...bounds.map(({ width }) => width)),
        height: Math.min(...bounds.map(({ height }) => height)),
      };
    });
  }

  async railAlignment(rail: "Top" | "Bottom", side: GridSide) {
    const horizontalBounds = (element: Element) => {
      const { left, right } = element.getBoundingClientRect();
      return { left, right };
    };
    const [grid, chip, ends] = await Promise.all([
      this.grid().evaluate(horizontalBounds),
      this.chip(side === "left" ? "F1" : "A27").evaluate(horizontalBounds),
      this.grid()
        .getByText(new RegExp(`^${rail}(?:\\s|$)`))
        .evaluateAll((labels) =>
          labels
            .map((label) => {
              const { left, right } = label.getBoundingClientRect();
              return { left, right };
            })
            .sort((a, b) => a.left - b.left),
        ),
    ]);
    const [leftEnd, rightEnd] = ends;
    if (ends.length !== 2) throw new Error(`Expected two ends on the ${rail.toLowerCase()} rail`);
    const visibleEnd = side === "left" ? leftEnd : rightEnd;
    const gutter = side === "left" ? visibleEnd.left - grid.left : grid.right - visibleEnd.right;
    return {
      chipEdge: chip[side],
      railEdge: visibleEnd[side],
      gutter,
      visibleEndFits: visibleEnd.left >= grid.left && visibleEnd.right <= grid.right,
      oppositeEndClipped: side === "left" ? rightEnd.left >= grid.right : leftEnd.right <= grid.left,
    };
  }
}
