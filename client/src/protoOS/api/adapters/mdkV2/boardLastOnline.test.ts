import { afterEach, describe, expect, it, vi } from "vitest";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { createRouterTransport } from "@connectrpc/connect";

import { createMdkV2Client } from "./connectClient";
import { MiningState } from "./generated/proto/mdk/v2/common_pb";
import { HashboardService } from "./generated/proto/mdk/v2/hashboard_pb";
import { MdkV2Adapter } from "./MdkV2Adapter";

const MAC = "02:00:00:00:00:0a";
const OBSERVED_AT = "2026-11-16T00:00:00.000Z";
const BASE_URL = "https://fleet.example/miners/ct1";

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("MdkV2Adapter.getBoardLastOnline", () => {
  it("reads disconnected board health through Connect by MAC", async () => {
    const transport = createRouterTransport((router) =>
      router.rpc(HashboardService.method.getHashboard, ({ identifier }, context) => {
        expect(identifier).toBe(MAC.toUpperCase());
        expect(context.requestHeader.get("X-Frigate-Actor")).toBe("proto-os");
        return {
          hashboard: {
            macAddress: MAC,
            miningState: MiningState.DISCONNECTED,
            health: { timestamp: timestampFromDate(new Date(OBSERVED_AT)) },
          },
        };
      }),
    );
    const adapter = new MdkV2Adapter(createMdkV2Client(transport));

    await expect(adapter.getBoardLastOnline(MAC.toUpperCase())).resolves.toBe(Date.parse(OBSERVED_AT));
  });

  it("reads the Fleet REST route and distinguishes missing evidence from a different board", async () => {
    const fetch = vi
      .fn()
      .mockResolvedValueOnce(Response.json({ hashboard: { macAddress: MAC, health: { timestamp: OBSERVED_AT } } }))
      .mockResolvedValueOnce(
        Response.json({
          hashboard: {
            macAddress: MAC,
            miningState: "MINING_STATE_DISCONNECTED",
            health: { asicTemperatureObservedAt: OBSERVED_AT },
          },
        }),
      )
      .mockResolvedValueOnce(Response.json({ hashboard: { macAddress: MAC, health: { timestamp: "invalid" } } }))
      .mockResolvedValueOnce(
        Response.json({ hashboard: { macAddress: "02:00:00:00:00:0b", health: { timestamp: OBSERVED_AT } } }),
      )
      .mockResolvedValueOnce(Response.json({ message: "Unavailable" }, { status: 503 }));
    vi.stubGlobal("fetch", fetch);
    const adapter = MdkV2Adapter.fromConfig({ baseUrl: BASE_URL, protocol: "rest" });

    await expect(adapter.getBoardLastOnline(MAC)).resolves.toBe(Date.parse(OBSERVED_AT));
    await expect(adapter.getBoardLastOnline(MAC)).resolves.toBeUndefined();
    await expect(adapter.getBoardLastOnline(MAC)).resolves.toBeUndefined();
    await expect(adapter.getBoardLastOnline(MAC)).rejects.toThrow("The controller returned a different hashboard.");
    await expect(adapter.getBoardLastOnline(MAC)).rejects.toMatchObject({ status: 503 });
    await expect(adapter.getBoardLastOnline("02:00:00:00:00:0a/events")).rejects.toThrow("MAC address is invalid");
    expect(fetch).toHaveBeenCalledTimes(5);
    expect(fetch).toHaveBeenCalledWith(
      `${BASE_URL}/api/v2/hashboards/${MAC}`,
      expect.objectContaining({
        method: "GET",
        headers: expect.objectContaining({ "X-Frigate-Actor": "proto-os" }),
        signal: expect.any(AbortSignal),
      }),
    );
  });

  it("cancels an in-flight request and passes the abort to the REST transport", async () => {
    const fetch = vi.fn<typeof globalThis.fetch>(() => new Promise<Response>(() => {}));
    vi.stubGlobal("fetch", fetch);
    const adapter = MdkV2Adapter.fromConfig({ baseUrl: BASE_URL, protocol: "rest" });
    const controller = new AbortController();
    const request = adapter.getBoardLastOnline(MAC, { signal: controller.signal });
    controller.abort();
    await expect(request).rejects.toBe(controller.signal.reason);
    const signal = fetch.mock.calls[0][1]?.signal;
    expect(signal?.aborted).toBe(true);
    expect(signal?.reason).toBe(controller.signal.reason);
  });
});
