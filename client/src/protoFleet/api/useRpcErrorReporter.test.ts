import { renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { Code, ConnectError } from "@connectrpc/connect";

import { useRpcErrorReporter } from "./useRpcErrorReporter";
import { useFleetStore } from "@/protoFleet/store";

const setAuthenticated = (isAuthenticated: boolean) =>
  useFleetStore.setState((state) => {
    state.auth.isAuthenticated = isAuthenticated;
  });

const isAuthenticated = () => useFleetStore.getState().auth.isAuthenticated;

const abortedSignal = () => {
  const controller = new AbortController();
  controller.abort();
  return controller.signal;
};

describe("useRpcErrorReporter", () => {
  beforeEach(() => setAuthenticated(true));

  const report = () => renderHook(() => useRpcErrorReporter()).result.current;

  it("gives onError the message without the code prefix, and no other argument", () => {
    const onError = vi.fn();
    report()(new ConnectError("name is taken", Code.AlreadyExists), { onError });
    expect(onError).toHaveBeenCalledExactlyOnceWith("name is taken");
    expect(isAuthenticated()).toBe(true);
  });

  it("uses the fallback for an error that has no message", () => {
    const onError = vi.fn();
    report()(new ConnectError("", Code.Internal), { onError, fallback: "Could not save" });
    expect(onError).toHaveBeenCalledExactlyOnceWith("Could not save");
  });

  it("uses an empty message when the error has no message and there is no fallback", () => {
    const onError = vi.fn();
    report()(new ConnectError("", Code.Internal), { onError });
    expect(onError).toHaveBeenCalledExactlyOnceWith("");
  });

  it("logs the user out when the session is not valid, and reports the error", () => {
    const onError = vi.fn();
    report()(new ConnectError("session expired", Code.Unauthenticated), { onError });
    expect(isAuthenticated()).toBe(false);
    expect(onError).toHaveBeenCalledExactlyOnceWith("session expired");
  });

  it("logs the user out without an onError callback", () => {
    report()(new ConnectError("session expired", Code.Unauthenticated));
    expect(isAuthenticated()).toBe(false);
  });

  it("ignores the abort error of an aborted fetch", () => {
    const onError = vi.fn();
    report()(new DOMException("The operation was aborted.", "AbortError"), { onError });
    expect(onError).not.toHaveBeenCalled();
  });

  it("ignores a Connect canceled error when the signal of the request is aborted", () => {
    const onError = vi.fn();
    report()(new ConnectError("canceled", Code.Canceled), { signal: abortedSignal(), onError });
    expect(onError).not.toHaveBeenCalled();
  });

  it("reports a Connect canceled error when the signal of the request is not aborted", () => {
    const onError = vi.fn();
    report()(new ConnectError("canceled", Code.Canceled), { signal: new AbortController().signal, onError });
    expect(onError).toHaveBeenCalledExactlyOnceWith("canceled");
  });

  it("reports a server error that arrives after an abort", () => {
    const onError = vi.fn();
    report()(new ConnectError("no permission", Code.PermissionDenied), { signal: abortedSignal(), onError });
    expect(onError).toHaveBeenCalledExactlyOnceWith("no permission");
  });

  it("does not log the user out for an abort error", () => {
    report()(new ConnectError("canceled", Code.Canceled), { signal: abortedSignal() });
    expect(isAuthenticated()).toBe(true);
  });

  it("has a stable identity", () => {
    const { result, rerender } = renderHook(() => useRpcErrorReporter());
    const first = result.current;
    rerender();
    expect(result.current).toBe(first);
  });
});
