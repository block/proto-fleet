import { useCallback, useEffect, useState } from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import { useFleetStore } from "../useFleetStore";
import { captureSession, useSessionGeneration, useUsername } from "./useAuth";
import { authClient } from "@/protoFleet/api/clients";

// Keep persisted permissions out of route guards until the server refreshes them.
export const useRefreshPermissions = (enabled: boolean) => {
  const generation = useSessionGeneration();
  const username = useUsername();
  const [attempt, setAttempt] = useState(0);
  const [result, setResult] = useState<{
    generation: number;
    username: string;
    attempt: number;
    error: boolean;
  } | null>(null);
  const retry = useCallback(() => setAttempt((value) => value + 1), []);
  // Password and username updates must not unmount an already refreshed page.
  const ready = result?.error === false;

  useEffect(
    () =>
      useFleetStore.subscribe(
        (state) => state.auth.isAuthenticated,
        (isAuthenticated) => {
          if (!isAuthenticated) setResult(null);
        },
      ),
    [],
  );

  useEffect(() => {
    if (!enabled || ready) return;
    const controller = new AbortController();
    const isCurrentSession = captureSession();
    authClient.getSessionPermissions({}, { signal: controller.signal }).then(
      (response) => {
        if (controller.signal.aborted || !isCurrentSession()) return;
        useFleetStore.getState().auth.setPermissions(response.permissions, response.sitePermissions);
        setResult({ generation, username, attempt, error: false });
      },
      (error: unknown) => {
        if (controller.signal.aborted || !isCurrentSession()) return;
        if (error instanceof ConnectError && error.code === Code.Unauthenticated) {
          useFleetStore.getState().auth.logout();
          return;
        }
        setResult({ generation, username, attempt, error: true });
      },
    );
    return () => controller.abort();
  }, [enabled, ready, generation, username, attempt]);

  const current = result?.generation === generation && result?.username === username && result?.attempt === attempt;
  return {
    loading: enabled && !ready && !current,
    error: enabled && current && result.error,
    retry,
  };
};
