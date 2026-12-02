import { describe, expect, test } from "vitest";
import { Code, ConnectError } from "@connectrpc/connect";

import { isAbortError } from "./abort";

const abortedSignal = () => {
  const controller = new AbortController();
  controller.abort();
  return controller.signal;
};

describe("isAbortError", () => {
  test("accepts the abort of a fetch or an AbortController", () => {
    expect(isAbortError(new DOMException("The operation was aborted.", "AbortError"))).toBe(true);
  });

  test("rejects other errors", () => {
    expect(isAbortError(new DOMException("Timeout", "TimeoutError"))).toBe(false);
    expect(isAbortError(Object.assign(new Error("aborted"), { name: "AbortError" }))).toBe(false);
    expect(isAbortError(new Error("offline"), abortedSignal())).toBe(false);
    expect(isAbortError(undefined)).toBe(false);
  });

  test("accepts a Connect canceled error only when the signal of the request is aborted", () => {
    const canceled = new ConnectError("canceled", Code.Canceled);
    expect(isAbortError(canceled, abortedSignal())).toBe(true);
    expect(isAbortError(canceled, new AbortController().signal)).toBe(false);
    expect(isAbortError(canceled)).toBe(false);
  });

  test("rejects a Connect error with a different code", () => {
    expect(isAbortError(new ConnectError("unavailable", Code.Unavailable), abortedSignal())).toBe(false);
  });
});
