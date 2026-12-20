import { useCallback, useEffect, useRef } from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import { usePoll } from "@/shared/hooks/usePoll";

export function isPermanentMenuError(error: unknown) {
  return (
    error instanceof ConnectError &&
    [Code.PermissionDenied, Code.Unauthenticated, Code.Unimplemented, Code.InvalidArgument].includes(error.code)
  );
}

// Hidden menus must recover without a click. Back off rather than giving up
// permanently; returning to the page also triggers a fresh read.
export function useMenuRefresh(
  params: string,
  enabled: boolean,
  refresh: (signal: AbortSignal) => Promise<"retry" | "poll" | undefined>,
) {
  const retryDelay = useRef(4000);
  const nextDelay = useRef<number | undefined>(undefined);
  useEffect(() => {
    retryDelay.current = 4000;
    nextDelay.current = undefined;
  }, [params, enabled]);
  const interval = useCallback(() => nextDelay.current, []);
  usePoll({
    params,
    enabled,
    poll: true,
    pauseWhenHidden: true,
    pollIntervalMs: interval,
    fetchData: async (signal) => {
      const result = await refresh(signal);
      if (signal.aborted) return;
      if (result === "retry") {
        nextDelay.current = Math.min(60_000, retryDelay.current * (0.8 + Math.random() * 0.4));
        retryDelay.current = Math.min(retryDelay.current * 2, 60_000);
      } else {
        retryDelay.current = 4000;
        nextDelay.current = result === "poll" ? 4000 : undefined;
      }
    },
  });
}
