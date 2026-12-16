import { expect, test, vi } from "vitest";
import { MdkV2Adapter, type MdkV2Client } from "./MdkV2Adapter";

const fixture = () => {
  const result = {
    data: {
      results: [
        { macAddress: "a", applied: true },
        { macAddress: "b", applied: false, message: "disconnected" },
      ],
    },
  };
  const client = {
    miningServiceStartMiningScoped: vi.fn().mockResolvedValue(result),
    miningServiceStopMiningScoped: vi.fn().mockResolvedValue(result),
    miningServiceSetIsolation: vi.fn().mockResolvedValue(result),
    hashboardServiceSetIdentifyLed: vi.fn().mockResolvedValue({ data: { boardsUpdated: 2 } }),
  };
  return { client, adapter: new MdkV2Adapter(client as unknown as MdkV2Client) };
};

const actions = [
  ["start", "miningServiceStartMiningScoped", {}],
  ["stop", "miningServiceStopMiningScoped", {}],
  ["isolate", "miningServiceSetIsolation", { isolated: true }],
  ["clearIsolation", "miningServiceSetIsolation", { isolated: false }],
  ["identify", "hashboardServiceSetIdentifyLed", { mode: "HASHBOARD_IDENTIFY_LED_MODE_BLINK" }],
  ["stopIdentify", "hashboardServiceSetIdentifyLed", { mode: "HASHBOARD_IDENTIFY_LED_MODE_OFF" }],
] as const;

test.each(actions)("%s uses explicit board identities", async (action, method, body) => {
  const { client, adapter } = fixture();
  await adapter.runHashboardAction(action, ["a", "b", "a"]);
  expect(client[method]).toHaveBeenCalledExactlyOnceWith(
    { scope: { identifiers: ["a", "b"] }, ...body },
    expect.anything(),
  );
});

test.each(actions)("%s rejects empty board selections before dispatch", async (action) => {
  const { client, adapter } = fixture();
  await expect(adapter.runHashboardAction(action, [])).rejects.toThrow("No hashboards selected");
  await expect(adapter.runHashboardAction(action, [" "])).rejects.toThrow("No hashboards selected");
  for (const method of Object.values(client)) expect(method).not.toHaveBeenCalled();
});

test("preserves board-level failures", async () => {
  const { adapter } = fixture();
  expect(await adapter.runHashboardAction("stop", ["a", "b"])).toEqual({
    accepted: 1,
    failures: [{ identifier: "b", message: "disconnected" }],
  });
});
