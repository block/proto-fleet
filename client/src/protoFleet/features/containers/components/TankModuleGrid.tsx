import type { ReactNode } from "react";
import type { ModuleActionType } from "./moduleActions";
import ModuleTile from "./ModuleTile";
import type { ModuleSlot } from "./tankModuleSlots";
export type { ModuleSlot, TankModuleState } from "./tankModuleSlots";

interface TankModuleGridProps {
  slots: ModuleSlot[];
  cols: number;
  rows: number;
  label: string;
  onSelectModule?: (id: string) => void;
  onModuleAction?: (moduleIndex: number, action: ModuleActionType) => void;
  testId?: string;
}

export default function TankModuleGrid({
  cols,
  rows,
  label,
  slots,
  onModuleAction,
  onSelectModule,
  testId = "tank-module-grid",
}: TankModuleGridProps) {
  const placed: ReactNode[] = [];
  const unplaced: ReactNode[] = [];
  slots.forEach((slot, index) => {
    const tile = (
      <ModuleTile
        boards={slot.boards}
        severity={slot.severity}
        number={slot.position ? String(slot.position).padStart(2, "0") : "—"}
        state={slot.state}
        label={slot.label}
        onView={onSelectModule ? () => onSelectModule(slot.id) : undefined}
        onAction={onModuleAction ? (action) => onModuleAction(index, action) : undefined}
      />
    );
    if (slot.column !== undefined && slot.row !== undefined) {
      placed.push(
        <div key={slot.id} style={{ gridColumn: slot.column, gridRow: slot.row }}>
          {tile}
        </div>,
      );
    } else {
      unplaced.push(
        <div key={slot.id} className="w-max min-w-14">
          {tile}
        </div>,
      );
    }
  });

  return (
    <div>
      <div
        role="group"
        aria-label={`${label} module positions`}
        data-testid={testId}
        className="grid w-full gap-1 overflow-x-auto p-0.5"
        style={{
          gridTemplateColumns: `repeat(${cols}, minmax(32px, 1fr))`,
          gridTemplateRows: placed.length ? `repeat(${rows}, minmax(104px, auto))` : undefined,
        }}
      >
        {placed}
      </div>
      {unplaced.length > 0 ? (
        <div role="group" aria-label="Modules without a known position" className="mt-3 flex flex-col gap-2 p-0.5">
          <p className="text-200 text-text-primary-70">Modules without a known position</p>
          <div className="flex flex-wrap gap-1">{unplaced}</div>
        </div>
      ) : null}
    </div>
  );
}
