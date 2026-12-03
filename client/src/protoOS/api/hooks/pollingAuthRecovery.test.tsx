import type { ReactNode } from "react";
import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { useErrors } from "./useErrors";
import { useMiningStatus } from "./useMiningStatus";
import { useTelemetry } from "./useTelemetry";
import { moduleFixture } from "@/protoOS/api/adapters/mdkV2/moduleFixtures";
import type { MinerAdapter } from "@/protoOS/api/adapters/types";
import {
  asModuleId,
  type MinerError,
  type OperationalStatus,
  ROOT_MODULE_ID,
  ROOT_MODULE_KEY,
} from "@/protoOS/store/contract";
import { __resetRefreshInFlightForTest } from "@/protoOS/store/hooks/useAuth";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { MinerHostingStub } from "@/protoOS/tests/MinerHostingStub";
import { seedHardware } from "@/protoOS/tests/seedMinerStore";

// Three hooks read the data that the application shell polls: the mining
// status, the errors, and the telemetry. These tests pin what each one does
// with a failure. They use the real store and the real authentication hooks.
// Only the adapter is a double.

const adapterCalls = {
  getMiningStatus: vi.fn(),
  getErrors: vi.fn(),
  getCurrentTelemetry: vi.fn(),
  refreshAccessToken: vi.fn(),
};
const adapter = adapterCalls as unknown as MinerAdapter;

const store = () => useMinerStore.getState();

const miningStatus: OperationalStatus = {
  owner: { kind: "module", id: ROOT_MODULE_ID },
  resource: { status: "ready", updatedAtMs: 1 },
  miningStatus: "mining",
};

const minerError: MinerError = {
  id: "psu-fault",
  code: "psu-fault",
  message: "PSU fault",
  severity: "critical",
  owner: { kind: "module", id: asModuleId("module:1") },
  source: { kind: "psu", slot: 1 },
};

// The telemetry of a module that has one PSU. The store shows the PSU reading
// only after the hook stores this telemetry.
const telemetryWithPsu = moduleFixture("healthy");
const psuId = [...telemetryWithPsu.hardware.topology!.modules.values()][0].psuIds[0];

const wrapper =
  (fleetHosted: boolean) =>
  ({ children }: { children: ReactNode }) => (
    <MinerHostingStub adapter={adapter} adapterId="mdk-v1" fleetHosted={fleetHosted}>
      {children}
    </MinerHostingStub>
  );

interface Harness {
  name: string;
  request: ReturnType<typeof vi.fn>;
  response: unknown;
  /** The text that the hook shows for a failure that has no message. */
  fallback: string;
  render: (fleetHosted?: boolean) => { result: { current: { error?: string; pending: boolean } } };
  isStored: () => boolean;
}

const harnesses: Harness[] = [
  {
    name: "useMiningStatus",
    request: adapterCalls.getMiningStatus,
    response: miningStatus,
    fallback: "An error occurred",
    render: (fleetHosted = false) =>
      renderHook(
        () => {
          const { error, pending } = useMiningStatus({ poll: false });
          return { error, pending };
        },
        { wrapper: wrapper(fleetHosted) },
      ),
    isStored: () => store().minerStatus.operationalByOwner.get(ROOT_MODULE_KEY)?.miningStatus === "mining",
  },
  {
    name: "useErrors",
    request: adapterCalls.getErrors,
    response: [minerError],
    fallback: "An error occurred",
    render: (fleetHosted = false) =>
      renderHook(
        () => {
          const { error, pending } = useErrors({ poll: false });
          return { error, pending };
        },
        { wrapper: wrapper(fleetHosted) },
      ),
    isStored: () => [...store().minerStatus.errorsByOwner.values()].flat().some((error) => error.id === "psu-fault"),
  },
  {
    name: "useTelemetry",
    request: adapterCalls.getCurrentTelemetry,
    response: telemetryWithPsu.telemetry,
    fallback: "Unknown error occurred",
    render: (fleetHosted = false) =>
      renderHook(
        () => {
          const { error, pending } = useTelemetry({ level: ["hashboard"], poll: false });
          return { error, pending };
        },
        { wrapper: wrapper(fleetHosted) },
      ),
    isStored: () => store().telemetry.psus.get(psuId)?.inputPower?.latest?.value === 4282,
  },
];

const unauthorized = { status: 401, error: { message: "Unauthorized" } };

const sessionAccessToken = () => {
  const session = store().auth.session;
  return session.mode === "bearer" ? session.accessToken?.value : undefined;
};

beforeEach(() => {
  __resetRefreshInFlightForTest();
  Object.values(adapterCalls).forEach((call) => call.mockReset());
  act(() => {
    store().resetDeviceData();
    // The module of the telemetry fixture, with no PSU yet.
    const initial = moduleFixture("noPsu");
    seedHardware(initial.hardware);
    store().telemetry.mergeTelemetry(initial.telemetry);
    store().auth.setAuthTokens({
      accessToken: { value: "access-1", expiry: new Date(Date.now() + 60 * 60 * 1000) },
      refreshToken: { value: "refresh-1", expiry: new Date(Date.now() + 60 * 60 * 1000) },
    });
    store().ui.setShowLoginModal(false);
    store().minerStatus.setDefaultPasswordActive(undefined);
  });
});

afterEach(() => {
  act(() => {
    store().auth.logout();
    store().resetDeviceData();
  });
});

describe.each(harnesses)("$name", ({ request, response, fallback, render, isStored }) => {
  const settled = async (result: { current: { pending: boolean } }) => {
    await waitFor(() => expect(request).toHaveBeenCalled());
    await waitFor(() => expect(result.current.pending).toBe(false));
  };

  it("stores the response", async () => {
    request.mockResolvedValue(response);
    expect(isStored()).toBe(false);

    const { result } = render();
    await settled(result);

    expect(isStored()).toBe(true);
    expect(result.current.error).toBeUndefined();
    expect(request).toHaveBeenCalledOnce();
    expect(adapterCalls.refreshAccessToken).not.toHaveBeenCalled();
  });

  it("shows the message of a failure that is not a 401, and sends no refresh request", async () => {
    request.mockRejectedValue({ status: 500, error: { message: "Server error" } });

    const { result } = render();
    await settled(result);

    await waitFor(() => expect(result.current.error).toBe("Server error"));
    expect(isStored()).toBe(false);
    expect(request).toHaveBeenCalledOnce();
    expect(adapterCalls.refreshAccessToken).not.toHaveBeenCalled();
  });

  it("shows its fallback text for a failure that has no message", async () => {
    request.mockRejectedValue({ status: 500 });

    const { result } = render();
    await settled(result);

    await waitFor(() => expect(result.current.error).toBe(fallback));
  });

  it("ignores a request that was aborted", async () => {
    request.mockRejectedValue(new DOMException("The operation was aborted.", "AbortError"));

    const { result } = render();
    await settled(result);

    expect(result.current.error).toBeUndefined();
    expect(adapterCalls.refreshAccessToken).not.toHaveBeenCalled();
  });

  it("sends no refresh request for a miner that ProtoFleet hosts", async () => {
    request.mockRejectedValue(unauthorized);

    const { result } = render(true);
    await settled(result);

    await waitFor(() => expect(result.current.error).toBe("Unauthorized"));
    expect(request).toHaveBeenCalledOnce();
    expect(adapterCalls.refreshAccessToken).not.toHaveBeenCalled();
    expect(store().ui.showLoginModal).toBe(false);
  });

  it("records that the default password is active", async () => {
    request.mockRejectedValue({
      status: 403,
      error: { error: { code: "DEFAULT_PASSWORD_ACTIVE", message: "Change the default password" } },
    });

    const { result } = render();
    await settled(result);

    await waitFor(() => expect(store().minerStatus.lifecycle.defaultPasswordActive).toBe(true));
    expect(result.current.error).toBe(fallback);
    expect(adapterCalls.refreshAccessToken).not.toHaveBeenCalled();
  });

  it("refreshes the access token one time after a 401", async () => {
    request.mockRejectedValueOnce(unauthorized).mockResolvedValue(response);
    adapterCalls.refreshAccessToken.mockResolvedValue({ accessToken: "access-2" });

    const { result } = render();
    await settled(result);

    await waitFor(() => expect(sessionAccessToken()).toBe("access-2"));
    expect(adapterCalls.refreshAccessToken).toHaveBeenCalledExactlyOnceWith("refresh-1");
    expect(store().auth.session.status).toBe("authenticated");
    expect(store().ui.showLoginModal).toBe(false);
  });

  it("logs out and shows the login modal when the refresh also gets a 401", async () => {
    request.mockRejectedValue(unauthorized);
    adapterCalls.refreshAccessToken.mockRejectedValue({ status: 401, error: { message: "Refresh token expired" } });

    const { result } = render();
    await settled(result);

    await waitFor(() => expect(store().auth.session.status).toBe("unauthenticated"));
    expect(store().ui.showLoginModal).toBe(true);
    await waitFor(() => expect(result.current.error).toBe("Unauthorized"));
    expect(adapterCalls.refreshAccessToken).toHaveBeenCalledOnce();
  });

  it("keeps the session when the refresh has a failure that is not a 401", async () => {
    request.mockRejectedValue(unauthorized);
    adapterCalls.refreshAccessToken.mockRejectedValue({ status: 500, error: { message: "Server error" } });

    const { result } = render();
    await settled(result);

    await waitFor(() => expect(result.current.error).toBe("Unauthorized"));
    expect(store().auth.session.status).toBe("authenticated");
    expect(store().ui.showLoginModal).toBe(false);
    expect(sessionAccessToken()).toBe("access-1");
  });
});
