import { expect, test } from "@playwright/test";
import { HashboardIdentifyLEDMode } from "../../../src/protoOS/api/adapters/mdkV2/generated/proto/mdk/v2/hashboard_pb";
import { ContainerStandalonePage } from "../pages/containerStandalone";

test("the module row menu keeps keyboard focus with the selected row", async ({ page, isMobile }) => {
  const container = new ContainerStandalonePage(page);
  await container.checkModuleRowMenuTabOrder(isMobile);
});

test("stop blinking LEDs from the module dialog targets only that module", async ({ page }) => {
  const container = new ContainerStandalonePage(page);

  const boards = await test.step("Open the first module and identify its three boards", () => container.openModule());

  await test.step("Cancel a command with the keyboard and pointer", () => container.checkModuleMenuFocus());

  await test.step("Confirm the LED command and return to the same module", async () => {
    const request = await container.stopModuleBlinking();
    expect(request?.mode).toBe(HashboardIdentifyLEDMode.HASHBOARD_IDENTIFY_LED_MODE_OFF);
    expect(request?.scope?.identifiers).toEqual(boards.map((board) => board.identifier).sort());
  });
});

test("the module table shows the selection and keeps the actions visible below the toast", async ({ page }) => {
  const container = new ContainerStandalonePage(page);

  const boards = await test.step("Select two modules and choose Stop blinking LEDs", () =>
    container.selectTwoModules());

  await test.step("Confirm the command and check all six board identifiers", async () => {
    const request = await container.confirmStopBlinkingOnTwoModules();
    expect(request?.mode).toBe(HashboardIdentifyLEDMode.HASHBOARD_IDENTIFY_LED_MODE_OFF);
    expect(request?.scope?.identifiers).toEqual(boards.map((board) => board.identifier).sort());
  });
});

test("the module command toast stays above the selected hashboard controls", async ({ page }) => {
  const container = new ContainerStandalonePage(page);

  const boards = await test.step("Open the first module", () => container.openModule());

  await test.step("Select one hashboard for pool actions", () => container.selectFirstHashboard());

  await test.step("Stop blinking on the whole module and keep the board selection", async () => {
    const request = await container.stopModuleBlinking();
    expect(request?.mode).toBe(HashboardIdentifyLEDMode.HASHBOARD_IDENTIFY_LED_MODE_OFF);
    expect(request?.scope?.identifiers).toEqual(boards.map((board) => board.identifier).sort());
    await container.expectHashboardSelectionBelowToast();
  });
});
