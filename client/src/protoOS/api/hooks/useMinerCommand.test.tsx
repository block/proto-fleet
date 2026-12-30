import type { ReactNode } from "react";
import { act, renderHook } from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import { useMiningStart } from "./useMiningStart";
import { useMiningStop } from "./useMiningStop";
import { useSystemReboot } from "./useSystemReboot";
import { MdkV1Adapter } from "@/protoOS/api/adapters/mdkV1/MdkV1Adapter";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { MinerHostingStub } from "@/protoOS/tests/MinerHostingStub";
import { createDeferred } from "@/tests/deferred";

const adapter = MdkV1Adapter.fromConfig({ baseUrl: "" });
const wrapper = ({ children }: { children: ReactNode }) => (
  <MinerHostingStub adapter={adapter} adapterId="mdk-v1">
    {children}
  </MinerHostingStub>
);

afterEach(() => {
  vi.restoreAllMocks();
  useMinerStore.getState().auth.logout();
});

test("start stays pending through an auth retry and keeps the same callback", async () => {
  const expiry = new Date(Date.now() + 60_000);
  useMinerStore.getState().auth.setAuthTokens({
    accessToken: { value: "old", expiry },
    refreshToken: { value: "refresh", expiry },
  });
  const retry = createDeferred();
  const start = vi
    .spyOn(adapter, "startMining")
    .mockRejectedValueOnce({ status: 401 })
    .mockReturnValueOnce(retry.promise);
  const refresh = vi.spyOn(adapter, "refreshAccessToken").mockResolvedValue({ accessToken: "renewed" });
  const onSuccess = vi.fn();
  const onError = vi.fn();
  const { result, rerender } = renderHook(useMiningStart, { wrapper });
  const initial = result.current;
  rerender();
  expect(result.current).toBe(initial);

  await act(async () => initial.startMining({ onSuccess, onError }));
  expect(refresh).toHaveBeenCalledExactlyOnceWith("refresh");
  expect(start).toHaveBeenCalledTimes(2);
  expect(result.current.startMining).toBe(initial.startMining);
  expect(result.current.pending).toBe(true);
  expect(onSuccess).not.toHaveBeenCalled();

  await act(async () => retry.resolve());
  expect(result.current.pending).toBe(false);
  expect(onSuccess).toHaveBeenCalledOnce();
  expect(onError).not.toHaveBeenCalled();
});

test("overlapping stops each clear pending when they settle and keep their own callbacks", async () => {
  const first = createDeferred();
  const second = createDeferred();
  const stop = vi.spyOn(adapter, "stopMining").mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise);
  const onSuccess = vi.fn();
  const onError = vi.fn();
  const failure = { status: 503 };
  const { result } = renderHook(useMiningStop, { wrapper });
  const { stopMining } = result.current;

  act(() => stopMining({ onError }));
  expect(result.current.stopMining).toBe(stopMining);
  act(() => result.current.stopMining({ onSuccess }));
  expect(stop).toHaveBeenCalledTimes(2);
  expect(result.current.pending).toBe(true);

  await act(async () => first.reject(failure));
  expect(onError).toHaveBeenCalledExactlyOnceWith(failure);
  expect(result.current.pending).toBe(false);
  expect(onSuccess).not.toHaveBeenCalled();
  await act(async () => second.resolve());
  expect(onSuccess).toHaveBeenCalledOnce();
});

test("reboot stays pending on success and clears pending on error", async () => {
  const failure = { status: 500 };
  vi.spyOn(adapter, "rebootSystem").mockResolvedValueOnce(undefined).mockRejectedValueOnce(failure);
  const onSuccess = vi.fn();
  const onError = vi.fn();
  const { result } = renderHook(useSystemReboot, { wrapper });

  await act(async () => result.current.rebootSystem({ onSuccess }));
  expect(onSuccess).toHaveBeenCalledOnce();
  expect(result.current.pending).toBe(true);

  await act(async () => result.current.rebootSystem({ onError }));
  expect(onError).toHaveBeenCalledExactlyOnceWith(failure);
  expect(result.current.pending).toBe(false);
});
