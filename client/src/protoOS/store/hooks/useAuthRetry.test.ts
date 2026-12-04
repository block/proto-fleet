import { renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, test, vi } from "vitest";
import { useAuthRetry } from "./useAuthRetry";

const mockHandleAuthErrors = vi.fn();
const mockUseMinerHosting = vi.hoisted(() => vi.fn());

vi.mock("./useAuth", () => ({
  useAuthErrors: vi.fn(() => ({ handleAuthErrors: mockHandleAuthErrors })),
}));

vi.mock("@/protoOS/contexts/MinerHostingContext", () => ({
  useMinerHosting: mockUseMinerHosting,
}));

describe("useAuthRetry", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockUseMinerHosting.mockReturnValue({ mode: "direct", isFleetHosted: false });
  });

  test("calls request with plain params — the adapter owns request decoration", async () => {
    const request = vi.fn().mockResolvedValue("result");
    const { result } = renderHook(() => useAuthRetry());

    await result.current({ request });

    // No Authorization header built here anymore; the adapter decorates.
    expect(request).toHaveBeenCalledWith({});
  });

  test("calls onSuccess with the request result", async () => {
    const request = vi.fn().mockResolvedValue("result");
    const onSuccess = vi.fn();
    const { result } = renderHook(() => useAuthRetry());

    await result.current({ request, onSuccess });

    expect(onSuccess).toHaveBeenCalledWith("result");
  });

  test("routes errors through handleAuthErrors", async () => {
    const error = { status: 401, error: { message: "Unauthorized" } };
    const request = vi.fn().mockRejectedValue(error);
    const onError = vi.fn();
    const { result } = renderHook(() => useAuthRetry());

    await result.current({ request, onError });

    expect(mockHandleAuthErrors).toHaveBeenCalledWith({
      error,
      onError: expect.any(Function),
      onSuccess: expect.any(Function),
    });
    // The failure that handleAuthErrors reports goes to the caller.
    mockHandleAuthErrors.mock.calls[0][0].onError(error);
    expect(onError).toHaveBeenCalledExactlyOnceWith(error);
  });

  test("does not use direct miner bearer auth or refresh retry in fleet-hosted mode", async () => {
    mockUseMinerHosting.mockReturnValue({ mode: "fleet", isFleetHosted: true });
    const error = { status: 401, error: { message: "Unauthorized" } };
    const request = vi.fn().mockRejectedValue(error);
    const onError = vi.fn();

    const { result } = renderHook(() => useAuthRetry());

    await result.current({ request, onError });

    expect(request).toHaveBeenCalledWith({});
    expect(onError).toHaveBeenCalledWith(error);
    expect(mockHandleAuthErrors).not.toHaveBeenCalled();
  });

  test("re-runs the request on successful refresh", async () => {
    const error = { status: 401, error: { message: "Unauthorized" } };
    const request = vi.fn().mockRejectedValueOnce(error).mockResolvedValueOnce("retry-result");
    const onSuccess = vi.fn();

    mockHandleAuthErrors.mockImplementation(({ onSuccess: authOnSuccess }) => {
      return authOnSuccess?.();
    });

    const { result } = renderHook(() => useAuthRetry());

    await result.current({ request, onSuccess });

    // Both calls pass plain params; the adapter re-decorates with the token the
    // refresh wrote to the store, so no header is threaded through here.
    expect(request).toHaveBeenCalledTimes(2);
    expect(request).toHaveBeenNthCalledWith(1, {});
    expect(request).toHaveBeenNthCalledWith(2, {});
    expect(onSuccess).toHaveBeenCalledWith("retry-result");
  });

  test("returns a promise that settles after the full retry chain", async () => {
    const error = { status: 401, error: { message: "Unauthorized" } };
    const request = vi.fn().mockRejectedValueOnce(error).mockResolvedValueOnce(undefined);

    let resolveRefresh!: (value: void | Promise<void>) => void;
    mockHandleAuthErrors.mockImplementation(({ onSuccess: authOnSuccess }) => {
      return new Promise<void>((resolve) => {
        resolveRefresh = () => resolve(authOnSuccess?.("fresh-token"));
      });
    });

    const { result } = renderHook(() => useAuthRetry());

    let settled = false;
    const promise = result.current({ request }).then(() => {
      settled = true;
    });

    // Allow microtasks to run
    await new Promise((r) => setTimeout(r, 0));
    expect(settled).toBe(false);

    resolveRefresh();
    await promise;

    expect(settled).toBe(true);
  });

  test("chains async onSuccess properly", async () => {
    const request = vi.fn().mockResolvedValue("data");
    const order: string[] = [];
    const onSuccess = vi.fn().mockImplementation(async () => {
      await new Promise((r) => setTimeout(r, 10));
      order.push("onSuccess-done");
    });

    const { result } = renderHook(() => useAuthRetry());

    await result.current({ request, onSuccess });
    order.push("authRetry-done");

    expect(order).toEqual(["onSuccess-done", "authRetry-done"]);
  });

  test("does not call onError on success", async () => {
    const request = vi.fn().mockResolvedValue("result");
    const onError = vi.fn();
    const { result } = renderHook(() => useAuthRetry());

    await result.current({ request, onError });

    expect(onError).not.toHaveBeenCalled();
    expect(mockHandleAuthErrors).not.toHaveBeenCalled();
  });

  test("does not call onSuccess on error", async () => {
    const error = { status: 500, error: { message: "Server error" } };
    const request = vi.fn().mockRejectedValue(error);
    const onSuccess = vi.fn();

    mockHandleAuthErrors.mockImplementation(({ onError }) => {
      onError?.(error);
    });

    const { result } = renderHook(() => useAuthRetry());

    await result.current({ request, onSuccess });

    expect(onSuccess).not.toHaveBeenCalled();
  });

  test("skips auth retry when shouldRetry returns false", async () => {
    const error = { status: 401, error: { message: "Password verification error" } };
    const request = vi.fn().mockRejectedValue(error);
    const onError = vi.fn();
    const shouldRetry = vi.fn().mockReturnValue(false);

    const { result } = renderHook(() => useAuthRetry());

    await result.current({ request, onError, shouldRetry });

    expect(shouldRetry).toHaveBeenCalledWith(error);
    expect(onError).toHaveBeenCalledWith(error);
    expect(mockHandleAuthErrors).not.toHaveBeenCalled();
  });

  test("proceeds with auth retry when shouldRetry returns true", async () => {
    const error = { status: 401, error: { message: "Unauthorized" } };
    const request = vi.fn().mockRejectedValue(error);
    const onError = vi.fn();
    const shouldRetry = vi.fn().mockReturnValue(true);

    const { result } = renderHook(() => useAuthRetry());

    await result.current({ request, onError, shouldRetry });

    expect(shouldRetry).toHaveBeenCalledWith(error);
    expect(mockHandleAuthErrors).toHaveBeenCalledWith({
      error,
      onError: expect.any(Function),
      onSuccess: expect.any(Function),
    });
  });

  test("treats an AbortError as teardown: no retry, no onError", async () => {
    const abort = new DOMException("The operation was aborted.", "AbortError");
    const request = vi.fn().mockRejectedValue(abort);
    const onError = vi.fn();
    const controller = new AbortController();
    controller.abort();

    const { result } = renderHook(() => useAuthRetry());

    await result.current({ request, onError, signal: controller.signal });

    expect(onError).not.toHaveBeenCalled();
    expect(mockHandleAuthErrors).not.toHaveBeenCalled();
  });

  test("treats a non-abort error as teardown when the signal is aborted", async () => {
    // Simulates the parse-window case: an abort lands mid body-parse, the adapter
    // normalizer rethrows a non-abort error, but our own signal has fired.
    const error = new TypeError("Cannot read properties of null");
    const request = vi.fn().mockRejectedValue(error);
    const onError = vi.fn();
    const controller = new AbortController();
    controller.abort();

    const { result } = renderHook(() => useAuthRetry());

    await result.current({ request, onError, signal: controller.signal });

    expect(onError).not.toHaveBeenCalled();
    expect(mockHandleAuthErrors).not.toHaveBeenCalled();
  });

  test("reports no failure when the signal aborts during a refresh that fails", async () => {
    const error = { status: 401, error: { message: "Unauthorized" } };
    const request = vi.fn().mockRejectedValue(error);
    const onError = vi.fn();
    const controller = new AbortController();
    // The refresh is pending when the caller cancels. Then the refresh fails.
    mockHandleAuthErrors.mockImplementation(({ onError: authOnError }) => {
      controller.abort();
      authOnError?.(error);
    });

    const { result } = renderHook(() => useAuthRetry());

    await result.current({ request, onError, signal: controller.signal });

    expect(mockHandleAuthErrors).toHaveBeenCalledTimes(1);
    expect(onError).not.toHaveBeenCalled();
    expect(request).toHaveBeenCalledTimes(1);
  });

  test("sends no second request when the signal aborts during a successful refresh", async () => {
    const error = { status: 401, error: { message: "Unauthorized" } };
    const request = vi.fn().mockRejectedValue(error);
    const onError = vi.fn();
    const controller = new AbortController();
    mockHandleAuthErrors.mockImplementation(({ onSuccess: authOnSuccess }) => {
      controller.abort();
      return authOnSuccess?.("fresh-token");
    });

    const { result } = renderHook(() => useAuthRetry());

    await result.current({ request, onError, signal: controller.signal });

    expect(request).toHaveBeenCalledTimes(1);
    expect(onError).not.toHaveBeenCalled();
  });

  test("does not retry more than once after a successful refresh", async () => {
    const error = { status: 401, error: { message: "Unauthorized" } };
    const request = vi.fn().mockRejectedValue(error);
    const onError = vi.fn();

    mockHandleAuthErrors.mockImplementation(({ onSuccess: authOnSuccess }) => {
      return authOnSuccess?.("fresh-token");
    });

    const { result } = renderHook(() => useAuthRetry());

    await result.current({ request, onError });

    expect(request).toHaveBeenCalledTimes(2);
    expect(mockHandleAuthErrors).toHaveBeenCalledTimes(1);
    expect(onError).toHaveBeenCalledWith(error);
  });
});
