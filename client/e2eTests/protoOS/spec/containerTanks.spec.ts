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
    // The map drops the last health sample after a board has been offline for two minutes.
    for (const [moduleNumber, state, minHealthSamples] of [
      [4, "MINING_STATE_IDLE", 3],
      [9, "MINING_STATE_DISCONNECTED", 0],
    ] as const) {
      const boards = tank?.modules?.find((module) => module.id === moduleNumber)?.slots?.map((slot) => slot.hashboard);
      expect(boards).toHaveLength(3);
      expect(boards?.map((board) => board?.miningState)).toEqual([state, state, state]);
      const samples = boards?.flatMap((board) => board?.health ?? []) ?? [];
      expect(samples.length).toBeGreaterThanOrEqual(minHealthSamples);
      for (const sample of samples) {
        expect(sample.hashrailOk).toBe(false);
        expect(sample.refclksOk).toBe(false);
        expect(sample.errors ?? []).toEqual([]);
      }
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
