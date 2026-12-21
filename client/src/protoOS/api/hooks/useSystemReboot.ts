import { useCallback, useMemo, useState } from "react";
import type { CommandCallbacks } from "./useMinerCommand";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import { useAuthRetry } from "@/protoOS/store";

// Unlike other commands, reboot stays pending after the device accepts the request.
const useSystemReboot = () => {
  const { adapter } = useMinerHosting();
  const [pending, setPending] = useState<boolean>(false);
  const authRetry = useAuthRetry();

  const rebootSystem = useCallback(
    ({ onError, onSuccess }: CommandCallbacks = {}) => {
      if (!adapter) return;

      setPending(true);
      authRetry({
        request: (header) => adapter.rebootSystem(header),
        onSuccess,
        onError: (error) => {
          setPending(false);
          onError?.(error);
        },
      });
    },
    [adapter, authRetry],
  );

  return useMemo(() => ({ pending, rebootSystem }), [pending, rebootSystem]);
};

export { useSystemReboot };
