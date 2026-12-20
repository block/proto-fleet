import type { ReactNode } from "react";
import { MemoryRouter } from "react-router-dom";
import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { AUTH_ACTIONS } from "../types";
import useMinerStore from "../useMinerStore";
import { __resetRefreshInFlightForTest, useAccessToken, useAuthErrors } from "./useAuth";
import type { MinerAdapter } from "@/protoOS/api/adapters/types";
import { MinerHostingStub } from "@/protoOS/tests/MinerHostingStub";

// These tests pin the rules of the access check that runs before an action.
// They use the real store and the real refresh hook. Only the adapter is a
// double, so the tests do not depend on the module that has the refresh code.

const refreshAccessToken = vi.fn();
const adapter = { refreshAccessToken } as unknown as MinerAdapter;

const PROTECTED_ROUTE = "/settings/mining-pools";
const ONBOARDING_ROUTE = "/onboarding/welcome";

const store = () => useMinerStore.getState();
const inOneHour = () => new Date(Date.now() + 60 * 60 * 1000);
const oneMinuteAgo = () => new Date(Date.now() - 60 * 1000);

const setTokens = ({ access, refresh }: { access: Date; refresh: Date }) =>
  act(() =>
    store().auth.setAuthTokens({
      accessToken: { value: "access-1", expiry: access },
      refreshToken: { value: "refresh-1", expiry: refresh },
    }),
  );

const renderAccessCheck = ({ route = PROTECTED_ROUTE, shouldCheckAccess = true } = {}) =>
  renderHook(() => useAccessToken(shouldCheckAccess), {
    wrapper: ({ children }: { children: ReactNode }) => (
      <MemoryRouter initialEntries={[route]}>
        <MinerHostingStub adapter={adapter} adapterId="mdk-v1">
          {children}
        </MinerHostingStub>
      </MemoryRouter>
    ),
  });

beforeEach(() => {
  __resetRefreshInFlightForTest();
  refreshAccessToken.mockReset();
  act(() => {
    store().auth.logout();
    store().ui.setShowLoginModal(false);
    store().ui.setPausedAuthAction(null);
    store().minerStatus.setPasswordSet(true);
  });
});

describe("the access check with valid tokens", () => {
  it("gives access, hides the login modal, and sends no refresh request", async () => {
    setTokens({ access: inOneHour(), refresh: inOneHour() });
    act(() => store().ui.setShowLoginModal(true));

    const { result } = renderAccessCheck();

    await waitFor(() => expect(result.current.hasAccess).toBe(true));
    expect(store().ui.showLoginModal).toBe(false);
    expect(refreshAccessToken).not.toHaveBeenCalled();
    expect(store().auth.session.status).toBe("authenticated");
  });

  it("runs the same check when a caller starts it", async () => {
    setTokens({ access: inOneHour(), refresh: inOneHour() });
    const { result } = renderAccessCheck();
    await waitFor(() => expect(result.current.hasAccess).toBe(true));
    act(() => store().ui.setShowLoginModal(true));

    act(() => result.current.checkAccess());

    expect(store().ui.showLoginModal).toBe(false);
  });
});

describe("the access check with an expired refresh token", () => {
  it("logs out and shows the login modal on a route that requires a login", async () => {
    setTokens({ access: oneMinuteAgo(), refresh: oneMinuteAgo() });

    const { result } = renderAccessCheck();

    await waitFor(() => expect(result.current.hasAccess).toBe(false));
    expect(store().auth.session.status).toBe("unauthenticated");
    expect(store().ui.showLoginModal).toBe(true);
    expect(refreshAccessToken).not.toHaveBeenCalled();
  });

  it("does not show the login modal on an onboarding route", async () => {
    setTokens({ access: oneMinuteAgo(), refresh: oneMinuteAgo() });

    const { result } = renderAccessCheck({ route: ONBOARDING_ROUTE });

    await waitFor(() => expect(result.current.hasAccess).toBe(false));
    expect(store().auth.session.status).toBe("unauthenticated");
    expect(store().ui.showLoginModal).toBe(false);
  });

  it("shows the login modal on an onboarding route when an action waits for the login", async () => {
    setTokens({ access: oneMinuteAgo(), refresh: oneMinuteAgo() });
    act(() => store().ui.setPausedAuthAction(AUTH_ACTIONS.update));

    const { result } = renderAccessCheck({ route: ONBOARDING_ROUTE });

    await waitFor(() => expect(result.current.hasAccess).toBe(false));
    expect(store().ui.showLoginModal).toBe(true);
  });

  it.each([
    ["is not set", false],
    ["is not known", undefined],
  ])("does not show the login modal while the password %s", async (_name, passwordSet) => {
    setTokens({ access: oneMinuteAgo(), refresh: oneMinuteAgo() });
    act(() => store().minerStatus.setPasswordSet(passwordSet));

    const { result } = renderAccessCheck();

    await waitFor(() => expect(result.current.hasAccess).toBe(false));
    expect(store().ui.showLoginModal).toBe(false);
  });
});

describe("the access check with an expired access token and a valid refresh token", () => {
  it("refreshes the access token and then gives access", async () => {
    setTokens({ access: oneMinuteAgo(), refresh: inOneHour() });
    refreshAccessToken.mockResolvedValue({ accessToken: "access-2" });
    act(() => store().ui.setShowLoginModal(true));

    const { result } = renderAccessCheck();

    await waitFor(() => expect(result.current.hasAccess).toBe(true));
    expect(refreshAccessToken).toHaveBeenCalledExactlyOnceWith("refresh-1");
    const session = store().auth.session;
    expect(session.mode === "bearer" && session.accessToken?.value).toBe("access-2");
    expect(session.mode === "bearer" && session.refreshToken?.value).toBe("refresh-1");
    expect(store().ui.showLoginModal).toBe(false);
  });

  it.each([
    ["the refresh token is not valid", { status: 401, error: { message: "Unauthorized" } }],
    ["the server has an error", { status: 500, error: { message: "Server error" } }],
    ["the network has an error", new TypeError("Failed to fetch")],
  ])("logs out and shows the login modal when the refresh fails because %s", async (_name, failure) => {
    setTokens({ access: oneMinuteAgo(), refresh: inOneHour() });
    refreshAccessToken.mockRejectedValue(failure);

    const { result } = renderAccessCheck();

    await waitFor(() => expect(result.current.hasAccess).toBe(false));
    expect(refreshAccessToken).toHaveBeenCalledExactlyOnceWith("refresh-1");
    expect(store().auth.session.status).toBe("unauthenticated");
    expect(store().ui.showLoginModal).toBe(true);
  });

  it("logs out with no login modal when the refresh fails on an onboarding route", async () => {
    setTokens({ access: oneMinuteAgo(), refresh: inOneHour() });
    refreshAccessToken.mockRejectedValue({ status: 401, error: { message: "Unauthorized" } });

    const { result } = renderAccessCheck({ route: ONBOARDING_ROUTE });

    await waitFor(() => expect(result.current.hasAccess).toBe(false));
    expect(store().auth.session.status).toBe("unauthenticated");
    expect(store().ui.showLoginModal).toBe(false);
  });
});

describe("access checks and requests that need a new access token at the same time", () => {
  const unauthorized = { status: 401, error: { message: "Unauthorized" } };

  // Holds the refresh request open, so that a test decides when it completes.
  const holdRefresh = () => {
    let finish!: (reply: { accessToken: string }) => void;
    let fail!: (failure: unknown) => void;
    refreshAccessToken.mockImplementation(
      () =>
        new Promise((resolve, reject) => {
          finish = resolve;
          fail = reject;
        }),
    );
    return { finish: (accessToken: string) => finish({ accessToken }), fail: (failure: unknown) => fail(failure) };
  };

  const renderCheckAndRequests = () =>
    renderHook(() => ({ access: useAccessToken(), auth: useAuthErrors() }), {
      wrapper: ({ children }: { children: ReactNode }) => (
        <MemoryRouter initialEntries={[PROTECTED_ROUTE]}>
          <MinerHostingStub adapter={adapter} adapterId="mdk-v1">
            {children}
          </MinerHostingStub>
        </MemoryRouter>
      ),
    });

  it("send one refresh request for two access checks", async () => {
    setTokens({ access: oneMinuteAgo(), refresh: inOneHour() });
    const refresh = holdRefresh();

    const first = renderAccessCheck();
    const second = renderAccessCheck();
    await waitFor(() => expect(refreshAccessToken).toHaveBeenCalled());
    await act(async () => refresh.finish("access-2"));

    await waitFor(() => expect(first.result.current.hasAccess).toBe(true));
    await waitFor(() => expect(second.result.current.hasAccess).toBe(true));
    expect(refreshAccessToken).toHaveBeenCalledExactlyOnceWith("refresh-1");
  });

  it("send one refresh request for an access check and a request that gets a 401", async () => {
    setTokens({ access: oneMinuteAgo(), refresh: inOneHour() });
    const refresh = holdRefresh();
    const { result } = renderCheckAndRequests();
    await waitFor(() => expect(refreshAccessToken).toHaveBeenCalled());
    const onSuccess = vi.fn();
    const onError = vi.fn();

    let handled: void | Promise<void>;
    act(() => {
      handled = result.current.auth.handleAuthErrors({ error: unauthorized, onSuccess, onError });
    });
    await act(async () => {
      refresh.finish("access-2");
      await handled;
    });

    expect(refreshAccessToken).toHaveBeenCalledOnce();
    expect(onSuccess).toHaveBeenCalledExactlyOnceWith("access-2");
    expect(onError).not.toHaveBeenCalled();
    await waitFor(() => expect(result.current.access.hasAccess).toBe(true));
    expect(store().auth.session.status).toBe("authenticated");
  });

  it("apply the rule of each caller when their refresh request fails", async () => {
    setTokens({ access: oneMinuteAgo(), refresh: inOneHour() });
    const refresh = holdRefresh();
    const { result } = renderCheckAndRequests();
    await waitFor(() => expect(refreshAccessToken).toHaveBeenCalled());
    const onSuccess = vi.fn();
    const onError = vi.fn();

    let handled: void | Promise<void>;
    act(() => {
      handled = result.current.auth.handleAuthErrors({ error: unauthorized, onSuccess, onError });
    });
    await act(async () => {
      refresh.fail({ status: 500, error: { message: "Server error" } });
      await handled;
    });

    expect(refreshAccessToken).toHaveBeenCalledOnce();
    // The request reports its 401. The failure is not a 401, so the request
    // alone keeps the session.
    expect(onError).toHaveBeenCalledExactlyOnceWith(unauthorized);
    expect(onSuccess).not.toHaveBeenCalled();
    // The access check ends the session after each failure of the refresh.
    await waitFor(() => expect(result.current.access.hasAccess).toBe(false));
    expect(store().auth.session.status).toBe("unauthenticated");
    expect(store().ui.showLoginModal).toBe(true);
  });

  it("do not wait for an access check that ran before the adapter was ready", async () => {
    setTokens({ access: oneMinuteAgo(), refresh: inOneHour() });
    refreshAccessToken.mockResolvedValue({ accessToken: "access-2" });

    // With no hosting context, the adapter is not ready, and the check sends no request.
    const early = renderHook(() => useAccessToken(), {
      wrapper: ({ children }: { children: ReactNode }) => (
        <MemoryRouter initialEntries={[PROTECTED_ROUTE]}>{children}</MemoryRouter>
      ),
    });
    await act(async () => {});
    expect(refreshAccessToken).not.toHaveBeenCalled();
    expect(early.result.current.hasAccess).toBeUndefined();

    const later = renderAccessCheck();

    await waitFor(() => expect(later.result.current.hasAccess).toBe(true));
    expect(refreshAccessToken).toHaveBeenCalledExactlyOnceWith("refresh-1");
  });
});

describe("the access check when it is off", () => {
  it("does nothing", async () => {
    setTokens({ access: oneMinuteAgo(), refresh: inOneHour() });
    act(() => store().ui.setShowLoginModal(true));

    const { result } = renderAccessCheck({ shouldCheckAccess: false });
    await act(async () => {});

    expect(result.current.hasAccess).toBeUndefined();
    expect(refreshAccessToken).not.toHaveBeenCalled();
    expect(store().auth.session.status).toBe("authenticated");
    expect(store().ui.showLoginModal).toBe(true);
  });
});
