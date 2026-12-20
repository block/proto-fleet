import { useCallback, useMemo, useState } from "react";

import type { TelemetryLevel } from "@/protoOS/api/adapters/types";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import { useMinerStore } from "@/protoOS/store";
import { useAuthRetry } from "@/protoOS/store/hooks/useAuthRetry";
import { beginStoreWrite } from "@/protoOS/store/storeWriteGuard";
import { usePoll } from "@/shared/hooks/usePoll";

interface UseTelemetryProps {
  level?: TelemetryLevel[];
  poll?: boolean;
  pollIntervalMs?: number;
  enabled?: boolean;
}

const useTelemetry = ({
  level = ["miner", "hashboard"],
  poll = true,
  pollIntervalMs = 15_000,
  enabled = true,
}: UseTelemetryProps = {}) => {
  const { adapter } = useMinerHosting();
  const authRetry = useAuthRetry();
  const data = useMinerStore((state) => state.telemetry);
  const [error, setError] = useState<string>();
  const [pending, setPending] = useState(false);

  const fetchData = useCallback(
    async (signal: AbortSignal) => {
      if (!adapter) return;
      setPending(true);
      const levelScope = [...new Set(level)].sort().join(",") || "none";
      const accept = beginStoreWrite(`telemetry:current:${levelScope}`);
      try {
        await authRetry({
          // The `async` function changes a failure that the adapter throws
          // before it returns a promise into a rejection.
          request: async (params) => adapter.getCurrentTelemetry(level, params),
          onSuccess: (normalized) => {
            if (accept()) {
              useMinerStore.getState().telemetry.mergeTelemetry(normalized, accept.requestId);
              setError(undefined);
            }
          },
          onError: (response) =>
            setError(
              response?.error?.message ?? (response instanceof Error ? response.message : "Unknown error occurred"),
            ),
          signal,
        });
      } finally {
        setPending(false);
      }
    },
    [adapter, authRetry, level],
  );

  usePoll({ fetchData, enabled, poll, pollIntervalMs });
  return useMemo(() => ({ pending, error, data }), [pending, error, data]);
};

export { useTelemetry };
