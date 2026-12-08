import type { StateCreator } from "zustand";

import { type MiningTarget, type MiningTargetState, ROOT_MODULE_ID } from "../contract";
import type { MinerStore } from "../useMinerStore";

export interface MiningTargetSlice extends MiningTargetState {
  setPending: (pending: boolean) => void;
  setError: (error: string | null) => void;
  setFromResponse: (target: MiningTarget) => void;
  reset: () => void;
}

const emptyTarget = (): MiningTarget => ({
  moduleId: ROOT_MODULE_ID,
  resource: { status: "idle" },
});

export const createMiningTargetSlice: StateCreator<MinerStore, [["zustand/immer", never]], [], MiningTargetSlice> = (
  set,
) => ({
  byModule: new Map(),

  setPending: (pending) =>
    set((state) => {
      const target = state.miningTarget.byModule.get(ROOT_MODULE_ID) ?? emptyTarget();
      target.resource = pending ? { status: "loading" } : { status: "ready", updatedAtMs: Date.now() };
      state.miningTarget.byModule.set(ROOT_MODULE_ID, target);
    }),

  setError: (error) =>
    set((state) => {
      const target = state.miningTarget.byModule.get(ROOT_MODULE_ID) ?? emptyTarget();
      target.resource = error
        ? { status: "error", error: { code: "MINING_TARGET", message: error, retryable: true } }
        : { status: "ready", updatedAtMs: Date.now() };
      state.miningTarget.byModule.set(ROOT_MODULE_ID, target);
    }),

  setFromResponse: (target) =>
    set((state) => {
      state.miningTarget.byModule.set(target.moduleId, target);
    }),

  reset: () =>
    set((state) => {
      state.miningTarget.byModule.clear();
    }),
});
