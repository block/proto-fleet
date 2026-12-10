import type { StateCreator } from "zustand";
import type { ControllerResources, ResourceState, SystemInfoData, SystemInfoState } from "../contract";
import type { MinerStore } from "../useMinerStore";

type PlantHistoryFailures = Partial<Record<"alarms" | "events", string>>;

export interface SystemInfoSlice extends SystemInfoState {
  retainedControllerResources?: ControllerResources;
  plantHistoryFailures: PlantHistoryFailures;
  setPlantHistoryFailures: (generation: number, failures: PlantHistoryFailures) => void;
  setSystemInfo: (systemInfo: SystemInfoData | undefined) => void;
  setSystemTag: (systemTag: string) => void;
  setError: (error: string | undefined) => void;
  setPending: (pending: boolean) => void;
  reset: () => void;
}

const idleResource = (): ResourceState => ({ status: "idle" });

export const createSystemInfoSlice: StateCreator<MinerStore, [["zustand/immer", never]], [], SystemInfoSlice> = (
  set,
) => ({
  resource: idleResource(),
  data: undefined,
  systemTag: undefined,
  plantHistoryFailures: {},

  setPlantHistoryFailures: (generation, failures) =>
    set((state) => {
      if (state.connectionGeneration === generation) Object.assign(state.systemInfo.plantHistoryFailures, failures);
    }),

  setSystemInfo: (systemInfo) =>
    set((state) => {
      const previous = state.systemInfo.data;
      // A successful identity read can omit resources if the firmware sampler failed.
      const sameController =
        systemInfo?.identity.deviceType === "container" &&
        systemInfo.identity.deviceId === previous?.identity.deviceId &&
        Boolean(systemInfo.identity.serialNumber?.trim()) &&
        systemInfo.identity.serialNumber === previous.identity.serialNumber;
      state.systemInfo.retainedControllerResources =
        sameController && !systemInfo.controllerResources
          ? (previous.controllerResources ?? state.systemInfo.retainedControllerResources)
          : undefined;
      state.systemInfo.data = systemInfo;
      state.systemInfo.resource = systemInfo ? { status: "ready", updatedAtMs: Date.now() } : idleResource();
    }),

  setSystemTag: (systemTag) =>
    set((state) => {
      state.systemInfo.systemTag = systemTag;
    }),

  setError: (error) =>
    set((state) => {
      if (error && state.systemInfo.data?.controllerResources) {
        state.systemInfo.retainedControllerResources = state.systemInfo.data.controllerResources;
      }
      state.systemInfo.resource = error
        ? { status: "error", error: { code: "SYSTEM_INFO", message: error, retryable: true } }
        : idleResource();
    }),

  setPending: (pending) =>
    set((state) => {
      if (pending) {
        const { resource } = state.systemInfo;
        // Preserve successful reachability during polling; setError clears it on failure.
        state.systemInfo.resource = {
          status: "loading",
          updatedAtMs: resource.updatedAtMs,
          retryingAfterFailure: resource.status === "error" || resource.retryingAfterFailure,
        };
      }
    }),

  reset: () =>
    set((state) => {
      state.systemInfo.data = undefined;
      state.systemInfo.retainedControllerResources = undefined;
      state.systemInfo.systemTag = undefined;
      state.systemInfo.plantHistoryFailures = {};
      state.systemInfo.resource = idleResource();
    }),
});
