import { expect, test } from "@playwright/test";
import { EditPoolPage } from "../pages/editPool";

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
