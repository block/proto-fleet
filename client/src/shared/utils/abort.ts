import { Code, ConnectError } from "@connectrpc/connect";

// Cancellation is plumbed end-to-end through the protoOS adapters: an
// `AbortSignal` on `AdapterRequestOptions` reaches `fetch`. These helpers let
// hooks and the fan-out treat aborts as an ordinary, non-error outcome — a
// navigation or unmount cancelling in-flight work is expected, not a failure.

/**
 * True when `error` comes from a cancelled request. This is the abort that an
 * aborted fetch or AbortController produces. With `signal`, it is also a
 * Connect "canceled" error for a request whose signal is aborted. A "canceled"
 * error without an aborted signal comes from the server, and it is a failure.
 */
export const isAbortError = (error: unknown, signal?: AbortSignal): boolean =>
  (error instanceof DOMException && error.name === "AbortError") ||
  (error instanceof ConnectError && error.code === Code.Canceled && Boolean(signal?.aborted));
