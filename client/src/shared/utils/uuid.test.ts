import { afterEach, describe, expect, test, vi } from "vitest";

import { newUUID } from "./uuid";

describe("newUUID", () => {
  afterEach(() => vi.unstubAllGlobals());

  test("makes a version 4 UUID when randomUUID is not available", () => {
    const getRandomValues = vi.fn((bytes: Uint8Array) => bytes.fill(0xff));
    vi.stubGlobal("crypto", { getRandomValues });
    expect(newUUID()).toBe("ffffffff-ffff-4fff-bfff-ffffffffffff");
    expect(getRandomValues).toHaveBeenCalledOnce();
  });

  test("makes a different value for each call", () => {
    const first = newUUID();
    expect(first).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/);
    expect(newUUID()).not.toBe(first);
  });
});
