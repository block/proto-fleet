import { expect, test } from "@playwright/test";
import type { V2GetContainerMapResponse } from "../../../src/protoOS/api/adapters/mdkV2/generated/generatedApi";

test.describe("Container tank health", () => {
  // eslint-disable-next-line playwright/no-skipped-test
  test.skip(!process.env.CT1_BASE_URL, "Requires a ProtoOS server pointed at fake-ct1 (CT1_BASE_URL)");
  test.use({ baseURL: process.env.CT1_BASE_URL });

  test("shows sleeping and offline modules without treating disabled rails as faults", async ({ page, request }) => {
    const response = await request.get("/api/v2/container/map");
    expect(response.ok()).toBe(true);
    const map = (await response.json()) as V2GetContainerMapResponse;
    const tank = map.containerMap?.tanks?.find((tank) => tank.id === 4);
    const sleepingSlots = tank?.modules?.find((module) => module.id === 4)?.slots ?? [];
    expect(sleepingSlots).toHaveLength(3);
    for (const { hashboard } of sleepingSlots) {
      expect(hashboard?.miningState).toBe("MINING_STATE_IDLE");
      expect(hashboard?.health?.hashrailOk).toBe(false);
      expect(hashboard?.health?.refclksOk).toBe(false);
      expect(hashboard?.health?.errors ?? []).toEqual([]);
    }

    // The map drops the last health sample after a board has been offline for two minutes.
    const offlineSlots = tank?.modules?.find((module) => module.id === 9)?.slots ?? [];
    expect(offlineSlots).toHaveLength(3);
    for (const { hashboard } of offlineSlots) {
      expect(hashboard?.miningState).toBe("MINING_STATE_DISCONNECTED");
    }

    await page.goto("/");
    const tank4 = page.getByRole("region", { name: "Tank 4", exact: true });
    await expect(tank4.getByRole("button", { name: "Tank 4 module 4, Sleeping", exact: true })).toBeVisible();
    await expect(tank4.getByRole("button", { name: "Tank 4 module 9, Offline", exact: true })).toBeVisible();
    await expect(tank4.getByRole("button", { name: /Needs attention/ })).toHaveCount(0);
    await expect(tank4.getByRole("button", { name: /Hashing$/ })).toHaveCount(14);

    const tank2 = page.getByRole("region", { name: "Tank 2", exact: true });
    await expect(tank2.getByRole("button", { name: "Tank 2 module 3, Sleeping", exact: true })).toBeVisible();
    await expect(tank2.getByRole("button", { name: "Tank 2 module 6, Offline", exact: true })).toBeVisible();
    await expect(tank2.getByRole("button", { name: "Tank 2 module 11, Needs attention", exact: true })).toBeVisible();
    await expect(
      page
        .getByRole("region", { name: "Tank 3", exact: true })
        .getByRole("button", { name: "Tank 3 module 8, Needs attention", exact: true }),
    ).toBeVisible();
  });
});
