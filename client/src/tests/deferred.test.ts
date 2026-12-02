import { describe, expect, test } from "vitest";

import { createDeferred } from "./deferred";

describe("createDeferred", () => {
  test("resolves its promise with the supplied value", async () => {
    const deferred = createDeferred<string>();
    deferred.resolve("done");
    await expect(deferred.promise).resolves.toBe("done");
  });

  test("rejects its promise with the supplied reason", async () => {
    const deferred = createDeferred();
    const reason = new Error("failed");
    deferred.reject(reason);
    await expect(deferred.promise).rejects.toBe(reason);
  });

  test("stays pending until the test settles it", async () => {
    const deferred = createDeferred();
    let settled = false;
    void deferred.promise.then(() => (settled = true));
    await Promise.resolve();
    expect(settled).toBe(false);

    deferred.resolve();
    await deferred.promise;
    expect(settled).toBe(true);
  });
});
