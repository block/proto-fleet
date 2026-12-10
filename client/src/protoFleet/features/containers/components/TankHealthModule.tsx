import clsx from "clsx";

import TankModuleGrid, { type ModuleSlot, type TankModuleState } from "./TankModuleGrid";
import { previewModuleSlots } from "./tankModuleSlots";
import type { ModuleActionType } from "@/protoFleet/features/containers/components/moduleActions";
import {
  type StatusBreakdownItem,
  StatusBreakdownPanel,
} from "@/protoFleet/features/dashboard/components/StatusBreakdownPanel";
import { StateMarker } from "@/shared/components/ModuleStateTile/ModuleStateTile";
import { countLabel } from "@/shared/utils/countLabel";
import { moduleHasNoMappedBoards, type ModuleTileState, tileLabels } from "@/shared/utils/ct1ModuleState";

interface TankHealthModuleProps {
  /** A tank of 16 modules renders as 8 × 2. */
  cols: number;
  rows: number;
  /** Preview states in module position order. */
  modules: TankModuleState[];
  /** Tank PDU state; when false every populated module reads offline. */
  on: boolean | undefined;
  slots?: ModuleSlot[];
  onSelectModule?: (id: string) => void;
  /** Human label for the tank, used to build per-module accessible labels. */
  label: string;
  /**
   * Opens an action menu for each module. Reports the module index and action.
   */
  onModuleAction?: (moduleIndex: number, action: ModuleActionType) => void;
}

/** Shows the tank diagram and counts by module state. */
const TankHealthModule = ({
  cols,
  rows,
  modules,
  on,
  label,
  onModuleAction,
  slots,
  onSelectModule,
}: TankHealthModuleProps) => {
  const entries = slots ?? previewModuleSlots(cols, rows, modules, label, on);
  const countedEntries = entries.filter(({ state, boards }) => {
    return state === "attention" || state === "isolated" || !moduleHasNoMappedBoards(boards);
  });
  const presentations: { key: ModuleTileState; color: string }[] = [
    { key: "healthy", color: "--color-text-primary" },
    { key: "attention", color: "--color-intent-critical-fill" },
    { key: "offline", color: "--color-intent-warning-fill" },
    { key: "sleeping", color: "--color-intent-info-fill" },
  ];
  const breakdownItems: StatusBreakdownItem[] = presentations
    .map(({ key, color }) => {
      const count = countedEntries.filter(
        (entry) => entry.state === key || (key === "attention" && entry.state === "isolated"),
      ).length;
      return {
        key,
        color,
        label: tileLabels[key],
        count,
        icon: (
          <span className="flex items-center gap-1">
            <StateMarker state={key} />
            {key === "attention" ? <StateMarker state={key} severity="warning" /> : null}
          </span>
        ),
        percentageLabel: countLabel(count, "module"),
      };
    })
    .filter((item) => slots || item.count > 0 || ["healthy", "attention", "offline"].includes(item.key));
  const unknownCount = countedEntries.filter((entry) => entry.state === "unknown").length;

  return (
    <div
      className="flex w-full flex-col overflow-hidden rounded-xl bg-surface-overlay laptop:flex-row"
      data-testid="tank-health-module"
    >
      <div className="w-full min-w-0 p-6 laptop:w-3/5 laptop:p-10">
        {entries.length === 0 ? (
          <p>No modules reported.</p>
        ) : (
          <div className={clsx(on === false && "opacity-40")}>
            <TankModuleGrid
              testId="tank-health-grid"
              slots={entries}
              rows={rows}
              cols={cols}
              label={label}
              onSelectModule={onSelectModule}
              onModuleAction={on ? onModuleAction : undefined}
            />
          </div>
        )}
      </div>

      <div className="flex w-full flex-col laptop:w-2/5">
        <StatusBreakdownPanel
          items={breakdownItems}
          className={clsx("flex-1", unknownCount > 0 && "pb-3 laptop:pb-3")}
        />
        {unknownCount > 0 ? (
          <p className="flex items-center gap-2 px-6 pb-6 text-200 text-text-primary-70 laptop:px-10 laptop:pb-10">
            <StateMarker state="unknown" />
            {countLabel(unknownCount, "module")} unknown
          </p>
        ) : null}
      </div>
    </div>
  );
};

export default TankHealthModule;
export type { TankHealthModuleProps };
