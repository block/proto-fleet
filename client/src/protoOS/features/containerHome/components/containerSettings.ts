import { useCallback, useEffect, useState } from "react";
import type { ContainerSettings } from "@/protoOS/api/adapters/types";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import { useAuthRetry } from "@/protoOS/store/hooks/useAuthRetry";

const message = (error: unknown) =>
  error instanceof Error
    ? error.message
    : ((error as { error?: { message?: string } })?.error?.message ?? "The request did not complete.");

// Plant alarms live beside the controls; a controller can offer them without ordinary plant controls.
export const hasControlSurface = (settings: ContainerSettings) =>
  settings.supported ||
  settings.mainCircuitBreaker !== undefined ||
  settings.alarmMute === true ||
  settings.alarmReset === true ||
  settings.dryCoolerFanReversal !== undefined;

/**
 * Reads the container's plant controls once. The form re-reads after each write and hands each
 * read back through `update`, so a host that remounts the form seeds it from the latest read.
 */
export function useContainerSettings() {
  const { adapter } = useMinerHosting();
  const [loaded, setLoaded] = useState<{ settings: ContainerSettings; requestedAtMs: number }>();
  const [error, setError] = useState<string>();
  const authRetry = useAuthRetry();
  useEffect(() => {
    const controller = new AbortController();
    const requestedAtMs = Date.now();
    if (adapter?.getContainerSettings)
      void authRetry({
        signal: controller.signal,
        request: (params) => adapter.getContainerSettings!(params),
        onSuccess: (value) => {
          if (!controller.signal.aborted) setLoaded({ settings: value, requestedAtMs });
        },
        onError: (error) => {
          if (!controller.signal.aborted) setError(`Could not load settings: ${message(error)}`);
        },
      });
    return () => controller.abort();
  }, [adapter, authRetry]);
  const update = useCallback(
    (settings: ContainerSettings, requestedAtMs: number) => setLoaded({ settings, requestedAtMs }),
    [],
  );
  return { loaded, error, supported: Boolean(adapter?.getContainerSettings), update };
}
