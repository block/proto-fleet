import { useCallback, useState } from "react";
import type { AdapterRequestOptions, MinerAdapter } from "@/protoOS/api/adapters/types";
import type { ErrorProps } from "@/protoOS/api/apiResponseTypes";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import { useAuthRetry } from "@/protoOS/store";

export interface CommandCallbacks {
  onError?: (error: ErrorProps) => void;
  onSuccess?: () => void;
}

type CommandRequest = (adapter: MinerAdapter, params: AdapterRequestOptions) => Promise<void>;

export const useMinerCommand = () => {
  const { adapter } = useMinerHosting();
  const [pending, setPending] = useState(false);
  const authRetry = useAuthRetry();

  const run = useCallback(
    (request: CommandRequest, { onError, onSuccess }: CommandCallbacks) => {
      if (!adapter) return;

      setPending(true);
      authRetry({
        request: (params) => request(adapter, params),
        onSuccess,
        onError,
      }).finally(() => setPending(false));
    },
    [adapter, authRetry],
  );

  return { pending, run };
};
