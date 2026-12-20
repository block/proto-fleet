import { type DescMessage, fromBinary, type MessageShape } from "@bufbuild/protobuf";
import { expect, type Locator, type Page, type Response } from "@playwright/test";
import type { V2GetContainerMapResponse } from "../../../src/protoOS/api/adapters/mdkV2/generated/generatedApi";
import { TimeSeriesMetric } from "../../../src/protoOS/api/adapters/mdkV2/generated/proto/mdk/v2/common_pb";
import {
  GetHashboardASICsRequestSchema,
  GetHashboardASICsResponseSchema,
  SetIdentifyLEDRequestSchema,
} from "../../../src/protoOS/api/adapters/mdkV2/generated/proto/mdk/v2/hashboard_pb";
import {
  SetContainerControlRequestSchema,
  SetContainerSetpointRequestSchema,
} from "../../../src/protoOS/api/adapters/mdkV2/generated/proto/mdk/v2/power_pb";
import {
  QueryTimeSeriesRequestSchema,
  QueryTimeSeriesResponseSchema,
} from "../../../src/protoOS/api/adapters/mdkV2/generated/proto/mdk/v2/telemetry_pb";

const connectRequest = <Desc extends DescMessage>(
  response: Response,
  procedure: string,
  schema: Desc,
): MessageShape<Desc> | undefined => {
  const request = response.request();
  if (request.method() !== "POST" || new URL(response.url()).pathname !== procedure) return undefined;
  return fromBinary(schema, request.postDataBuffer() ?? new Uint8Array());
};

type Equipment = "Coolant pump" | "Dry cooler" | "Air conditioner 1" | "Air conditioner 2";

const MANAGE_DIALOGS: Record<Equipment, string> = {
  "Coolant pump": "Manage pump speed settings",
  "Dry cooler": "Manage dry cooler settings",
  "Air conditioner 1": "Manage air conditioner 1 settings",
  "Air conditioner 2": "Manage air conditioner 2 settings",
};

const SETPOINTS: Record<Exclude<Equipment, "Dry cooler">, { name: string; label: string; saved: string }> = {
  "Coolant pump": { name: "coolant_pump_speed_hz", label: "Pump speed (Hz)", saved: "Pump speed" },
  "Air conditioner 1": {
    name: "air_conditioner_1_temp_c",
    label: "Target temperature (°C)",
    saved: "Air conditioner 1 target temperature",
  },
  "Air conditioner 2": {
    name: "air_conditioner_2_temp_c",
    label: "Target temperature (°C)",
    saved: "Air conditioner 2 target temperature",
  },
};

export class ContainerStandalonePage {
  constructor(private page: Page) {}

  tankCard(tank: number) {
    return this.page.getByRole("region", { name: `Tank ${tank}`, exact: true });
  }

  moduleTile(tank: number, module: number, state: string) {
    return this.tankCard(tank).getByRole("button", { name: `Tank ${tank} module ${module}, ${state}`, exact: true });
  }

  async openSystem() {
    await this.page.goto("/systems");
    await expect(this.page.getByRole("heading", { name: "Systems", level: 1, exact: true })).toBeVisible();
    await expect(this.schematic()).toBeVisible();
    await expect(this.schematic().getByLabel("Diagram zoom level", { exact: true })).toHaveText(/^\d+%$/);
  }

  schematic() {
    return this.page.getByRole("region", { name: "Container cooling system schematic", exact: true });
  }

  async openControllers() {
    await this.openSystem();
    await this.page
      .getByRole("group", { name: "Systems sections" })
      .getByRole("button", { name: "Controllers" })
      .click();
    await expect(this.controllers().getByRole("heading", { name: "Controller resources" })).toBeVisible();
  }

  private controllers() {
    return this.page.getByRole("region", { name: "Controllers", exact: true });
  }

  controllerReading(label: string) {
    return this.controllers().getByText(label, { exact: true }).locator("..").getByRole("definition");
  }

  diagramCanvas() {
    return this.schematic().getByRole("group", { name: "Diagram canvas", exact: true });
  }

  async diagramZoom() {
    return Number.parseFloat((await this.schematic().getByLabel("Diagram zoom level", { exact: true }).textContent())!);
  }

  async zoomDiagram(direction: "in" | "out") {
    const before = await this.diagramZoom();
    await this.schematic()
      .getByRole("button", { name: `Zoom ${direction}`, exact: true })
      .click();
    if (direction === "in") await expect.poll(() => this.diagramZoom()).toBeGreaterThan(before);
    else await expect.poll(() => this.diagramZoom()).toBeLessThan(before);
  }

  async fitDiagram() {
    await this.schematic().getByRole("button", { name: "Fit whole diagram", exact: true }).click();
  }

  async zoomDiagramToReadableSize() {
    for (let i = 0; i < 8 && (await this.diagramZoom()) < 100; i++) await this.zoomDiagram("in");
    expect(await this.diagramZoom()).toBeGreaterThanOrEqual(100);
  }

  async diagramTransform() {
    return this.schematic().getByTestId("system-diagram-content").getAttribute("style");
  }

  async dragPump() {
    const box = await this.schematic()
      .getByRole("img", { name: /^Pump speed:/ })
      .boundingBox();
    expect(box).not.toBeNull();
    const start = { x: box!.x + box!.width / 2, y: box!.y + box!.height / 2 };
    await this.page.mouse.move(start.x, start.y);
    await this.page.mouse.down();
    await this.page.mouse.move(start.x - 80, start.y - 60, { steps: 10 });
    await this.page.mouse.up();
  }

  async pinchDiagram() {
    const box = await this.diagramCanvas().boundingBox();
    expect(box).not.toBeNull();
    const client = await this.page.context().newCDPSession(this.page);
    try {
      const center = { x: box!.x + box!.width / 2, y: box!.y + box!.height / 2 };
      const points = (spread: number) => [
        { x: center.x - spread, y: center.y, id: 1 },
        { x: center.x + spread, y: center.y, id: 2 },
      ];
      await client.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: points(35) });
      for (let i = 1; i <= 6; i++)
        await client.send("Input.dispatchTouchEvent", { type: "touchMove", touchPoints: points(35 + i * 12) });
      await client.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
    } finally {
      await client.detach();
    }
  }

  async openHashrate() {
    const historyRead = this.page.waitForResponse((response) => {
      const query = connectRequest(response, "/mdk.v2.TelemetryService/QueryTimeSeries", QueryTimeSeriesRequestSchema);
      return query?.metric === TimeSeriesMetric.HASHRATE && query.identifier === "";
    });
    // Systems has no Container Home tabs to click through, so load the Hashrate view directly.
    await this.page.goto("/hashrate");
    const response = await historyRead;
    expect(response.ok()).toBe(true);
    const data = fromBinary(QueryTimeSeriesResponseSchema, await response.body());
    expect(data.metric).toBe(TimeSeriesMetric.HASHRATE);
    expect(data.unit).toBe("TH/s");
    expect(data.buckets.length).toBeGreaterThan(0);
    const populated = data.buckets.some(
      (bucket) => bucket.time !== undefined && Number.isFinite(bucket.avg) && bucket.avg > 0 && bucket.count > 0n,
    );
    expect(populated).toBe(true);
    const chart = this.page.getByRole("figure", {
      name: "History in TH/s for the selected period. Latest values are listed alongside the chart.",
      exact: true,
    });
    await expect(chart).toBeVisible();
    await expect(chart.locator(".recharts-line-curve")).toHaveCount(1);
    await expect(chart.locator(".recharts-line-curve")).toHaveAttribute("d", /\S+/);
    const readings = this.page.getByRole("region", { name: "Live readings" });
    await expect(readings.getByText(/^[\d,]+\.\d TH\/s$/)).toBeVisible();
    await expect(readings.getByText("12/12 hashboards hashing", { exact: true })).toBeVisible();
  }

  equipmentCard(equipment: Equipment) {
    return this.page.getByRole("region", { name: `${equipment} controls`, exact: true });
  }

  equipmentPower(equipment: Equipment) {
    return this.equipmentCard(equipment).getByRole("checkbox", { name: `${equipment} power`, exact: true });
  }

  manageDialog(equipment: Equipment) {
    return this.page.getByRole("dialog", { name: MANAGE_DIALOGS[equipment], exact: true });
  }

  async openManage(equipment: Equipment) {
    await this.equipmentCard(equipment)
      .getByRole("button", { name: `Manage ${equipment.toLowerCase()}`, exact: true })
      .click();
    const dialog = this.manageDialog(equipment);
    await expect(dialog).toBeVisible();
    await expect(dialog.locator("..")).toHaveCSS("opacity", "1");
    await expect(dialog.getByTestId("modal")).toHaveCSS("opacity", "1");
    return dialog;
  }

  async closeManage(equipment: Equipment) {
    const dialog = this.manageDialog(equipment);
    await dialog.getByRole("button", { name: "Close dialog", exact: true }).click();
    await expect(dialog).toBeHidden();
  }

  async expectResponsiveControls(sideBySide: boolean) {
    await expect(this.equipmentCard("Coolant pump")).toBeVisible();
    await expect(this.equipmentCard("Dry cooler")).toBeVisible();
    const pump = await this.equipmentCard("Coolant pump").boundingBox();
    const cooler = await this.equipmentCard("Dry cooler").boundingBox();
    if (sideBySide) {
      expect(Math.abs(pump!.y - cooler!.y)).toBeLessThan(1);
      expect(cooler!.x).toBeGreaterThan(pump!.x + pump!.width);
    } else {
      expect(cooler!.y).toBeGreaterThan(pump!.y + pump!.height);
    }
    expect(await this.page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  }

  powerConfirmation(equipment: Equipment, enabled: boolean) {
    return this.page.getByRole("dialog", { name: `${enabled ? "Turn on" : "Turn off"} ${equipment}?`, exact: true });
  }

  async cancelEquipmentPower(equipment: Equipment, dismiss: "Cancel" | "Escape") {
    const power = this.equipmentPower(equipment);
    await expect(power).toBeEnabled();
    const enabled = await power.isChecked();
    await power.locator("..").click();
    const confirmation = this.powerConfirmation(equipment, !enabled);
    await expect(confirmation).toBeVisible();
    if (dismiss === "Escape") await this.page.keyboard.press("Escape");
    else await confirmation.getByRole("button", { name: "Cancel", exact: true }).click();
    await expect(confirmation).toBeHidden();
    await expect(this.equipmentCard(equipment)).toBeVisible();
    await expect(power).toBeChecked({ checked: enabled });
  }

  /** Toggles an equipment card's power switch through its confirmation dialog. */
  async setEquipmentPower(equipment: Equipment, enabled: boolean) {
    const name = equipment.toLowerCase().replaceAll(" ", "_");
    const written = this.page.waitForResponse(
      (response) =>
        connectRequest(response, "/mdk.v2.PowerService/SetContainerControl", SetContainerControlRequestSchema)?.name ===
        name,
    );
    const power = this.equipmentPower(equipment);
    await expect(power).toBeEnabled();
    await power.locator("..").click();
    await this.powerConfirmation(equipment, enabled)
      .getByRole("button", { name: enabled ? "Turn on" : "Turn off", exact: true })
      .click();
    const response = await written;
    await expect(power).toBeChecked({ checked: enabled });
    await expect(power).toBeEnabled();
    await expect(
      this.page.getByTestId("toast").filter({ hasText: `${equipment} power turned ${enabled ? "on" : "off"}.` }),
    ).toBeVisible();
    return response;
  }

  tankLights() {
    return this.page
      .getByRole("region", { name: "Tank lights controls", exact: true })
      .getByRole("checkbox", { name: "Tank lights", exact: true });
  }

  /** The Power section's Tank lights card: the same confirmed, re-read write as the cooling cards. */
  async setTankLights(enabled: boolean) {
    const written = this.page.waitForResponse(
      (response) =>
        connectRequest(response, "/mdk.v2.PowerService/SetContainerControl", SetContainerControlRequestSchema)?.name ===
        "tank_led_light",
    );
    const lights = this.tankLights();
    await expect(lights).toBeEnabled();
    await expect(lights).toBeChecked({ checked: !enabled });
    await lights.locator("..").click();
    await this.page
      .getByRole("dialog", { name: `${enabled ? "Turn on" : "Turn off"} Tank lights?`, exact: true })
      .getByRole("button", { name: enabled ? "Turn on" : "Turn off", exact: true })
      .click();
    const response = await written;
    await expect(lights).toBeChecked({ checked: enabled });
    await expect(lights).toBeEnabled();
    await expect(
      this.page.getByTestId("toast").filter({ hasText: `Tank lights turned ${enabled ? "on" : "off"}.` }),
    ).toBeVisible();
    return response;
  }

  async saveAirConditionerTemperature(number: 1 | 2, temperature: number) {
    return this.saveSetpoint(`Air conditioner ${number}`, temperature);
  }

  async savePumpSpeed(speed: number) {
    return this.saveSetpoint("Coolant pump", speed);
  }

  /**
   * Switches the dry cooler to Manual in its Manage modal and saves a fan speed. Save writes the
   * setting first and the mode after the setting's confirming read.
   */
  async saveManualFanSpeed(percent: number) {
    const dialog = await this.openManage("Dry cooler");
    await this.selectCoolerMode("Manual");
    const input = this.manualFanSpeed();
    await expect(input).toBeEnabled();
    await input.fill(String(percent));
    const setpoint = this.page.waitForResponse(
      (response) =>
        connectRequest(response, "/mdk.v2.PowerService/SetContainerSetpoint", SetContainerSetpointRequestSchema)
          ?.name === "dry_cooler_manual_speed_percent",
    );
    const mode = this.page.waitForResponse(
      (response) =>
        connectRequest(response, "/mdk.v2.PowerService/SetContainerControl", SetContainerControlRequestSchema)?.name ===
        "dry_cooler_auto",
    );
    await this.manageSave("Dry cooler").click();
    const [setpointResponse, modeResponse] = await Promise.all([setpoint, mode]);
    await expect(dialog).toBeHidden();
    await expect(this.page.getByTestId("toast").filter({ hasText: "Fan speed saved." })).toBeVisible();
    await expect(this.page.getByTestId("toast").filter({ hasText: "Mode set to Manual." })).toBeVisible();
    return { setpoint: setpointResponse, mode: modeResponse };
  }

  async selectCoolerMode(mode: "Auto" | "Manual") {
    const button = this.manageDialog("Dry cooler").getByRole("button", { name: mode, exact: true });
    await button.click();
    await expect(button).toHaveAttribute("aria-pressed", "true");
  }

  manualFanSpeed() {
    return this.manageDialog("Dry cooler").getByLabel("Fan speed (%)", { exact: true });
  }

  manageSave(equipment: Equipment) {
    return this.manageDialog(equipment).getByRole("button", { name: "Save", exact: true });
  }

  /** Opens the equipment's Manage modal, saves one setpoint, and waits for the modal to close. */
  private async saveSetpoint(equipment: Exclude<Equipment, "Dry cooler">, value: number) {
    const { name, label, saved } = SETPOINTS[equipment];
    const dialog = await this.openManage(equipment);
    await dialog.getByLabel(label, { exact: true }).fill(String(value));
    const written = this.page.waitForResponse(
      (response) =>
        connectRequest(response, "/mdk.v2.PowerService/SetContainerSetpoint", SetContainerSetpointRequestSchema)
          ?.name === name,
    );
    await this.manageSave(equipment).click();
    const response = await written;
    // The modal closes only after the confirming re-read matches the saved value.
    await expect(dialog).toBeHidden();
    await expect(this.page.getByTestId("toast").filter({ hasText: `${saved} saved.` })).toBeVisible();
    return response;
  }

  private async firstTankBoards(moduleIds: number[]) {
    const mapResponse = await this.page.request.get("/api/v2/container/map");
    expect(mapResponse.ok()).toBe(true);
    const map = (await mapResponse.json()) as V2GetContainerMapResponse;
    const modules = map.containerMap?.tanks?.find((tank) => tank.id === 1)?.modules;
    const targets = moduleIds.flatMap((id) => {
      const module = modules?.find((entry) => entry.id === id);
      expect(module).toBeDefined();
      const boards = (module?.slots ?? []).flatMap(({ hashboard }) => (hashboard ? [hashboard] : []));
      expect(boards).toHaveLength(3);
      const positions = boards.map((board) => {
        expect(board.macAddress).toBeTruthy();
        const slot = Number(board.location?.hashboardPosition);
        expect([1, 2, 3]).toContain(slot);
        return { identifier: board.macAddress!, slot };
      });
      expect(new Set(positions.map((target) => target.slot)).size).toBe(3);
      return positions;
    });
    expect(new Set(targets.map((target) => target.identifier)).size).toBe(moduleIds.length * 3);
    return targets;
  }

  async openModule(reload = false) {
    const targets = await this.firstTankBoards([1]);
    const reads = targets.map(({ identifier }) =>
      this.page.waitForResponse(
        (response) =>
          connectRequest(response, "/mdk.v2.HashboardService/GetHashboardASICs", GetHashboardASICsRequestSchema)
            ?.identifier === identifier,
      ),
    );
    const dialog = this.page.getByRole("dialog", { name: "Modules", exact: true });
    const [responses] = await Promise.all([
      Promise.all(reads),
      (async () => {
        if (reload) await this.page.reload();
        else await this.page.goto("/modules/1/1");
        await expect(dialog).toBeVisible();
        await expect(dialog.getByRole("heading", { name: "Hashboards", exact: true })).toBeVisible();
      })(),
    ]);
    for (const [index, response] of responses.entries()) {
      expect(response.ok()).toBe(true);
      const data = fromBinary(GetHashboardASICsResponseSchema, await response.body());
      const position = data.layout?.entries.find((entry) => entry.x === 0 && entry.y === 0);
      expect(position).toBeDefined();
      const asic = data.asics.find((asic) => asic.index === position!.index);
      expect(asic?.temperatureDc).toBeGreaterThan(0);
      const board = dialog
        .getByTestId("card")
        .filter({ has: this.page.getByText(`Board ${targets[index].slot}`, { exact: true }) });
      const cell = board.getByTestId("asic-0-0");
      await expect(cell).toBeVisible();
      // Polling may replace the first response's sample before the assertion.
      // Require a populated numeric reading, not equality to a stale sample.
      await expect.poll(async () => Number(await cell.getAttribute("data-value"))).toBeGreaterThan(0);
    }
    await expect(dialog.getByRole("alert")).toHaveCount(0);
    return targets;
  }

  async checkModuleRowMenuTabOrder(isMobile: boolean) {
    await this.page.goto("/modules");
    const trigger = this.page.getByRole("button", { name: "Actions for T1-P1" });
    const items = this.page.getByTestId("row-actions-menu-popover").getByRole("button", { disabled: false });
    await trigger.press("Enter");
    await expect(items.first()).toBeFocused();
    await this.page.keyboard.press("Shift+Tab");
    if (isMobile) {
      // The phone sheet is a dialog. Tab stays inside it until dismissal.
      await expect(items.last()).toBeFocused();
      await this.page.keyboard.press("Tab");
      await expect(items.first()).toBeFocused();
      await this.page.keyboard.press("Escape");
      await expect(trigger).toBeFocused();
      return;
    }
    await expect(trigger).toBeFocused();
    await expect(trigger).toHaveAttribute("aria-expanded", "false");

    await trigger.press("Enter");
    await expect(items.first()).toBeFocused();
    await items.last().press("Tab");
    await expect(trigger).toBeFocused();
    await expect(trigger).toHaveAttribute("aria-expanded", "false");
  }

  async checkModuleMenuFocus() {
    const dialog = this.page.getByRole("dialog", { name: "Modules", exact: true });
    const actions = dialog.getByRole("button", { name: "Actions for T1-P1" });
    await actions.press("Enter");
    await expect(this.page.getByRole("button", { name: "Stop mining", exact: true })).toBeFocused();
    await this.page.keyboard.press("Tab");
    await expect(this.page.getByRole("button", { name: "Start mining", exact: true })).toBeFocused();
    await this.page.keyboard.press("Escape");
    await expect(actions).toBeFocused();
    await expect(actions).toHaveAttribute("aria-expanded", "false");

    await actions.press("Enter");
    await expect(this.page.getByRole("button", { name: "Stop mining", exact: true })).toBeFocused();
    await this.page.keyboard.press("Enter");
    const confirmation = this.page.getByRole("dialog", { name: "Stop mining", exact: true });
    await expect(confirmation).toBeVisible();
    await this.page.keyboard.press("Escape");
    await expect(confirmation).toBeHidden();
    await expect(actions).toBeFocused();

    await actions.click();
    await this.page.getByRole("button", { name: "Stop mining", exact: true }).click();
    await confirmation.getByRole("button", { name: "Cancel", exact: true }).click();
    await expect(actions).toBeFocused();
  }

  async selectTwoModules() {
    const boards = await this.firstTankBoards([1, 2]);
    await this.page.goto("/modules");
    for (const name of ["T1-P1", "T1-P2"]) {
      await this.page.getByRole("checkbox", { name: `Select ${name}`, exact: true }).check();
    }
    await this.page.getByRole("button", { name: "Actions for selected modules" }).click();
    await this.page.getByText("Stop blinking LEDs", { exact: true }).click();
    return boards;
  }

  private async confirmStopBlinking(dialog: Locator) {
    const procedure = "/mdk.v2.HashboardService/SetIdentifyLED";
    const [response] = await Promise.all([
      this.page.waitForResponse((response) => new URL(response.url()).pathname === procedure),
      dialog.getByRole("button", { name: "Stop blinking LEDs", exact: true }).click(),
    ]);
    expect(response.ok()).toBe(true);
    await expect(dialog).toBeHidden();
    return connectRequest(response, procedure, SetIdentifyLEDRequestSchema);
  }

  private async expectToastAboveSelection(selection: string) {
    const toast = this.page.getByTestId("toast");
    const bar = this.page.getByTestId("action-bar").filter({ hasText: selection });
    await expect(bar).toBeVisible();
    await expect
      .poll(async () => {
        const [notice, actions] = await Promise.all([toast.boundingBox(), bar.boundingBox()]);
        return notice && actions && notice.y + notice.height <= actions.y;
      })
      .toBe(true);
  }

  async confirmStopBlinkingOnTwoModules() {
    const dialog = this.page.getByRole("dialog", { name: "Stop blinking LEDs on 2 modules?" });
    await expect(dialog).toContainText("T1-P1, T1-P2");
    const request = await this.confirmStopBlinking(dialog);
    await expect(this.page.getByTestId("toast").getByRole("status")).toHaveText(
      "Turned off the identification LEDs on 2 modules.",
    );
    await this.expectToastAboveSelection("2 modules selected");
    return request;
  }

  async stopModuleBlinking() {
    const module = this.page.getByRole("dialog", { name: "Modules", exact: true });
    const actions = module.getByRole("button", { name: "Actions for T1-P1" });
    await actions.click();
    const label = "Stop blinking LEDs";
    await this.page.getByText(label, { exact: true }).click();
    const dialog = this.page.getByRole("dialog", { name: label, exact: true });
    await expect(dialog).not.toContainText("T1-P1");
    const request = await this.confirmStopBlinking(dialog);
    await expect(this.page.getByTestId("toast").getByRole("status")).toHaveText("Turned off the identification LEDs.");
    await expect(actions).toBeFocused();
    return request;
  }

  async selectFirstHashboard() {
    await this.page.getByRole("checkbox", { name: "Select Board 1", exact: true }).check();
  }

  async expectHashboardSelectionBelowToast() {
    await expect(this.page.getByRole("checkbox", { name: "Select Board 1", exact: true })).toBeChecked();
    await this.expectToastAboveSelection("1 hashboard selected");
  }

  async expectNoLogin() {
    await expect(this.page.getByTestId("login-button")).toHaveCount(0);
    await expect(this.page.getByTestId("password")).toHaveCount(0);
    await expect(this.page).not.toHaveURL(/\/(login|onboarding)(\/|$)/);
  }
}
