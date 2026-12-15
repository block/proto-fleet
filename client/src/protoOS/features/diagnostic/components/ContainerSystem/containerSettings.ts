import { useCallback, useEffect, useMemo, useState } from "react";
import type { ContainerSettings } from "@/protoOS/api/adapters/types";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import type { PlantTelemetry } from "@/protoOS/store/contract";
import { useAuthRetry } from "@/protoOS/store/hooks/useAuthRetry";
import useMinerStore from "@/protoOS/store/useMinerStore";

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

export interface LoadedContainerSettings {
  settings: ContainerSettings;
  /** When the read was sent, for showing its age. */
  requestedAtMs: number;
  /** The store's request sequence number taken when the read was sent, for ordering against polls. */
  requestId: number;
}

/** The control states and settings a plant telemetry sample carries, laid over a controls read. */
const withLiveStates = (settings: ContainerSettings, plant: PlantTelemetry): ContainerSettings => ({
  ...settings,
  controls: settings.controls.map((item) => {
    const live = plant.controls?.find((control) => control.name === item.name);
    return live ? { ...item, enabled: live.stateKnown ? live.enabled : undefined } : item;
  }),
  setpoints: settings.setpoints.map((item) => {
    const live = plant.setpoints?.find((setpoint) => setpoint.name === item.name);
    return live ? { ...item, value: live.value } : item;
  }),
});

/**
 * Reads the container's plant controls once, then follows newer readings: the form re-reads after
 * each write and hands each read back through `update`, and plant telemetry polls carry the
 * control states and settings. Readings are ordered by the store's request sequence, so a slow
 * response never replaces a newer one.
 */
export function useContainerSettings() {
  const { adapter } = useMinerHosting();
  const [read, setRead] = useState<LoadedContainerSettings>();
  const [error, setError] = useState<string>();
  const authRetry = useAuthRetry();
  const update = useCallback((settings: ContainerSettings, requestedAtMs: number, requestId?: number) => {
    // A read without a sequence number is treated as the newest.
    const sequence = requestId ?? useMinerStore.getState().beginStoreWrite().requestId;
    setRead((previous) =>
      previous && previous.requestId > sequence ? previous : { settings, requestedAtMs, requestId: sequence },
    );
    setError(undefined);
  }, []);
  useEffect(() => {
    const controller = new AbortController();
    if (adapter?.getContainerSettings) {
      const { requestId } = useMinerStore.getState().beginStoreWrite();
      const requestedAtMs = Date.now();
      void authRetry({
        signal: controller.signal,
        request: (params) => adapter.getContainerSettings!(params),
        onSuccess: (value) => {
          if (!controller.signal.aborted) update(value, requestedAtMs, requestId);
        },
        onError: (error) => {
          if (!controller.signal.aborted) setError(`Could not load settings: ${message(error)}`);
        },
      });
    }
    return () => controller.abort();
  }, [adapter, authRetry, update]);
  // Another browser or the PLC can change the equipment while the page is open; the plant
  // telemetry polls carry the states, so a poll sent after the last read is laid over it.
  const plantId = useMinerStore((state) => {
    for (const [id, hardware] of state.hardware.plant) if (hardware.kind === "plant") return id;
    return undefined;
  });
  const plant = useMinerStore((state) => (plantId === undefined ? undefined : state.telemetry.plant.get(plantId)));
  const plantRequestId = useMinerStore((state) =>
    plantId === undefined ? undefined : state.telemetry.lastAppliedRequestByEntity.get(`plant:${plantId}`),
  );
  // The read's own time still dates the full settings; the poll only brings newer states.
  const loaded = useMemo(
    () =>
      read &&
      plant &&
      (plant.controls || plant.setpoints) &&
      plantRequestId !== undefined &&
      plantRequestId > read.requestId
        ? { ...read, settings: withLiveStates(read.settings, plant), requestId: plantRequestId }
        : read,
    [read, plant, plantRequestId],
  );
  return { loaded, error, supported: Boolean(adapter?.getContainerSettings), update };
}
