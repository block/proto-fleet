import { afterEach, expect, test, vi } from "vitest";
import { MdkV2Adapter } from "./MdkV2Adapter";

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

test("bounds a hung ASIC request and permits a later refresh", async () => {
  vi.useFakeTimers();
  const fetch = vi
    .fn()
    .mockImplementationOnce(() => new Promise(() => {}))
    .mockResolvedValue(Response.json({ asics: [{ index: 0, temperatureDc: 600 }] }));
  vi.stubGlobal("fetch", fetch);
  const adapter = MdkV2Adapter.fromConfig({ baseUrl: "https://fleet.example/ct1", protocol: "rest" });
  const pending = expect(adapter.getHashboardStatus(["aa:bb:cc:00:00:01"])).rejects.toThrow(/did not respond/);
  await vi.advanceTimersByTimeAsync(10_000);
  await pending;
  expect(fetch.mock.calls[0][1].signal.aborted).toBe(true);
  expect((await adapter.getHashboardStatus(["aa:bb:cc:00:00:01"]))[0].asicTelemetry).toHaveLength(1);
});
