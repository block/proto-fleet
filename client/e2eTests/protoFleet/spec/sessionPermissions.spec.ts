import { expect, type Page, test } from "@playwright/test";
import { mockClientWorkspace } from "../helpers/clientWorkspaceMocks";
import { SettingsPage } from "../pages/settings";

const recoveryPath = "/settings/blocking-operations";
const recoveryPermission = "devicewrite:recover";

class RecoverySettingsPage extends SettingsPage {
  async recoveryLink() {
    await this.clickNavigationMenuIfMobile();
    if (this.isMobile) {
      const toggle = this.page.getByRole("button", { name: "Settings menu toggle", exact: true });
      if ((await toggle.getAttribute("aria-expanded")) !== "true") await toggle.click();
    }
    return this.page.getByTestId("secondary-nav").getByRole("link", { name: "Blocking operations", exact: true });
  }

  async expectRecoveryPage() {
    await expect(this.page).toHaveURL(new RegExp(`${recoveryPath}$`));
    await expect(this.page.getByRole("button", { name: "Refresh", exact: true })).toBeVisible();
    await expect(this.page.getByText("No blocking operations.", { exact: true })).toBeVisible();
  }
}

function storedSession(origin: string, permissions: string[]) {
  return {
    cookies: [],
    origins: [
      {
        origin,
        localStorage: [
          {
            name: "proto-fleet-auth",
            value: JSON.stringify({
              state: {
                auth: {
                  isAuthenticated: true,
                  sessionExpiry: new Date(Date.now() + 3_600_000).toISOString(),
                  sessionGeneration: 1,
                  username: "restored-owner",
                  role: "SUPER_ADMIN",
                  permissions,
                  permissionsScope: "org",
                },
              },
              version: 0,
            }),
          },
        ],
      },
    ],
  };
}

async function mockRecoveryList(page: Page) {
  await page.route("**/devicewrite.v1.DeviceWriteRecoveryService/ListBlockingOperations", (route) =>
    route.fulfill({ json: { operations: [] } }),
  );
}

test.describe("Restored session permissions", () => {
  test.use({
    storageState: async ({ baseURL }, provideState) => {
      await provideState(storedSession(new URL(baseURL!).origin, ["miner:read"]));
    },
  });

  test("a pre-upgrade session gains recovery navigation after the server refresh", async ({
    context,
    page,
    isMobile,
  }) => {
    const mock = await mockClientWorkspace(context, true, { fleet: true });
    await page.route("**/auth.v1.AuthService/GetSessionPermissions", (route) =>
      route.fulfill({ json: { permissions: ["miner:read", recoveryPermission] } }),
    );
    await mockRecoveryList(page);
    const settings = new RecoverySettingsPage(page, isMobile);

    await page.goto("/settings/preferences");
    const link = await settings.recoveryLink();
    await expect(link).toBeVisible();
    await link.click();
    await settings.expectRecoveryPage();
    expect(mock.unexpected).toEqual([]);
  });

  test("a pre-upgrade direct recovery link waits for current server permissions", async ({
    context,
    page,
    isMobile,
  }) => {
    const mock = await mockClientWorkspace(context, true, { fleet: true });
    let release!: () => void;
    const pending = new Promise<void>((resolve) => {
      release = resolve;
    });
    await page.route("**/auth.v1.AuthService/GetSessionPermissions", async (route) => {
      await pending;
      await route.fulfill({ json: { permissions: ["miner:read", recoveryPermission] } });
    });
    await mockRecoveryList(page);
    const requested = page.waitForRequest("**/auth.v1.AuthService/GetSessionPermissions");
    try {
      await page.goto(recoveryPath);
      await requested;
      await expect(page.getByRole("button", { name: "Refresh", exact: true })).toHaveCount(0);
      await expect(page).toHaveURL(new RegExp(`${recoveryPath}$`));
      release();
      await new RecoverySettingsPage(page, isMobile).expectRecoveryPage();
      expect(mock.unexpected).toEqual([]);
    } finally {
      release();
    }
  });
});

test.describe("Narrower role removes organization recovery access", () => {
  test.use({
    storageState: async ({ baseURL }, provideState) => {
      await provideState(storedSession(new URL(baseURL!).origin, ["miner:read", recoveryPermission]));
    },
  });

  test("the server projection removes stale recovery navigation and rejects a direct link", async ({
    context,
    page,
    isMobile,
  }) => {
    const mock = await mockClientWorkspace(context, true, { fleet: true });
    let recoveryReads = 0;
    await page.route("**/auth.v1.AuthService/GetSessionPermissions", (route) =>
      route.fulfill({ json: { permissions: ["miner:read"] } }),
    );
    await page.route("**/devicewrite.v1.DeviceWriteRecoveryService/ListBlockingOperations", (route) => {
      recoveryReads++;
      return route.fulfill({ json: { operations: [] } });
    });

    await page.goto(recoveryPath);
    await expect(page).toHaveURL(/\/settings\/preferences$/);
    await expect(page.getByTestId("temperature-button")).toBeVisible();
    const link = await new RecoverySettingsPage(page, isMobile).recoveryLink();
    await expect(link).toHaveCount(0);
    expect(recoveryReads).toBe(0);
    expect(mock.unexpected).toEqual([]);
  });
});
