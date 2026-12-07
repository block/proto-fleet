import { expect, test } from "@playwright/test";
import { EditPoolPage } from "../pages/editPool";
import { NewPoolModalPage } from "../pages/newPoolModal";

test.use({ storageState: { cookies: [], origins: [] } });

test("pool setup waits until paired miner telemetry reports no missing pools", async ({ page, isMobile }) => {
  await page.route("http://pool-setup.test/", (route) => route.fulfill({ contentType: "text/html", body: "" }));
  const counts = [3, 1, 0];
  const requests: unknown[] = [];
  await page.route("**/fleetmanagement.v1.FleetManagementService/ListMinerStateSnapshots", (route) => {
    requests.push(route.request().postDataJSON());
    return route.fulfill({ json: { totalMiners: counts[requests.length - 1] } });
  });
  await page.goto("http://pool-setup.test/");
  await new EditPoolPage(page, isMobile).waitForPairedMinersToReportPools();
  expect(requests).toHaveLength(3);
  expect(requests).toEqual(
    counts.map(() => ({
      pageSize: 1,
      filter: { deviceStatus: ["DEVICE_STATUS_NEEDS_MINING_POOL"], pairingStatuses: ["PAIRING_STATUS_PAIRED"] },
    })),
  );
});

test("configuration selection waits for the saved configurations to load", async ({ page, isMobile }) => {
  await page.setContent(`
    <div role="dialog" aria-label="Edit pool configuration">
      <p id="loading">Loading configurations</p>
      <div id="configurations"></div>
    </div>
    <script>
      setTimeout(() => {
        document.getElementById('loading').remove();
        document.getElementById('configurations').innerHTML =
          '<label><input type="radio" name="configuration">Production</label>';
      }, 150);
    </script>
  `);
  const picker = new EditPoolPage(page, isMobile);
  await picker.selectConfiguration("Production");
  await picker.validateSelectedConfiguration("Production");
  await expect(page.getByText("Loading configurations")).toBeHidden();
});

test("saving a configuration returns to the picker with the same dialog title", async ({ page, isMobile }) => {
  await page.setContent(`
    <div role="dialog" aria-label="Create pool configuration" id="editor">
      <div role="group" aria-label="Primary pool"></div>
      <button onclick="document.getElementById('editor').remove(); document.getElementById('picker').hidden = false">Save configuration</button>
    </div>
    <div role="dialog" aria-label="Edit pool configuration" id="picker" hidden>
      <label><input type="radio" name="configuration">Production</label>
    </div>
  `);
  await new NewPoolModalPage(page, isMobile).clickSaveNewPool();
  await expect(page.getByRole("dialog", { name: "Edit pool configuration", exact: true })).toBeVisible();
});
