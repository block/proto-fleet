import { ct1ModulePosition, ct1TankLayout } from "@/shared/utils/ct1ModulePosition";
import type { BoardTileState, FaultSeverity, ModuleTileState } from "@/shared/utils/ct1ModuleState";

/** Module health and operational states used by Fleet container views. */
export type TankModuleState = ModuleTileState | "isolated";

export interface ModuleSlot {
  id: string;
  position?: number;
  label: string;
  state: TankModuleState;
  boards?: readonly BoardTileState[];
  severity?: FaultSeverity;
  row?: number;
  column?: number;
}

const previewBoardStates: Record<TankModuleState, BoardTileState> = {
  healthy: "healthy",
  sleeping: "sleeping",
  offline: "offline",
  unknown: "unknown",
  attention: "unknown",
  isolated: "unknown",
};

export function previewModuleSlots(
  cols: number,
  rows: number,
  modules: TankModuleState[],
  label: string,
  on?: boolean,
): ModuleSlot[] {
  return Array.from({ length: cols * rows }, (_, index) => {
    const position = index + 1;
    const state = on === false ? "offline" : (modules[index] ?? "unknown");
    const boardState = previewBoardStates[state];
    const coordinates =
      cols === ct1TankLayout.columns && rows === ct1TankLayout.rows
        ? ct1ModulePosition(position)
        : { row: Math.floor(index / cols) + 1, column: (index % cols) + 1 };
    return {
      id: String(position),
      position,
      ...coordinates,
      label: `${label} module ${position}`,
      state,
      boards: [boardState, boardState, boardState],
    };
  });
}
