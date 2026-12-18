import { enableMapSet } from "immer";
import { create } from "zustand";
import { subscribeWithSelector } from "zustand/middleware";
import { devtools } from "zustand/middleware";
import { persist, PersistStorage, StorageValue } from "zustand/middleware";
import { immer } from "zustand/middleware/immer";
import type { ResourceKey, StoreWriteToken } from "./contract";
import { type AuthSlice, createAuthSlice } from "./slices/authSlice";
import { createHardwareSlice, type HardwareSlice } from "./slices/hardwareSlice";
import { createMinerStatusSlice, type MinerStatusSlice } from "./slices/minerStatusSlice";
import { createMiningTargetSlice, type MiningTargetSlice } from "./slices/miningTargetSlice";
import { createNetworkInfoSlice, type NetworkInfoSlice } from "./slices/networkInfoSlice";
import { createPoolsSlice, type PoolsSlice } from "./slices/poolsSlice";
import { createSystemInfoSlice, type SystemInfoSlice } from "./slices/systemInfoSlice";
import { createTelemetrySlice, type TelemetrySlice } from "./slices/telemetrySlice";
import { createUISlice, type UISlice } from "./slices/uiSlice";
import { isDuration } from "@/shared/components/DurationSelector";

// Enable Map/Set support for Immer
enableMapSet();

// =============================================================================
// Combined Store Interface
// =============================================================================

export interface MinerStore {
  hardware: HardwareSlice;
  telemetry: TelemetrySlice;
  ui: UISlice;
  minerStatus: MinerStatusSlice;
  pools: PoolsSlice;
  systemInfo: SystemInfoSlice;
  networkInfo: NetworkInfoSlice;
  auth: AuthSlice;
  miningTarget: MiningTargetSlice;
  /** The same Fleet container can open a new connection without changing devices. */
  minerKey?: string;
  connectionGeneration: number;
  requestSequence: number;
  lastAcceptedRequestByResource: Map<ResourceKey, number>;
  beginStoreWrite: () => StoreWriteToken;
  acceptStoreWrite: (resource: ResourceKey, token: StoreWriteToken) => boolean;

  /**
   * Clears every per-device slice so data from one miner never bleeds into
   * another in the embedded fleet view. This is the single source of truth for
   * "what is device-scoped"; UI preferences, auth tokens, and the miner's
   * onboarding/identity flags are intentionally preserved.
   */
  resetDeviceData: (minerKey?: string) => void;
}

// =============================================================================
// Custom Multi-Key Storage
// =============================================================================

// Type for the partial state that we persist
type PersistedState = {
  auth: Pick<AuthSlice, "session">;
  ui: Pick<UISlice, "duration" | "activeChartLines" | "theme" | "temperatureUnit" | "flowUnit">;
};

const createMultiKeyStorage = (): PersistStorage<PersistedState> => {
  const AUTH_KEY = "proto-os-auth";
  const UI_KEY = "proto-ui-preferences";

  return {
    getItem: (): StorageValue<PersistedState> | null => {
      // Load from both keys
      const authData = localStorage.getItem(AUTH_KEY);
      const uiData = localStorage.getItem(UI_KEY);

      let auth = null;
      if (authData) {
        try {
          auth = JSON.parse(authData);
        } catch (e) {
          console.error("Failed to parse auth data from localStorage:", e);
          auth = null;
        }
      }
      let ui = null;
      if (uiData) {
        try {
          ui = JSON.parse(uiData);
        } catch (e) {
          console.error("Failed to parse UI data from localStorage:", e);
          ui = null;
        }
      }

      if (!auth && !ui) return null;

      // Combine the data
      return {
        state: {
          ...(auth?.state || {}),
          ...(ui?.state || {}),
        },
        version: auth?.version || ui?.version || 0,
      } as StorageValue<PersistedState>;
    },

    setItem: (_, value): void => {
      const state = value.state as PersistedState;

      // Save auth tokens separately
      if (state.auth) {
        localStorage.setItem(
          AUTH_KEY,
          JSON.stringify({
            state: {
              auth: {
                session: state.auth.session,
              },
            },
            version: value.version,
          }),
        );
      }

      // Save UI preferences separately
      if (state.ui) {
        localStorage.setItem(
          UI_KEY,
          JSON.stringify({
            state: {
              ui: {
                duration: state.ui.duration,
                activeChartLines: state.ui.activeChartLines,
                theme: state.ui.theme,
                temperatureUnit: state.ui.temperatureUnit,
                flowUnit: state.ui.flowUnit,
              },
            },
            version: value.version,
          }),
        );
      }
    },

    removeItem: (): void => {
      localStorage.removeItem(AUTH_KEY);
      localStorage.removeItem(UI_KEY);
    },
  };
};

// =============================================================================
// Store Implementation
// =============================================================================

const useMinerStore = create<MinerStore>()(
  subscribeWithSelector(
    devtools(
      persist(
        immer((set, get, api) => ({
          hardware: createHardwareSlice(set, get, api),
          telemetry: createTelemetrySlice(set, get, api),
          ui: createUISlice(set, get, api),
          minerStatus: createMinerStatusSlice(set, get, api),
          pools: createPoolsSlice(set, get, api),
          systemInfo: createSystemInfoSlice(set, get, api),
          networkInfo: createNetworkInfoSlice(set, get, api),
          auth: createAuthSlice(set, get, api),
          miningTarget: createMiningTargetSlice(set, get, api),
          connectionGeneration: 0,
          requestSequence: 0,
          lastAcceptedRequestByResource: new Map(),
          beginStoreWrite: () => {
            const requestId = get().requestSequence + 1;
            set((state) => {
              state.requestSequence = requestId;
            });
            return { connectionGeneration: get().connectionGeneration, requestId };
          },
          acceptStoreWrite: (resource, token) => {
            const state = get();
            const lastAccepted = state.lastAcceptedRequestByResource.get(resource) ?? 0;
            if (token.connectionGeneration !== state.connectionGeneration || token.requestId < lastAccepted)
              return false;
            set((draft) => {
              draft.lastAcceptedRequestByResource.set(resource, token.requestId);
            });
            return true;
          },

          resetDeviceData: (minerKey) => {
            const state = get();
            set((draft) => {
              draft.minerKey = minerKey;
              draft.connectionGeneration += 1;
              draft.lastAcceptedRequestByResource.clear();
              draft.pools.configurationMode = undefined;
            });
            state.hardware.reset();
            state.telemetry.clearAllData();
            state.pools.setPoolsInfo(undefined);
            state.systemInfo.reset();
            state.networkInfo.reset();
            state.miningTarget.reset();
            // Status data only — onboarding/password/identity flags are not
            // device telemetry and must survive a miner switch.
            state.minerStatus.setErrors([]);
            state.minerStatus.setMiningStatus(undefined);
          },
        })),
        {
          name: "miner-store",
          storage: createMultiKeyStorage(),
          partialize: (state) => ({
            auth: {
              session: state.auth.session,
            },
            ui: {
              duration: state.ui.duration,
              activeChartLines: state.ui.activeChartLines,
              theme: state.ui.theme,
              temperatureUnit: state.ui.temperatureUnit,
              flowUnit: state.ui.flowUnit,
            },
          }),
          merge: (persistedState, currentState) => {
            const persisted = persistedState as any;
            const persistedDuration = persisted?.ui?.duration;

            return {
              ...currentState,
              auth: {
                ...currentState.auth,
                session:
                  persisted?.auth?.session ??
                  (persisted?.auth?.authTokens?.accessToken?.value
                    ? {
                        mode: "bearer",
                        status: "authenticated",
                        accessToken: {
                          value: persisted.auth.authTokens.accessToken.value,
                          expiresAtMs: new Date(persisted.auth.authTokens.accessToken.expiry).getTime(),
                        },
                        refreshToken: {
                          value: persisted.auth.authTokens.refreshToken.value,
                          expiresAtMs: new Date(persisted.auth.authTokens.refreshToken.expiry).getTime(),
                        },
                      }
                    : currentState.auth.session),
              },
              ui: {
                ...currentState.ui,
                duration: isDuration(persistedDuration) ? persistedDuration : currentState.ui.duration,
                activeChartLines: persisted?.ui?.activeChartLines ?? currentState.ui.activeChartLines,
                theme: persisted?.ui?.theme ?? currentState.ui.theme,
                temperatureUnit: persisted?.ui?.temperatureUnit ?? currentState.ui.temperatureUnit,
                flowUnit: persisted?.ui?.flowUnit === "L/min" ? "L/min" : "GPM",
              },
            };
          },
        },
      ),
      {
        name: "miner-store",
        serialize: {
          replacer: (_: string, value: unknown) => {
            // Handle Maps
            if (value instanceof Map) {
              return Object.fromEntries(value);
            }
            // Handle functions (don't serialize them, just show their names)
            if (typeof value === "function") {
              return `[Function: ${value.name || "anonymous"}]`;
            }
            return value;
          },
        },
      } as Parameters<typeof devtools>[1],
    ),
  ),
);

export default useMinerStore;

// =============================================================================
// Store Subscriptions
// =============================================================================

// Clear time series data when duration changes (preserve latest values)
useMinerStore.subscribe(
  (state) => state.ui.duration,
  (duration, prevDuration) => {
    if (duration !== prevDuration) {
      // Clear only time series data, preserve latest polling data
      useMinerStore.getState().telemetry.clearTimeSeriesData();
    }
  },
);
