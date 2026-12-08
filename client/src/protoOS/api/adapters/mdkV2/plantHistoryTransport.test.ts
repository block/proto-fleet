import { afterEach, describe, expect, test, vi } from "vitest";
import { Code } from "@connectrpc/connect";
import { MdkV2Adapter } from "./MdkV2Adapter";

afterEach(() => vi.unstubAllGlobals());

describe.each(["connect", "rest"] as const)("%s plant history", (transport) => {
  test("recognizes the default Go missing-route response and consumes its body once", async () => {
    const response = new Response("404 page not found\n", { status: 404 });
    const clone = vi.spyOn(response, "clone");
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(response));
    const adapter = MdkV2Adapter.fromConfig({ baseUrl: "http://controller", protocol: transport });
    await expect(adapter.getPlantHistory({ view: "events" })).rejects.toMatchObject({
      status: 404,
      transport,
      kind: "missing-route",
      message: "404 page not found",
    });
    expect(response.bodyUsed).toBe(true);
    expect(clone).not.toHaveBeenCalled();
  });

  test.each([
    [404, "Proxy route temporarily missing", () => new Response("Proxy route temporarily missing", { status: 404 })],
    [404, "Fleet route missing", () => Response.json({ error: "Fleet route missing" }, { status: 404 })],
    [405, "The route must use GET", () => new Response("The route must use GET", { status: 405 })],
    [501, "Upstream initializing", () => Response.json({ message: "Upstream initializing" }, { status: 501 })],
  ])("retains the HTTP %s status and operational detail %s", async (status, message, makeResponse) => {
    const response = makeResponse();
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(response));
    const adapter = MdkV2Adapter.fromConfig({ baseUrl: "http://controller", protocol: transport });
    await expect(adapter.getPlantHistory({ view: "alarms" })).rejects.toMatchObject({
      status,
      transport,
      kind: "request",
      message,
    });
    expect(response.bodyUsed).toBe(true);
  });

  test("keeps a typed NotFound as an operational error even with the default Go text", async () => {
    const code = transport === "connect" ? "not_found" : Code.NotFound;
    const message = "404 page not found";
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json({ code, message }, { status: 404 })));
    const adapter = MdkV2Adapter.fromConfig({ baseUrl: "http://controller", protocol: transport });
    await expect(adapter.getPlantHistory({ view: "alarms" })).rejects.toMatchObject({
      status: 404,
      transport,
      kind: "request",
      error: { code, message },
    });
  });

  test("retains the original HTTP status and the typed Unimplemented diagnostic", async () => {
    const code = transport === "connect" ? "unimplemented" : Code.Unimplemented;
    const status = transport === "connect" ? 404 : 501;
    const message = "No history journal";
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json({ code, message }, { status })));
    const adapter = MdkV2Adapter.fromConfig({ baseUrl: "http://controller", protocol: transport });
    await expect(adapter.getPlantHistory({ view: "alarms" })).rejects.toMatchObject({
      status,
      transport,
      kind: "unimplemented",
      error: { code, message },
    });
  });

  test("keeps the HTTP status that controls auth retry", async () => {
    const code = transport === "connect" ? "unauthenticated" : Code.Unauthenticated;
    const message = "Token expired";
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json({ code, message }, { status: 401 })));
    const adapter = MdkV2Adapter.fromConfig({ baseUrl: "http://controller", protocol: transport });
    await expect(adapter.getPlantHistory({ view: "alarms" })).rejects.toMatchObject({
      status: 401,
      kind: "request",
      error: { code, message },
    });
  });
});

test("leaves the shared Connect HTTP status mapping for non-history methods", async () => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response("404 page not found\n", { status: 404 })));
  const adapter = MdkV2Adapter.fromConfig({ baseUrl: "http://controller", protocol: "connect" });
  await expect(adapter.getSystemInfo()).rejects.toMatchObject({
    status: 501,
    error: { code: Code.Unimplemented, message: "HTTP 404" },
  });
});

test("leaves the generated REST gateway error shape for non-history methods", async () => {
  const error = { code: Code.NotFound, message: "Controller not found" };
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json(error, { status: 404 })));
  const adapter = MdkV2Adapter.fromConfig({ baseUrl: "http://controller", protocol: "rest" });
  await expect(adapter.getSystemInfo()).rejects.toMatchObject({ status: 404, error });
});
