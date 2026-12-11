import type { ReactNode } from "react";
import { MemoryRouter } from "react-router-dom";
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { useCoolingStatus } from "./useCoolingStatus";
import { useFirmwareUpdate } from "./useFirmwareUpdate";
import { useMiningTarget } from "./useMiningTarget";
import { useSystemLogs } from "./useSystemLogs";
import type { MinerAdapter, SystemLogs } from "@/protoOS/api/adapters/types";
import { type MiningTarget, ROOT_MODULE_ID, ROOT_MODULE_KEY } from "@/protoOS/store/contract";
import { __resetRefreshInFlightForTest } from "@/protoOS/store/hooks/useAuth";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { MinerHostingStub } from "@/protoOS/tests/MinerHostingStub";

// Four hooks send a request that needs authentication on an MDK v1 miner: the
// reads of the cooling status, the mining target, and the system logs, and the
// two commands of the firmware update. These tests pin what each one does with
// a failure. They use the real store and the real authentication hooks. Only
// the adapter is a double.

const adapterCalls = {
  getCoolingStatus: vi.fn(),
  getMiningTarget: vi.fn(),
  getSystemLogs: vi.fn(),
  checkForFirmwareUpdate: vi.fn(),
  startFirmwareUpdate: vi.fn(),
  refreshAccessToken: vi.fn(),
};
const adapter = adapterCalls as unknown as MinerAdapter;

const store = () => useMinerStore.getState();

const wrapper =
  (fleetHosted = false) =>
  ({ children }: { children: ReactNode }) => (
    <MemoryRouter>
      <MinerHostingStub adapter={adapter} adapterId="mdk-v1" fleetHosted={fleetHosted}>
        {children}
      </MinerHostingStub>
    </MemoryRouter>
  );

const unauthorized = { status: 401, error: { message: "Unauthorized" } };
const serverError = { status: 500, error: { message: "Server error" } };
const defaultPassword = {
  status: 403,
  error: { code: "DEFAULT_PASSWORD_ACTIVE", message: "Default password must be changed" },
};

const sessionAccessToken = () => {
  const session = store().auth.session;
  return session.mode === "bearer" ? session.accessToken?.value : undefined;
};

const miningTarget: MiningTarget = {
  moduleId: ROOT_MODULE_ID,
  valueWatts: 4_000,
  resource: { status: "ready", updatedAtMs: 1 },
};
const systemLogs: SystemLogs = { content: ["first line", "second line"], lines: 2 };

interface Read {
  /** The text that the hook shows for the failure, if it shows one. */
  error: () => string | null | undefined;
  /** True when the hook has the response. */
  hasResponse: () => boolean;
}

interface Harness {
  name: string;
  request: ReturnType<typeof vi.fn>;
  response: unknown;
  /** Starts the read of the hook and waits until the hook is not busy. */
  read: (fleetHosted?: boolean) => Promise<Read>;
}

const harnesses: Harness[] = [
  {
    name: "the cooling status read of useCoolingStatus",
    request: adapterCalls.getCoolingStatus,
    response: { mode: "manual", fans: [] },
    read: async (fleetHosted) => {
      const { result } = renderHook(() => useCoolingStatus({ poll: false }), { wrapper: wrapper(fleetHosted) });
      await waitFor(() => expect(result.current.loaded).toBe(true));
      return {
        error: () => result.current.error,
        hasResponse: () => store().telemetry.coolingModeByOwner.get(ROOT_MODULE_KEY) === "manual",
      };
    },
  },
  {
    name: "the mining target read of useMiningTarget",
    request: adapterCalls.getMiningTarget,
    response: miningTarget,
    read: async (fleetHosted) => {
      const { result } = renderHook(() => useMiningTarget(), { wrapper: wrapper(fleetHosted) });
      const status = () => store().miningTarget.byModule.get(ROOT_MODULE_ID)?.resource.status;
      await waitFor(() => expect(["ready", "error"]).toContain(status()));
      return {
        error: () => result.current.error,
        hasResponse: () => store().miningTarget.byModule.get(ROOT_MODULE_ID)?.valueWatts === 4_000,
      };
    },
  },
  {
    name: "the log read of useSystemLogs",
    request: adapterCalls.getSystemLogs,
    response: systemLogs,
    read: async (fleetHosted) => {
      const { result } = renderHook(() => useSystemLogs(), { wrapper: wrapper(fleetHosted) });
      let returned: SystemLogs | undefined;
      await act(async () => {
        returned = await result.current.fetchData({ lines: 2 });
      });
      return {
        error: () => result.current.error,
        hasResponse: () => returned === systemLogs && result.current.data === systemLogs,
      };
    },
  },
];

beforeEach(() => {
  __resetRefreshInFlightForTest();
  Object.values(adapterCalls).forEach((call) => call.mockReset());
  act(() => {
    store().resetDeviceData();
    store().auth.setAuthTokens({
      accessToken: { value: "access-1", expiry: new Date(Date.now() + 60 * 60 * 1000) },
      refreshToken: { value: "refresh-1", expiry: new Date(Date.now() + 60 * 60 * 1000) },
    });
    store().ui.setShowLoginModal(false);
    store().ui.setPausedAuthAction(null);
    store().minerStatus.setDefaultPasswordActive(undefined);
  });
});

afterEach(() => {
  // Unmount the hooks first. A mounted mining target hook reads again when the store resets.
  cleanup();
  act(() => {
    store().auth.logout();
    store().resetDeviceData();
  });
});

describe.each(harnesses)("$name", ({ request, response, read }) => {
  it("has the response of a successful request", async () => {
    request.mockResolvedValue(response);

    const { error, hasResponse } = await read();

    expect(hasResponse()).toBe(true);
    expect(error()).toBeFalsy();
    expect(request).toHaveBeenCalledOnce();
    expect(adapterCalls.refreshAccessToken).not.toHaveBeenCalled();
  });

  it("shows the message of a failure that is not a 401, and sends no refresh request", async () => {
    request.mockRejectedValue(serverError);

    const { error, hasResponse } = await read();

    await waitFor(() => expect(error()).toBe("Server error"));
    expect(hasResponse()).toBe(false);
    expect(request).toHaveBeenCalledOnce();
    expect(adapterCalls.refreshAccessToken).not.toHaveBeenCalled();
  });

  it("shows its fallback text for a failure that has no message", async () => {
    request.mockRejectedValue({ status: 500 });

    const { error } = await read();

    await waitFor(() => expect(error()).toBe("An error occurred"));
  });

  it("sends no refresh request for a miner that ProtoFleet hosts", async () => {
    request.mockRejectedValue(unauthorized);

    const { error } = await read(true);

    await waitFor(() => expect(error()).toBe("Unauthorized"));
    expect(request).toHaveBeenCalledOnce();
    expect(adapterCalls.refreshAccessToken).not.toHaveBeenCalled();
    expect(store().ui.showLoginModal).toBe(false);
  });

  it("shows the message of the 401 and keeps the session when the refresh has a different failure", async () => {
    request.mockRejectedValue(unauthorized);
    adapterCalls.refreshAccessToken.mockRejectedValue(serverError);

    const { error, hasResponse } = await read();

    await waitFor(() => expect(error()).toBe("Unauthorized"));
    expect(hasResponse()).toBe(false);
    expect(request).toHaveBeenCalledOnce();
    expect(store().auth.session.status).toBe("authenticated");
    expect(store().ui.showLoginModal).toBe(false);
    expect(sessionAccessToken()).toBe("access-1");
  });

  it("sends the request again one time after the refresh, and has that response", async () => {
    request.mockRejectedValueOnce(unauthorized).mockResolvedValue(response);
    adapterCalls.refreshAccessToken.mockResolvedValue({ accessToken: "access-2" });

    const { error, hasResponse } = await read();

    await waitFor(() => expect(hasResponse()).toBe(true));
    expect(error()).toBeFalsy();
    expect(request).toHaveBeenCalledTimes(2);
    expect(adapterCalls.refreshAccessToken).toHaveBeenCalledExactlyOnceWith("refresh-1");
    expect(sessionAccessToken()).toBe("access-2");
  });

  it("shows the message of the second failure, and sends no third request", async () => {
    request.mockRejectedValueOnce(unauthorized).mockRejectedValue(serverError);
    adapterCalls.refreshAccessToken.mockResolvedValue({ accessToken: "access-2" });

    const { error, hasResponse } = await read();

    await waitFor(() => expect(error()).toBe("Server error"));
    expect(hasResponse()).toBe(false);
    expect(request).toHaveBeenCalledTimes(2);
    expect(adapterCalls.refreshAccessToken).toHaveBeenCalledOnce();
    expect(store().auth.session.status).toBe("authenticated");
  });

  it("logs out and shows the login modal when the refresh also gets a 401", async () => {
    request.mockRejectedValue(unauthorized);
    adapterCalls.refreshAccessToken.mockRejectedValue({ status: 401, error: { message: "Refresh token expired" } });

    const { error } = await read();

    await waitFor(() => expect(store().auth.session.status).toBe("unauthenticated"));
    expect(store().ui.showLoginModal).toBe(true);
    await waitFor(() => expect(error()).toBe("Unauthorized"));
    expect(request).toHaveBeenCalledOnce();
    expect(adapterCalls.refreshAccessToken).toHaveBeenCalledOnce();
  });

  it("records that the default password is active", async () => {
    request.mockRejectedValue(defaultPassword);

    const { error } = await read();

    await waitFor(() => expect(store().minerStatus.lifecycle.defaultPasswordActive).toBe(true));
    expect(error()).toBe("Default password must be changed");
    expect(adapterCalls.refreshAccessToken).not.toHaveBeenCalled();
  });
});

// The cooling status read and the mining target read also run on a page that
// needs no login, for example the password reset page. The log read runs only
// on a page that needs a login, so it is not in this group.
const readsOfPublicPages = harnesses.filter(({ request }) => request !== adapterCalls.getSystemLogs);

describe.each(readsOfPublicPages)("$name with no session", ({ request, read }) => {
  it("shows the message of the 401, sends no refresh request, and shows no login modal", async () => {
    act(() => store().auth.logout());
    request.mockRejectedValue(unauthorized);
    adapterCalls.refreshAccessToken.mockRejectedValue({ status: 401, error: { message: "Invalid refresh token" } });

    const { error, hasResponse } = await read();

    await waitFor(() => expect(error()).toBe("Unauthorized"));
    expect(hasResponse()).toBe(false);
    expect(request).toHaveBeenCalledOnce();
    expect(adapterCalls.refreshAccessToken).not.toHaveBeenCalled();
    expect(store().ui.showLoginModal).toBe(false);
  });

  it("records that the default password is active", async () => {
    act(() => store().auth.logout());
    request.mockRejectedValue(defaultPassword);

    const { error } = await read();

    await waitFor(() => expect(store().minerStatus.lifecycle.defaultPasswordActive).toBe(true));
    expect(error()).toBe("Default password must be changed");
    expect(adapterCalls.refreshAccessToken).not.toHaveBeenCalled();
  });
});

describe("the cooling status read after the hook cancelled its request", () => {
  it("ignores a failure of that request", async () => {
    let failRequest!: (failure: unknown) => void;
    adapterCalls.getCoolingStatus.mockImplementation(() => new Promise((_resolve, reject) => (failRequest = reject)));
    const { result, rerender } = renderHook(({ enabled }) => useCoolingStatus({ enabled, poll: false }), {
      wrapper: wrapper(),
      initialProps: { enabled: true as boolean },
    });
    await waitFor(() => expect(adapterCalls.getCoolingStatus).toHaveBeenCalled());
    const { signal } = adapterCalls.getCoolingStatus.mock.calls[0][0] as { signal: AbortSignal };

    rerender({ enabled: false });
    expect(signal.aborted).toBe(true);
    await act(async () => failRequest(unauthorized));

    await waitFor(() => expect(result.current.loaded).toBe(true));
    expect(result.current.error).toBeUndefined();
    expect(adapterCalls.refreshAccessToken).not.toHaveBeenCalled();
  });

  it("ignores a failure of the refresh that was in flight", async () => {
    let failRefresh!: (failure: unknown) => void;
    adapterCalls.refreshAccessToken.mockImplementation(() => new Promise((_resolve, reject) => (failRefresh = reject)));
    adapterCalls.getCoolingStatus.mockRejectedValue(unauthorized);
    const { result, rerender } = renderHook(({ enabled }) => useCoolingStatus({ enabled, poll: false }), {
      wrapper: wrapper(),
      initialProps: { enabled: true as boolean },
    });
    await waitFor(() => expect(adapterCalls.refreshAccessToken).toHaveBeenCalled());

    rerender({ enabled: false });
    await act(async () => failRefresh(serverError));

    await waitFor(() => expect(result.current.loaded).toBe(true));
    expect(result.current.error).toBeUndefined();
    expect(adapterCalls.getCoolingStatus).toHaveBeenCalledOnce();
  });
});

describe("the two commands of useFirmwareUpdate", () => {
  const renderFirmware = (fleetHosted = false) =>
    renderHook(() => useFirmwareUpdate(), { wrapper: wrapper(fleetHosted) });

  describe("the check for an update", () => {
    const check = adapterCalls.checkForFirmwareUpdate;

    it("resolves after a successful request", async () => {
      check.mockResolvedValue(undefined);
      const { result } = renderFirmware();

      await expect(result.current.checkFirmwareUpdate()).resolves.toBeUndefined();
      expect(check).toHaveBeenCalledOnce();
    });

    it("rejects with a failure that is not a 401, and sends no refresh request", async () => {
      check.mockRejectedValue(serverError);
      const { result } = renderFirmware();

      await expect(result.current.checkFirmwareUpdate()).rejects.toBe(serverError);
      expect(check).toHaveBeenCalledOnce();
      expect(adapterCalls.refreshAccessToken).not.toHaveBeenCalled();
    });

    it("rejects with the 401 for a miner that ProtoFleet hosts, and sends no refresh request", async () => {
      check.mockRejectedValue(unauthorized);
      const { result } = renderFirmware(true);

      await expect(result.current.checkFirmwareUpdate()).rejects.toBe(unauthorized);
      expect(check).toHaveBeenCalledOnce();
      expect(adapterCalls.refreshAccessToken).not.toHaveBeenCalled();
    });

    it("rejects with the 401 and keeps the session when the refresh has a different failure", async () => {
      check.mockRejectedValue(unauthorized);
      adapterCalls.refreshAccessToken.mockRejectedValue(serverError);
      const { result } = renderFirmware();

      await act(async () => {
        await expect(result.current.checkFirmwareUpdate()).rejects.toBe(unauthorized);
      });
      expect(check).toHaveBeenCalledOnce();
      expect(store().auth.session.status).toBe("authenticated");
    });

    it("sends the request again one time after the refresh, and resolves", async () => {
      check.mockRejectedValueOnce(unauthorized).mockResolvedValue(undefined);
      adapterCalls.refreshAccessToken.mockResolvedValue({ accessToken: "access-2" });
      const { result } = renderFirmware();

      await act(async () => {
        await expect(result.current.checkFirmwareUpdate()).resolves.toBeUndefined();
      });
      expect(check).toHaveBeenCalledTimes(2);
      expect(adapterCalls.refreshAccessToken).toHaveBeenCalledExactlyOnceWith("refresh-1");
      expect(sessionAccessToken()).toBe("access-2");
    });

    it("rejects with the second failure, and sends no third request", async () => {
      check.mockRejectedValueOnce(unauthorized).mockRejectedValue(serverError);
      adapterCalls.refreshAccessToken.mockResolvedValue({ accessToken: "access-2" });
      const { result } = renderFirmware();

      await act(async () => {
        await expect(result.current.checkFirmwareUpdate()).rejects.toBe(serverError);
      });
      expect(check).toHaveBeenCalledTimes(2);
      expect(adapterCalls.refreshAccessToken).toHaveBeenCalledOnce();
    });

    it("rejects with the 403 of an active default password, and records it", async () => {
      check.mockRejectedValue(defaultPassword);
      const { result } = renderFirmware();

      await act(async () => {
        await expect(result.current.checkFirmwareUpdate()).rejects.toBe(defaultPassword);
      });
      expect(check).toHaveBeenCalledOnce();
      expect(store().minerStatus.lifecycle.defaultPasswordActive).toBe(true);
      expect(adapterCalls.refreshAccessToken).not.toHaveBeenCalled();
    });

    it("keeps its identity when the access token changes", async () => {
      const { result } = renderFirmware();
      const before = result.current.checkFirmwareUpdate;

      act(() => {
        store().auth.setAuthTokens({
          accessToken: { value: "access-2", expiry: new Date(Date.now() + 60 * 60 * 1000) },
          refreshToken: { value: "refresh-1", expiry: new Date(Date.now() + 60 * 60 * 1000) },
        });
      });

      // The application shell checks for an update each time this function changes.
      expect(result.current.checkFirmwareUpdate).toBe(before);
    });
  });

  describe("the start of an update", () => {
    const start = adapterCalls.startFirmwareUpdate;

    it("starts the update after the access check, and is pending during the request", async () => {
      let finish!: () => void;
      start.mockImplementation(() => new Promise<void>((resolve) => (finish = resolve)));
      const { result } = renderFirmware();

      await act(async () => {
        await result.current.updateFirmware();
      });

      await waitFor(() => expect(start).toHaveBeenCalledOnce());
      expect(result.current.pendingUpdate).toBe(true);
      await act(async () => finish());
      await waitFor(() => expect(result.current.pendingUpdate).toBe(false));
    });

    it("sends the request again one time after the refresh", async () => {
      start.mockRejectedValueOnce(unauthorized).mockResolvedValue(undefined);
      adapterCalls.refreshAccessToken.mockResolvedValue({ accessToken: "access-2" });
      const { result } = renderFirmware();

      await act(async () => {
        await result.current.updateFirmware();
      });

      await waitFor(() => expect(start).toHaveBeenCalledTimes(2));
      expect(adapterCalls.refreshAccessToken).toHaveBeenCalledExactlyOnceWith("refresh-1");
      await waitFor(() => expect(result.current.pendingUpdate).toBe(false));
    });

    it("rejects with the failure for a miner that ProtoFleet hosts, and is not pending after it", async () => {
      start.mockRejectedValue(serverError);
      const { result } = renderFirmware(true);

      await act(async () => {
        await expect(result.current.updateFirmware()).rejects.toBe(serverError);
      });

      expect(start).toHaveBeenCalledOnce();
      expect(result.current.pendingUpdate).toBe(false);
      expect(adapterCalls.refreshAccessToken).not.toHaveBeenCalled();
    });
  });

  // The two commands go through one function, so the check for an update
  // shows the rule for the two.
  describe("a command after the session changed", () => {
    const check = adapterCalls.checkForFirmwareUpdate;

    const login = () =>
      act(() => {
        store().auth.setAuthTokens({
          accessToken: { value: "access-of-new-login", expiry: new Date(Date.now() + 60 * 60 * 1000) },
          refreshToken: { value: "refresh-of-new-login", expiry: new Date(Date.now() + 60 * 60 * 1000) },
        });
      });

    // Starts the check. The request stays in flight until `failCheck` runs.
    const startCheck = async () => {
      let failCheck!: (failure: unknown) => void;
      check.mockImplementation(() => new Promise((_resolve, reject) => (failCheck = reject)));
      const { result } = renderFirmware();
      const rejected = expect(result.current.checkFirmwareUpdate()).rejects.toBe(unauthorized);
      await waitFor(() => expect(check).toHaveBeenCalledOnce());
      return { rejected, failCheck };
    };

    // Starts the check. Its request gets a 401, and the refresh request stays
    // in flight until `settleRefresh` runs.
    const startRefresh = async () => {
      let settleRefresh!: { resolve: (reply: { accessToken: string }) => void; reject: (failure: unknown) => void };
      adapterCalls.refreshAccessToken.mockImplementation(
        () => new Promise((resolve, reject) => (settleRefresh = { resolve, reject })),
      );
      check.mockRejectedValueOnce(unauthorized).mockResolvedValue(undefined);
      const { result } = renderFirmware();
      const rejected = expect(result.current.checkFirmwareUpdate()).rejects.toBe(unauthorized);
      await waitFor(() => expect(adapterCalls.refreshAccessToken).toHaveBeenCalledExactlyOnceWith("refresh-1"));
      return { rejected, settleRefresh };
    };

    it("sends no refresh request and no second request after a login during the request", async () => {
      const { rejected, failCheck } = await startCheck();

      login();
      await act(async () => failCheck(unauthorized));

      await rejected;
      expect(check).toHaveBeenCalledOnce();
      expect(adapterCalls.refreshAccessToken).not.toHaveBeenCalled();
      expect(sessionAccessToken()).toBe("access-of-new-login");
    });

    it("sends no refresh request and no second request after a logout during the request", async () => {
      const { rejected, failCheck } = await startCheck();

      act(() => store().auth.logout());
      await act(async () => failCheck(unauthorized));

      await rejected;
      expect(check).toHaveBeenCalledOnce();
      expect(adapterCalls.refreshAccessToken).not.toHaveBeenCalled();
    });

    it("sends no second request after a login during the refresh", async () => {
      const { rejected, settleRefresh } = await startRefresh();

      login();
      await act(async () => settleRefresh.resolve({ accessToken: "access-2" }));

      await rejected;
      expect(check).toHaveBeenCalledOnce();
      expect(sessionAccessToken()).toBe("access-of-new-login");
    });

    it("keeps the session of a login when the refresh of the earlier session gets a 401", async () => {
      const { rejected, settleRefresh } = await startRefresh();

      login();
      await act(async () => settleRefresh.reject({ status: 401, error: { message: "Refresh token expired" } }));

      await rejected;
      expect(check).toHaveBeenCalledOnce();
      expect(store().auth.session.status).toBe("authenticated");
      expect(sessionAccessToken()).toBe("access-of-new-login");
      expect(store().ui.showLoginModal).toBe(false);
    });
  });
});
