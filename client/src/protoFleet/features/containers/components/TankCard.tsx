import clsx from "clsx";
import type { ModuleActionType } from "./moduleActions";
import TankModuleGrid, { type ModuleSlot, type TankModuleState } from "./TankModuleGrid";
import { previewModuleSlots } from "./tankModuleSlots";
import { InfoInverted } from "@/shared/assets/icons";
import { iconSizes } from "@/shared/assets/icons/constants";
import Switch from "@/shared/components/Switch";

interface TankCardProps {
  label: string;
  /** A tank of 16 modules renders as 8 × 2. */
  cols: number;
  rows: number;
  /** Preview states in module position order. */
  modules: TankModuleState[];
  on: boolean | undefined;
  toggleDisabled?: boolean;
  slots?: ModuleSlot[];
  onSelectModule?: (id: string) => void;
  onToggle?: (on: boolean) => void;
  onInfo?: () => void;
  /**
   * Footer readouts spread across the row, e.g.
   * ["65.5°", "12.3 kW"].
   */
  stats: string[];
  moduleSummary: string;
  reportingSummary?: string[];
  onClick?: () => void;
  /**
   * Opens an action menu for each module. Reports the module index and action.
   */
  onModuleAction?: (moduleIndex: number, action: ModuleActionType) => void;
}

/**
 * Shows the tank diagram and its readouts on the container overview.
 */
const TankCard = ({
  label,
  cols,
  rows,
  modules,
  on,
  onToggle,
  onInfo,
  stats,
  moduleSummary,
  reportingSummary,
  onClick,
  onModuleAction,
  slots,
  onSelectModule,
  toggleDisabled,
}: TankCardProps) => {
  return (
    <div
      data-testid="tank-card"
      className={clsx(
        "relative flex min-w-0 flex-col rounded-2xl bg-surface-overlay transition-opacity",
        onClick ? "hover:opacity-80" : "cursor-default",
      )}
    >
      {onClick ? (
        <button
          type="button"
          aria-label={`View ${label}`}
          className="absolute inset-0 z-10 cursor-pointer rounded-2xl border-0 bg-transparent p-0 outline-none focus-visible:ring-2 focus-visible:ring-core-primary-fill focus-visible:ring-offset-2 focus-visible:ring-offset-surface-base"
          onClick={onClick}
        />
      ) : null}
      {/* Header: label + power toggle + info */}
      <div className="relative flex items-center justify-between gap-2 px-5 pt-5">
        <span data-testid="tank-card-label" className="truncate text-300 text-emphasis-300">
          {label}
        </span>
        <div className="relative z-20 flex shrink-0 items-center gap-3">
          {onToggle ? (
            <Switch
              ariaLabel={`${label} power`}
              checked={on ?? false}
              disabled={!onToggle || toggleDisabled || on === undefined}
              setChecked={(next) => onToggle?.(typeof next === "function" ? next(on ?? false) : next)}
            />
          ) : null}
          {onInfo ? (
            <button
              type="button"
              aria-label={`${label} info`}
              onClick={onInfo}
              className="rounded-full border-0 bg-core-primary-5 p-1.5 text-text-primary-70 transition-colors hover:bg-core-primary-10"
            >
              <InfoInverted width={iconSizes.small} />
            </button>
          ) : null}
        </div>
      </div>

      <div className="px-5 pt-3 text-200 text-text-primary-70" data-testid="tank-card-module-summary">
        <p>{moduleSummary}</p>
        {reportingSummary?.map((summary) => (
          <p key={summary}>{summary}</p>
        ))}
      </div>

      <div
        className={clsx(
          "px-5 pt-6 pb-5",
          on === false && "opacity-40",
          (onModuleAction || onSelectModule) && "relative z-20",
        )}
      >
        <TankModuleGrid
          cols={cols}
          rows={rows}
          label={label}
          onModuleAction={onModuleAction}
          slots={slots ?? previewModuleSlots(cols, rows, modules, label, on)}
          onSelectModule={onSelectModule}
        />
      </div>

      {/* Footer readouts, spread across the row in equal-width cells */}
      <div
        className={clsx(
          "relative flex items-center gap-3 px-5 pb-5 text-200 text-text-primary-70",
          on === false && "opacity-40",
        )}
        data-testid="tank-card-stats"
      >
        {stats.map((stat, i) => (
          <span key={i} className="min-w-0 flex-1 text-center" title={stat}>
            <span className="block">{stat}</span>
          </span>
        ))}
      </div>
    </div>
  );
};

export default TankCard;
export type { TankCardProps };
