import { useCallback } from "react";

import { getErrorMessage } from "@/protoFleet/api/getErrorMessage";
import { useAuthErrors } from "@/protoFleet/store";
import { isAbortError } from "@/shared/utils/abort";

/**
 * The callbacks of an api hook function that reports its result through
 * callbacks. The function calls `onSuccess` or `onError`, and then `onFinally`.
 */
export interface RpcCallbacks<T = void> {
  onSuccess?: (value: T) => void;
  /** Receives the message of the error, for display. */
  onError?: (message: string) => void;
  /** Runs after each request, also after a failure. */
  onFinally?: () => void;
}

/** `RpcCallbacks` for a function whose request the caller can cancel. */
export interface AbortableRpcCallbacks<T = void> extends RpcCallbacks<T> {
  /**
   * Cancels the request. After an abort, the function does not call
   * `onSuccess`, and the abort error does not call `onError`.
   */
  signal?: AbortSignal;
}

interface ReportRpcErrorOptions {
  /** The signal of the request. The reporter ignores the abort error of this signal. */
  signal?: AbortSignal;
  /**
   * Receives the message of the error, for display, and no other argument.
   * Thus a callback of the hook caller can be the value of this option.
   */
  onError?: (message: string) => void;
  /** The message for an error that has no message. */
  fallback?: string;
}

type ReportRpcError = (error: unknown, options?: ReportRpcErrorOptions) => void;

/**
 * Returns the function that reports the error of an RPC. Call it in the
 * `catch` block of each api hook function. The function does these steps:
 *
 * 1. It ignores the error of a cancelled request (`isAbortError(error, signal)`).
 *    A server error that arrives after an abort is not an abort error, and the
 *    function reports it.
 * 2. It logs the user out when the session is not valid.
 * 3. It calls `onError` with the message of the error. The message has no
 *    "[code]" prefix.
 */
export const useRpcErrorReporter = (): ReportRpcError => {
  const { handleAuthErrors } = useAuthErrors();
  return useCallback(
    (error, { signal, onError, fallback } = {}) => {
      if (isAbortError(error, signal)) return;
      handleAuthErrors({ error, onError: () => onError?.(getErrorMessage(error, fallback)) });
    },
    [handleAuthErrors],
  );
};
