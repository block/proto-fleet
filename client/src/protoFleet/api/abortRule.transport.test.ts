import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { Code } from "@connectrpc/connect";

import { useSites } from "./sites";
import { useFleetStore } from "@/protoFleet/store/useFleetStore";

// The api functions report a server error also after an abort. A caller that
// replaces a request is safe only because of one property of the Connect
// client: a request whose signal is aborted fails with the abort error, also
// when the reply of the server arrives after the abort. The reporter ignores
// that error, so an aborted request reports nothing.
//
// These tests pin that property. They use the real client and the real
// transport, and they replace only `fetch`.

const reply = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json" } });
const permissionDenied = () => reply(403, { code: "permission_denied", message: "not permitted" });
const unauthenticated = () => reply(401, { code: "unauthenticated", message: "session expired" });

const initialAuth = useFleetStore.getState().auth;

/**
 * Starts `listSites` and holds its request open. `rejectOnAbort` selects what
 * `fetch` does at an abort: it rejects, as a browser does, or it does nothing,
 * so that the test can send a late reply.
 */
const startListSites = async ({ rejectOnAbort = false } = {}) => {
  let respond!: (response: Response) => void;
  const fetchMock = vi.fn(
    (...[, init]: Parameters<typeof fetch>) =>
      new Promise<Response>((resolve, reject) => {
        respond = resolve;
        if (rejectOnAbort) {
          init?.signal?.addEventListener("abort", () =>
            reject(new DOMException("The operation was aborted.", "AbortError")),
          );
        }
      }),
  );
  vi.stubGlobal("fetch", fetchMock);

  const controller = new AbortController();
  const callbacks = { onSuccess: vi.fn(), onError: vi.fn(), onFinally: vi.fn() };
  const { result } = renderHook(() => useSites());
  const settled = result.current.listSites({ signal: controller.signal, ...callbacks });
  await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledOnce());
  expect(String(fetchMock.mock.calls[0]?.[0])).toContain("SiteService/ListSites");

  return {
    controller,
    callbacks,
    /** Sends the reply of the server, if there is one, and waits until `listSites` settles. */
    finish: (response?: Response) =>
      act(async () => {
        if (response) respond(response);
        await settled;
      }),
  };
};

describe("an api function with the real Connect client", () => {
  beforeEach(() => {
    useFleetStore.setState((state) => {
      state.auth.isAuthenticated = true;
    });
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    useFleetStore.setState({ auth: initialAuth });
  });

  it("reports the server error of a request that is not aborted", async () => {
    const { callbacks, finish } = await startListSites();

    await finish(permissionDenied());

    expect(callbacks.onError).toHaveBeenCalledExactlyOnceWith("not permitted", Code.PermissionDenied);
    expect(callbacks.onSuccess).not.toHaveBeenCalled();
    expect(callbacks.onFinally).toHaveBeenCalledOnce();
  });

  it("reports nothing when the server error arrives after the abort", async () => {
    const { controller, callbacks, finish } = await startListSites();

    controller.abort();
    await finish(permissionDenied());

    expect(callbacks.onError).not.toHaveBeenCalled();
    expect(callbacks.onSuccess).not.toHaveBeenCalled();
    expect(callbacks.onFinally).toHaveBeenCalledOnce();
  });

  it("reports nothing when the response arrives after the abort", async () => {
    const { controller, callbacks, finish } = await startListSites();

    controller.abort();
    await finish(reply(200, { sites: [] }));

    expect(callbacks.onSuccess).not.toHaveBeenCalled();
    expect(callbacks.onError).not.toHaveBeenCalled();
    expect(callbacks.onFinally).toHaveBeenCalledOnce();
  });

  it("reports nothing when the abort rejects the request", async () => {
    const { controller, callbacks, finish } = await startListSites({ rejectOnAbort: true });

    controller.abort();
    await finish();

    expect(callbacks.onError).not.toHaveBeenCalled();
    expect(callbacks.onSuccess).not.toHaveBeenCalled();
    expect(callbacks.onFinally).toHaveBeenCalledOnce();
  });

  it("logs the user out when the session is not valid and the request is not aborted", async () => {
    const { callbacks, finish } = await startListSites();

    await finish(unauthenticated());

    expect(useFleetStore.getState().auth.isAuthenticated).toBe(false);
    expect(callbacks.onError).toHaveBeenCalledExactlyOnceWith("session expired", Code.Unauthenticated);
  });

  it("does not log the user out when that reply arrives after the abort", async () => {
    const { controller, callbacks, finish } = await startListSites();

    controller.abort();
    await finish(unauthenticated());

    expect(useFleetStore.getState().auth.isAuthenticated).toBe(true);
    expect(callbacks.onError).not.toHaveBeenCalled();
  });
});
