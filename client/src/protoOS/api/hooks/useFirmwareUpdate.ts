import { useCallback, useEffect, useMemo, useState } from "react";

import type { AdapterRequestOptions } from "@/protoOS/api/adapters/types";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import { AUTH_ACTIONS, useAccessToken, usePausedAuthAction, useSetPausedAuthAction } from "@/protoOS/store";
import { captureAuthSession } from "@/protoOS/store/hooks/useAuth";
import { useAuthRetry } from "@/protoOS/store/hooks/useAuthRetry";

const useFirmwareUpdate = () => {
  const { adapter, isFleetHosted } = useMinerHosting();
  const { checkAccess, hasAccess } = useAccessToken(!isFleetHosted);
  const pausedAuthAction = usePausedAuthAction();
  const setPausedAuthAction = useSetPausedAuthAction();
  const [pendingUpdate, setPendingUpdate] = useState(false);
  const authRetry = useAuthRetry();

  // Sends a command with the authentication retry. It rejects with the
  // failure, as a direct call of the adapter does.
  const send = useCallback(
    async (command: (params: AdapterRequestOptions) => Promise<void>) => {
      // A command belongs to the session that started it. After a login or a
      // logout during the request, a 401 gets no refresh and no second request.
      const isInitiatingSession = captureAuthSession();
      let failure: { error: unknown } | undefined;
      await authRetry({
        request: command,
        shouldRetry: (error) => error?.status !== 401 || isInitiatingSession(),
        onError: (error) => {
          failure = { error };
        },
      });
      if (failure) throw failure.error;
    },
    [authRetry],
  );

  const performUpdate = useCallback(async () => {
    setPendingUpdate(true);
    try {
      if (adapter) await send((params) => adapter.startFirmwareUpdate(params));
    } finally {
      setPendingUpdate(false);
    }
  }, [adapter, send]);

  // called when you click install.
  // Fleet-hosted: the server proxy authenticates to the miner, so run the
  // update directly. Otherwise add a paused action and call check access — if
  // logged out this triggers the login modal; if logged in the pausedAuthAction
  // change triggers the useEffect below.
  const updateFirmware = useCallback(async () => {
    if (isFleetHosted) {
      await performUpdate();
      return;
    }
    setPausedAuthAction(AUTH_ACTIONS.update);
    checkAccess();
  }, [isFleetHosted, performUpdate, checkAccess, setPausedAuthAction]);

  useEffect(() => {
    if (hasAccess && pausedAuthAction === AUTH_ACTIONS.update) {
      setPausedAuthAction(null);
      // eslint-disable-next-line react-hooks/set-state-in-effect -- resume the paused firmware update once auth resolves (performUpdate toggles pending state)
      void performUpdate();
    }
  }, [hasAccess, pausedAuthAction, setPausedAuthAction, performUpdate]);

  const checkFirmwareUpdate = useCallback(async () => {
    if (adapter) await send((params) => adapter.checkForFirmwareUpdate(params));
  }, [adapter, send]);

  return useMemo(
    () => ({
      updateFirmware,
      checkFirmwareUpdate,
      pendingUpdate,
    }),
    [updateFirmware, checkFirmwareUpdate, pendingUpdate],
  );
};

export { useFirmwareUpdate };
