import { useCallback, useMemo, useState } from "react";

import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import { useSetMiningStatus, useMiningStatus as useStoredMiningStatus } from "@/protoOS/store";
import type { OperationalStatus } from "@/protoOS/store/contract";
import { useAuthRetry } from "@/protoOS/store/hooks/useAuthRetry";
import { beginStoreWrite } from "@/protoOS/store/storeWriteGuard";
import { usePoll } from "@/shared/hooks/usePoll";

interface GetMiningStatusProps {
  onSuccess?: (status?: OperationalStatus) => void;
  signal?: AbortSignal;
}

type UseMiningStatusProps = {
  enabled?: boolean;
  poll?: boolean;
  pollIntervalMs?: number;
};

const useMiningStatus = ({ enabled = true, poll = false, pollIntervalMs }: UseMiningStatusProps = {}) => {
  const { adapter } = useMinerHosting();
  const authRetry = useAuthRetry();
  const data = useStoredMiningStatus();
  const [error, setError] = useState<string>();
  const [pending, setPending] = useState(false);
  const setMiningStatus = useSetMiningStatus();

  const fetchData = useCallback(
    ({ onSuccess, signal }: GetMiningStatusProps = {}) => {
      if (!enabled || !adapter) return;

      setPending(true);
      const accept = beginStoreWrite("operationalStatus:module:root");
      setError(undefined);
      return authRetry({
        request: (params) => adapter.getMiningStatus(params),
        onSuccess: (status) => {
          if (!accept()) return;
          setMiningStatus(status);
          onSuccess?.(status);
        },
        onError: (response) => setError(response?.error?.message ?? "An error occurred"),
        signal,
      }).finally(() => setPending(false));
    },
    [adapter, authRetry, enabled, setMiningStatus],
  );

  usePoll({ fetchData: (signal) => fetchData({ signal }), enabled, poll, pollIntervalMs });

  return useMemo(() => ({ fetchData, data, pending, error }), [fetchData, data, pending, error]);
};

export { useMiningStatus };
