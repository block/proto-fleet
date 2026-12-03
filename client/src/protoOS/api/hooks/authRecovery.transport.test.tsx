import type { ReactNode } from "react";
import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { useMiningStatus } from "./useMiningStatus";
import { MdkV1Adapter } from "@/protoOS/api/adapters/mdkV1/MdkV1Adapter";
import { type OperationalStatus, ROOT_MODULE_KEY } from "@/protoOS/store/contract";
import { __resetRefreshInFlightForTest } from "@/protoOS/store/hooks/useAuth";
import { useAuthRetry } from "@/protoOS/store/hooks/useAuthRetry";
import { authTokensFromSlice } from "@/protoOS/store/slices/authSlice";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { MinerHostingStub } from "@/protoOS/tests/MinerHostingStub";

// These tests pin the sequence of requests that the authentication recovery
// sends to a miner. They use the real MDK v1 adapter, the real store, and the
// real authentication hooks. Only `fetch` is a double.

const MINING_PATH = "/api/v1/mining";
const REFRESH_PATH = "/api/v1/auth/refresh";

const store = () => useMinerStore.getState();

// The adapter gets its bearer token from the store, as the hosting context supplies it.
const adapter = MdkV1Adapter.fromConfig({
  baseUrl: "",
  getAccessToken: () => authTokensFromSlice(store().auth).accessToken.value,
});

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json" } });

interface SentRequest {
  path: string;
  method: string;
  authorization: string | null;
  body: unknown;
}

/**
 * Replaces `fetch` with a miner that accepts only the bearer token `validToken`.
 * `refresh` gives the reply of the refresh endpoint.
 */
const stubMiner = ({ validToken, refresh }: { validToken: string; refresh: () => Response | Promise<Response> }) => {
  const sent: SentRequest[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (...[input, init]: Parameters<typeof fetch>) => {
      const headers = new Headers(init?.headers);
      const request: SentRequest = {
        path: String(input),
        method: init?.method ?? "GET",
        authorization: headers.get("Authorization"),
        body: typeof init?.body === "string" ? JSON.parse(init.body) : undefined,
      };
      sent.push(request);
      if (request.path === REFRESH_PATH) return refresh();
      if (request.authorization !== `Bearer ${validToken}`) return json(401, { message: "Unauthorized" });
      return json(200, { "mining-status": { status: "Mining" } });
    }),
  );
  return {
    sent,
    paths: () => sent.map((request) => `${request.method} ${request.path}`),
    refreshRequests: () => sent.filter((request) => request.path === REFRESH_PATH),
  };
};

const renderRetry = () =>
  renderHook(() => useAuthRetry(), {
    wrapper: ({ children }: { children: ReactNode }) => (
      <MinerHostingStub adapter={adapter} adapterId="mdk-v1">
        {children}
      </MinerHostingStub>
    ),
  });

const readMiningStatus = (authRetry: ReturnType<typeof useAuthRetry>) => {
  const onSuccess = vi.fn<(status: OperationalStatus) => void>();
  const onError = vi.fn();
  const settled = authRetry({ request: (params) => adapter.getMiningStatus(params), onSuccess, onError });
  return { onSuccess, onError, settled };
};

const sessionAccessToken = () => {
  const session = store().auth.session;
  return session.mode === "bearer" ? session.accessToken?.value : undefined;
};

beforeEach(() => {
  __resetRefreshInFlightForTest();
  act(() => {
    store().auth.setAuthTokens({
      accessToken: { value: "access-1", expiry: new Date(Date.now() + 60 * 60 * 1000) },
      refreshToken: { value: "refresh-1", expiry: new Date(Date.now() + 60 * 60 * 1000) },
    });
    store().ui.setShowLoginModal(false);
  });
});

afterEach(() => {
  vi.unstubAllGlobals();
  act(() => store().auth.logout());
});

describe("the authentication recovery with the real MDK v1 adapter", () => {
  it("sends the bearer token of the store with a request", async () => {
    const miner = stubMiner({ validToken: "access-1", refresh: () => json(500, {}) });
    const { result } = renderRetry();

    const { onSuccess, onError, settled } = readMiningStatus(result.current);
    await act(() => settled);

    expect(miner.paths()).toEqual([`GET ${MINING_PATH}`]);
    expect(miner.sent[0].authorization).toBe("Bearer access-1");
    expect(onSuccess).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ miningStatus: "mining" }));
    expect(onError).not.toHaveBeenCalled();
  });

  it("refreshes the token after a 401 and sends the request again with the new token", async () => {
    const miner = stubMiner({ validToken: "access-2", refresh: () => json(200, { access_token: "access-2" }) });
    const { result } = renderRetry();

    const { onSuccess, onError, settled } = readMiningStatus(result.current);
    await act(() => settled);

    expect(miner.paths()).toEqual([`GET ${MINING_PATH}`, `POST ${REFRESH_PATH}`, `GET ${MINING_PATH}`]);
    const [first, refresh, second] = miner.sent;
    expect(first.authorization).toBe("Bearer access-1");
    // The refresh request has the refresh token in its body and no bearer token.
    expect(refresh.body).toEqual({ refresh_token: "refresh-1" });
    expect(refresh.authorization).toBeNull();
    expect(second.authorization).toBe("Bearer access-2");
    expect(sessionAccessToken()).toBe("access-2");
    expect(onSuccess).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ miningStatus: "mining" }));
    expect(onError).not.toHaveBeenCalled();
  });

  it("sends one refresh request for two requests that get a 401 at the same time", async () => {
    let finishRefresh!: (response: Response) => void;
    const miner = stubMiner({
      validToken: "access-2",
      refresh: () => new Promise<Response>((resolve) => (finishRefresh = resolve)),
    });
    const { result } = renderRetry();

    const first = readMiningStatus(result.current);
    const second = readMiningStatus(result.current);
    await waitFor(() => expect(miner.refreshRequests()).toHaveLength(1));
    await act(async () => {
      finishRefresh(json(200, { access_token: "access-2" }));
      await Promise.all([first.settled, second.settled]);
    });

    expect(miner.refreshRequests()).toHaveLength(1);
    expect(miner.paths().filter((path) => path === `GET ${MINING_PATH}`)).toHaveLength(4);
    expect(first.onSuccess).toHaveBeenCalledOnce();
    expect(second.onSuccess).toHaveBeenCalledOnce();
  });

  it("logs out and shows the login modal when the refresh request gets a 401", async () => {
    const miner = stubMiner({ validToken: "access-2", refresh: () => json(401, { message: "Refresh token expired" }) });
    const { result } = renderRetry();

    const { onSuccess, onError, settled } = readMiningStatus(result.current);
    await act(() => settled);

    expect(miner.paths()).toEqual([`GET ${MINING_PATH}`, `POST ${REFRESH_PATH}`]);
    expect(store().auth.session.status).toBe("unauthenticated");
    expect(store().ui.showLoginModal).toBe(true);
    expect(onError).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ status: 401 }));
    expect(onSuccess).not.toHaveBeenCalled();
  });

  it("keeps the session when the refresh request has a failure that is not a 401", async () => {
    const miner = stubMiner({ validToken: "access-2", refresh: () => json(500, { message: "Server error" }) });
    const { result } = renderRetry();

    const { onError, settled } = readMiningStatus(result.current);
    await act(() => settled);

    expect(miner.paths()).toEqual([`GET ${MINING_PATH}`, `POST ${REFRESH_PATH}`]);
    expect(store().auth.session.status).toBe("authenticated");
    expect(sessionAccessToken()).toBe("access-1");
    expect(store().ui.showLoginModal).toBe(false);
    expect(onError).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ status: 401 }));
  });

  it("does not refresh the token two times for one request", async () => {
    // The miner refuses also the new token, for example after its clock changed.
    const miner = stubMiner({ validToken: "not-in-use", refresh: () => json(200, { access_token: "access-2" }) });
    const { result } = renderRetry();

    const { onSuccess, onError, settled } = readMiningStatus(result.current);
    await act(() => settled);

    expect(miner.paths()).toEqual([`GET ${MINING_PATH}`, `POST ${REFRESH_PATH}`, `GET ${MINING_PATH}`]);
    expect(onError).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ status: 401 }));
    expect(onSuccess).not.toHaveBeenCalled();
    expect(store().auth.session.status).toBe("authenticated");
  });
});

describe("the mining status hook with the real MDK v1 adapter", () => {
  const storedMiningStatus = () => store().minerStatus.operationalByOwner.get(ROOT_MODULE_KEY)?.miningStatus;

  const renderMiningStatus = () =>
    renderHook(() => useMiningStatus({ poll: false }), {
      wrapper: ({ children }: { children: ReactNode }) => (
        <MinerHostingStub adapter={adapter} adapterId="mdk-v1">
          {children}
        </MinerHostingStub>
      ),
    });

  beforeEach(() => act(() => store().resetDeviceData()));

  it("stores the mining status after it refreshes the token", async () => {
    const miner = stubMiner({ validToken: "access-2", refresh: () => json(200, { access_token: "access-2" }) });
    expect(storedMiningStatus()).toBeUndefined();

    const { result } = renderMiningStatus();

    await waitFor(() => expect(storedMiningStatus()).toBe("mining"));
    expect(miner.paths()).toEqual([`GET ${MINING_PATH}`, `POST ${REFRESH_PATH}`, `GET ${MINING_PATH}`]);
    expect(miner.sent[0].authorization).toBe("Bearer access-1");
    expect(miner.sent[2].authorization).toBe("Bearer access-2");
    await waitFor(() => expect(result.current.pending).toBe(false));
    expect(result.current.error).toBeUndefined();
  });

  it("shows the message of the miner and sends no second request when the refresh fails", async () => {
    const miner = stubMiner({ validToken: "access-2", refresh: () => json(500, { message: "Server error" }) });

    const { result } = renderMiningStatus();

    await waitFor(() => expect(result.current.error).toBe("Unauthorized"));
    expect(miner.paths()).toEqual([`GET ${MINING_PATH}`, `POST ${REFRESH_PATH}`]);
    expect(storedMiningStatus()).toBeUndefined();
    expect(store().auth.session.status).toBe("authenticated");
  });
});
