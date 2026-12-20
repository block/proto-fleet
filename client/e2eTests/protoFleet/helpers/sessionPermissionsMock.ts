import type { Route } from "@playwright/test";

// These mocked suites seed their fake authority in localStorage instead of a database.
export async function fulfillSessionPermissions(route: Route) {
  const permissions = await route
    .request()
    .frame()
    .evaluate(() => {
      const stored = JSON.parse(localStorage.getItem("proto-fleet-auth") ?? "{}");
      return stored.state?.auth?.permissions ?? [];
    });
  return route.fulfill({ json: { permissions } });
}
