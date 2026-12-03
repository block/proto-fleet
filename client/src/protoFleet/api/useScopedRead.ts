import { useCallback, useRef, useState } from "react";

import { useAuthErrors } from "@/protoFleet/store";
import { usePoll } from "@/shared/hooks/usePoll";

interface UseScopedReadOptions<T> {
  /**
   * Identifies the data that the hook reads. A new key removes the data and
   * the error, and it drops each response of the old key.
   */
  scopeKey: string;
  /** Reads the data of the scope. Memoize it: a new function is a new `refetch`. */
  read: () => Promise<T>;
  /**
   * When false, the hook makes no request, and the last good data stays. Thus
   * a caller can stop and start the poll without a loading state.
   * @default true
   */
  enabled?: boolean;
  /** When true, the scope has nothing to read, and the hook makes no request. @default false */
  skip?: boolean;
  /** When set, the hook reads again this long after each response. */
  pollIntervalMs?: number;
  /** Receives the message of each failed read, for a log entry. Memoize it. */
  onError?: (message: string) => void;
}

interface ScopedReadResult<T> {
  /** The last good data of the scope. A failed read does not remove it. */
  data: T | undefined;
  /** True during the first read of the scope. A later read does not set it. */
  isLoading: boolean;
  /** True after one read of the scope returned data. A scope whose only read failed is not loaded. */
  hasLoaded: boolean;
  /** The message of the last read, if that read failed. */
  error: string | null;
  /** Reads now. The response of an earlier read that is still in flight is dropped. */
  refetch: () => void;
}

/**
 * Reads the data of one scope and keeps the last good data.
 *
 * - The loading state shows only for the first read of a scope.
 * - A failed read sets `error` and keeps `data`.
 * - A response is dropped if a newer read or a new scope started after its
 *   request.
 *
 * The first read starts at mount. With `pollIntervalMs`, the next read starts
 * that long after each response.
 */
export const useScopedRead = <T>({
  scopeKey,
  read,
  enabled = true,
  skip = false,
  pollIntervalMs,
  onError,
}: UseScopedReadOptions<T>): ScopedReadResult<T> => {
  const { handleAuthErrors } = useAuthErrors();
  const [data, setData] = useState<T | undefined>(undefined);
  const [isLoading, setIsLoading] = useState(false);
  const [hasLoaded, setHasLoaded] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const requestIdRef = useRef(0);
  const hasLoadedRef = useRef(false);

  // Reset on scope change so a stale response from a previous scope can't
  // land. The reset is in the render that detects the change, so no render
  // shows the data or the error of the previous scope.
  const prevScopeRef = useRef(scopeKey);
  if (prevScopeRef.current !== scopeKey) {
    prevScopeRef.current = scopeKey;
    ++requestIdRef.current;
    hasLoadedRef.current = false;
    setHasLoaded(false);
    setData(undefined);
    setError(null);
  }

  const fetchData = useCallback(async () => {
    if (!enabled || skip) {
      ++requestIdRef.current;
      setIsLoading(false);
      return;
    }

    const thisRequestId = ++requestIdRef.current;
    if (!hasLoadedRef.current) {
      setIsLoading(true);
    }
    setError(null);

    try {
      const response = await read();
      if (thisRequestId !== requestIdRef.current) return;
      setData(response);
      hasLoadedRef.current = true;
      setHasLoaded(true);
    } catch (err) {
      if (thisRequestId !== requestIdRef.current) return;
      handleAuthErrors({
        error: err,
        onError: () => {
          const message = err instanceof Error ? err.message : String(err);
          setError(message);
          onError?.(message);
        },
      });
    } finally {
      if (thisRequestId === requestIdRef.current) {
        setIsLoading(false);
      }
    }
  }, [read, onError, enabled, skip, handleAuthErrors]);

  // `usePoll` makes the first read when enabled, and the later reads when
  // there is an interval. The key starts the poll again for a new scope.
  usePoll({
    fetchData,
    params: scopeKey,
    poll: pollIntervalMs !== undefined,
    pollIntervalMs,
    enabled,
  });

  return { data, isLoading, hasLoaded, error, refetch: fetchData };
};
