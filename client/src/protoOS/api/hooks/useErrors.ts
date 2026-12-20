import { useCallback, useMemo, useState } from "react";

import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import { useSetErrors } from "@/protoOS/store";
import type { MinerError, MinerErrorObservations } from "@/protoOS/store/contract";
import { useAuthRetry } from "@/protoOS/store/hooks/useAuthRetry";
import { beginStoreWrite } from "@/protoOS/store/storeWriteGuard";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { usePoll } from "@/shared/hooks/usePoll";

type UseErrorsProps = {
  enabled?: boolean;
  poll?: boolean;
  pollIntervalMs?: number;
};

const useErrors = ({ enabled = true, poll = false, pollIntervalMs }: UseErrorsProps = {}) => {
  const { adapter } = useMinerHosting();
  const authRetry = useAuthRetry();
  const byOwner = useMinerStore((state) => state.minerStatus.errorsByOwner);
  const data = useMemo(() => [...byOwner.values()].flat(), [byOwner]);
  const [error, setError] = useState<string>();
  const [pending, setPending] = useState(false);
  const setErrors = useSetErrors();

  const fetchData = useCallback(
    (signal: AbortSignal) => {
      if (!adapter) return;

      setPending(true);
      const accept = beginStoreWrite("errors:current");
      setError(undefined);
      return authRetry<MinerError[] | MinerErrorObservations>({
        request: (params) => adapter.getErrorObservations?.(params) ?? adapter.getErrors(params),
        onSuccess: (errors) => {
          if (accept()) setErrors(errors, adapter.telemetryNow?.(), accept.requestId);
        },
        onError: (response) => setError(response?.error?.message ?? "An error occurred"),
        signal,
      }).finally(() => setPending(false));
    },
    [adapter, authRetry, setErrors],
  );

  // Start the initial fetch once device discovery has supplied an adapter.
  usePoll({ fetchData, enabled: enabled && Boolean(adapter), poll, pollIntervalMs });

  return useMemo(() => ({ fetchData, pending, error, data }), [fetchData, pending, error, data]);
};

export { useErrors };
