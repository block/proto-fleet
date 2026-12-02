import { useCallback, useEffect, useState } from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import { marketDataClient } from "@/protoFleet/api/clients";
import type { GetMarketDataResponse } from "@/protoFleet/api/generated/marketdata/v1/marketdata_pb";
import { useAuthErrors } from "@/protoFleet/store";
import { usePoll } from "@/shared/hooks/usePoll";

export const MARKET_DATA_POLL_MS = 60_000;

export const useMarketData = () => {
  const { handleAuthErrors } = useAuthErrors();
  // False after the server turns market data off or denies the caller. The poll
  // then stops until `refetch` or a remount asks again.
  const [available, setAvailable] = useState(true);
  const [state, setState] = useState<{
    data?: GetMarketDataResponse;
    error: boolean;
    now: number;
  }>(() => ({ error: false, now: Date.now() }));

  const fetchData = useCallback(
    async (signal: AbortSignal) => {
      try {
        const data = await marketDataClient.getMarketData({}, { signal, timeoutMs: 12_000 });
        if (signal.aborted) return;
        setAvailable(data.enabled);
        setState({ data, error: false, now: Date.now() });
      } catch (error) {
        if (signal.aborted) return;
        if (error instanceof ConnectError && error.code === Code.PermissionDenied) {
          // Org-only client permissions cannot represent site-scoped readers.
          // Use the server's capability verdict and stop polling denied callers.
          setAvailable(false);
          setState({ error: false, now: Date.now() });
        } else {
          handleAuthErrors({ error });
          setState((previous) => ({ ...previous, error: true, now: Date.now() }));
        }
      }
    },
    [handleAuthErrors],
  );

  const { refetch: fetchNow } = usePoll({
    fetchData,
    poll: true,
    pollIntervalMs: MARKET_DATA_POLL_MS,
    enabled: available,
    pauseWhenHidden: true,
  });

  // The poll stops on a hidden page, so `now` is old when the page is visible again.
  useEffect(() => {
    const onVisibilityChange = () => {
      if (document.visibilityState === "visible") setState((previous) => ({ ...previous, now: Date.now() }));
    };
    document.addEventListener("visibilitychange", onVisibilityChange);
    return () => document.removeEventListener("visibilitychange", onVisibilityChange);
  }, []);

  const refetch = useCallback(() => {
    setAvailable(true);
    fetchNow();
  }, [fetchNow]);
  return { ...state, refetch };
};
