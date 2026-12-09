import { expect, test } from "@playwright/test";
import { BasePage } from "../pages/base";

test.use({ storageState: { cookies: [], origins: [] } });

test("finds the new toast when previous notifications disappear during inspection", async ({ page, isMobile }) => {
  await page.setContent(`
    <div id="notifications">
      <div data-testid="toast">Previous group created</div>
      <div id="expiring" data-testid="toast">Another group created</div>
    </div>
  `);
  await page.evaluate(() => {
    const expiring = document.getElementById("expiring")!;
    const measure = expiring.getBoundingClientRect.bind(expiring);
    expiring.getBoundingClientRect = () => {
      const rect = measure();
      queueMicrotask(() => {
        document.getElementById("notifications")!.innerHTML =
          '<div data-testid="toast">Group "new group" created</div>';
      });
      return rect;
    };
  });

  await new BasePage(page, isMobile).validateTextInToast('Group "new group" created', 2_000);
});

for (const testId of ["toast", "grouped-toaster-header", "toaster-container"]) {
  test(`waits for visible ${testId} text and normalizes whitespace`, async ({ page, isMobile }) => {
    await page.setContent(`<div data-testid="${testId}" hidden>Group\n  "new group" created</div>`);
    const base = new BasePage(page, isMobile);
    await expect(base.validateTextInToast('Group "new group" created', 200)).rejects.toThrow();
    await page.getByTestId(testId).evaluate((element) => {
      element.removeAttribute("hidden");
    });
    await base.validateTextInToast('Group "new group" created', 2_000);
  });
}

for (const width of [393, 1600]) {
  test(`clears stacked notifications without invoking their actions at width ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 852 });
    await page.setContent(`
      <button id="clear" style="position:fixed;bottom:20px;right:20px">Clear all filters</button>
      <output id="result"></output>
      <div id="notifications"></div>
      <script>
        const notifications = document.getElementById('notifications');
        for (let index = 0; index < 3; index++) {
          const toast = document.createElement('div');
          toast.dataset.testid = 'toast';
          toast.style.cssText = 'position:fixed;bottom:0;right:0;width:300px;height:100px;background:white;z-index:10';
          toast.innerHTML = '<button aria-label="Dismiss notification">Close</button><button>View details</button>';
          toast.querySelector('[aria-label]').onclick = () => {
            toast.style.opacity = '0';
            setTimeout(() => toast.remove(), 100);
          };
          toast.querySelector('button:last-child').onclick = () => document.getElementById('result').textContent = 'Action invoked';
          notifications.appendChild(toast);
        }
        document.getElementById('clear').onclick = () => document.getElementById('result').textContent += 'Filters cleared';
      </script>
    `);
    await new BasePage(page, width < 600).clickClearAllFilters();
    await expect(page.getByTestId("toast")).toHaveCount(0);
    await expect(page.locator("#result")).toHaveText("Filters cleared");
  });
}

test("dismisses a collapsed notification group without invoking its retry action", async ({ page }) => {
  await page.setContent(`
    <div data-testid="toaster-container">
      <div data-testid="grouped-toaster-header">An operation failed</div>
      <div id="expanded" hidden>
        <div data-testid="toast"><button id="retry">Retry</button></div>
        <button id="dismiss">Dismiss</button>
      </div>
    </div>
    <output id="result"></output>
    <script>
      document.querySelector('[data-testid="grouped-toaster-header"]').onclick = () => document.getElementById('expanded').hidden = false;
      document.getElementById('retry').onclick = () => document.getElementById('result').textContent = 'Retried';
      document.getElementById('dismiss').onclick = () => document.querySelector('[data-testid="toaster-container"]').remove();
    </script>
  `);
  await new BasePage(page).clearToasts();
  await expect(page.getByTestId("toaster-container")).toHaveCount(0);
  await expect(page.locator("#result")).toBeEmpty();
});

test("clears filters while dismissed toast exits remain mounted", async ({ page }) => {
  await page.setViewportSize({ width: 393, height: 852 });
  await page.setContent(`
    <button id="clear" style="position:fixed;bottom:20px;right:20px">Clear all filters</button>
    <output id="result"></output>
    <div id="notifications"></div>
    <script>
      for (let index = 0; index < 6; index++) {
        const wrapper = document.createElement('div');
        wrapper.style.cssText = 'position:fixed;bottom:0;right:0;width:300px;height:100px;background:white;z-index:10';
        wrapper.innerHTML = '<div data-testid="toast"><button aria-label="Dismiss notification">Close</button></div>';
        wrapper.querySelector('button').onclick = () => {
          wrapper.style.opacity = '0';
          wrapper.style.pointerEvents = 'none';
          wrapper.setAttribute('aria-hidden', 'true');
        };
        document.getElementById('notifications').appendChild(wrapper);
      }
      document.getElementById('clear').onclick = () => document.getElementById('result').textContent = 'Filters cleared';
    </script>
  `);
  await new BasePage(page, true).clickClearAllFilters();
  await expect(page.locator("#result")).toHaveText("Filters cleared");
  await expect(page.getByRole("button", { name: "Dismiss notification" })).toHaveCount(0);
  await expect(page.getByTestId("toast")).toHaveCount(6);
});
