import { useCallback, useMemo, useState } from "react";

import type { SystemLogs } from "@/protoOS/api/adapters/types";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import { useAuthRetry } from "@/protoOS/store/hooks/useAuthRetry";

interface UseSystemLogsProps {
  lines: number;
}

const useSystemLogs = () => {
  const { adapter } = useMinerHosting();
  const authRetry = useAuthRetry();
  const [data, setData] = useState<SystemLogs>();
  const [error, setError] = useState<string>();
  const [pending, setPending] = useState<boolean>(false);

  const fetchData = useCallback(
    async ({ lines }: UseSystemLogsProps) => {
      if (!adapter) return;

      setPending(true);
      let logs: SystemLogs | undefined;
      await authRetry({
        request: (params) => adapter.getSystemLogs({ lines, source: "miner_sw" }, params),
        onSuccess: (res) => {
          logs = res;
          setData(logs);
        },
        onError: (err) => setError(err?.error?.message ?? "An error occurred"),
      }).finally(() => {
        setPending(false);
      });
      return logs;
    },
    [adapter, authRetry],
  );

  const response = useMemo(() => ({ fetchData, pending, error, data }), [fetchData, pending, error, data]);

  return response;
};

export { useSystemLogs };
