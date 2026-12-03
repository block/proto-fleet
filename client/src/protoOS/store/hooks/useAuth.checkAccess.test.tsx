import type { ReactNode } from "react";
import { MemoryRouter } from "react-router-dom";
import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { AUTH_ACTIONS } from "../types";
import useMinerStore from "../useMinerStore";
import { __resetRefreshInFlightForTest, useAccessToken } from "./useAuth";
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
