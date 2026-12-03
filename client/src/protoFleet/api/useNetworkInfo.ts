import { useCallback, useEffect, useMemo, useState } from "react";
import { networkInfoClient } from "@/protoFleet/api/clients";
import { NetworkInfo, UpdateNetworkNicknameRequest } from "@/protoFleet/api/generated/networkinfo/v1/networkinfo_pb";
import { useRpcErrorReporter } from "@/protoFleet/api/useRpcErrorReporter";

interface UpdateNetworkInfoProps {
  networkUpdateRequest: UpdateNetworkNicknameRequest;
  onSuccess: () => void;
  onError?: (error: string) => void;
}

const useNetworkInfo = () => {
  const reportRpcError = useRpcErrorReporter();

  const [data, setData] = useState<NetworkInfo>();
  const [error, setError] = useState<string>();
  const [pending, setPending] = useState<boolean>(false);

  const fetchData = useCallback(() => {
    setPending(true);

    networkInfoClient
      .getNetworkInfo({})
      .then((res) => {
        setData(res?.networkInfo);
      })
      .catch((err) => {
        reportRpcError(err, { onError: (message) => setError(message) });
      })
      .finally(() => {
        setPending(false);
      });
  }, [reportRpcError]);

  useEffect(() => {
    // eslint-disable-next-line react-hooks/set-state-in-effect -- initial fetch on mount; setState inside async fetch is the external-sync pattern
    fetchData();
  }, [fetchData]);

  const updateNetworkInfo = useCallback(
    async ({ networkUpdateRequest, onSuccess, onError }: UpdateNetworkInfoProps) => {
      setPending(true);
      await networkInfoClient
        .updateNetworkNickname(networkUpdateRequest)
        .then(() => {
          onSuccess();
        })
        .catch((err) => {
          reportRpcError(err, { onError });
        })
        .finally(() => {
          setPending(false);
        });
    },
    [reportRpcError],
  );

  return useMemo(
    () => ({ fetchData, pending, error, data, updateNetworkInfo }),
    [fetchData, pending, error, data, updateNetworkInfo],
  );
};

export { useNetworkInfo };
