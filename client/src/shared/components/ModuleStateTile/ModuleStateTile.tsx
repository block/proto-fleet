import type { CSSProperties } from "react";
import clsx from "clsx";
import styles from "./ModuleStateTile.module.css";
import StatusCircle from "@/shared/components/StatusCircle";
import {
  type BoardTileState,
  type FaultSeverity,
  moduleHasNoMappedBoards,
  type ModuleTileState,
  tileLabels,
} from "@/shared/utils/ct1ModuleState";

const boardLabels = { ...tileLabels, attention: "Fault", empty: "No board mapped", warning: "Warning" };
const severityLabels = { warning: "Warning", critical: "Fault" };

export const StateMarker = ({ state, severity }: { state: ModuleTileState; severity?: FaultSeverity }) => {
  if (state === "healthy")
    return <span aria-hidden="true" className="size-2.5 border border-border-10 bg-surface-10 dark:bg-surface-20" />;
  if (state === "unknown")
    return (
      <span aria-hidden="true" className="font-mono text-text-primary-50">
        ?
      </span>
    );
  if (state === "attention")
    return (
      <span
        aria-hidden="true"
        className={clsx(
          "size-2.5 shrink-0 [clip-path:polygon(50%_0,100%_100%,0_100%)]",
          severity === "warning" ? "bg-intent-warning-fill" : "bg-intent-critical-fill",
        )}
      />
    );
  return (
    <span aria-hidden="true" className="contents">
      <StatusCircle status={state === "sleeping" ? "sleeping" : "warning"} variant="simple" width="w-2" removeMargin />
    </span>
  );
};

export default function ModuleStateTile({
  state,
  boards,
  severity,
  number,
  name,
  onClick,
  menuOpen,
  viewAction,
  style,
}: {
  state: ModuleTileState;
  boards: readonly BoardTileState[];
  severity?: FaultSeverity;
  number: string;
  name: string;
  onClick?: () => void;
  menuOpen?: boolean;
  viewAction?: boolean;
  style?: CSSProperties;
}) {
  const empty = moduleHasNoMappedBoards(boards);
  const showState = state === "attention" || (!empty && state !== "healthy");
  let status = tileLabels[state];
  if (empty) status = state === "attention" ? `${status}, No boards mapped` : "No boards mapped";
  const boardSummary = boards.map((board, index) => `Hashboard ${index + 1}: ${boardLabels[board]}`).join(" · ");
  const severityLabel = severity ? severityLabels[severity] : undefined;
  const hasMenu = menuOpen !== undefined;
  const viewLabel = viewAction ? ". View module" : "";
  const accessibleName = hasMenu ? `${name} actions` : `${name}, ${status}${viewLabel}`;
  const description = [hasMenu ? status : undefined, severityLabel, boardSummary].filter(Boolean).join(". ");
  const Element = onClick ? "button" : "div";
  return (
    <Element
      type={onClick ? "button" : undefined}
      role={onClick ? undefined : "img"}
      onClick={onClick}
      aria-haspopup={hasMenu ? "menu" : undefined}
      aria-expanded={menuOpen}
      aria-label={accessibleName}
      aria-description={description}
      title={[name, status, severityLabel, boardSummary].filter(Boolean).join(" · ")}
      data-testid="tank-module"
      data-module-state={state}
      style={style}
      className={clsx(
        "flex h-full min-h-[104px] w-full min-w-0 flex-col items-center justify-center gap-2 rounded-lg border bg-surface-overlay px-0.5 py-2",
        styles.module,
        onClick && "cursor-pointer hover:bg-surface-5 focus-visible:outline-2 focus-visible:outline-core-accent-fill",
      )}
    >
      <span className="flex h-16 w-6" aria-hidden="true">
        {boards.map((state, index) => (
          <span
            key={index}
            data-board-state={state}
            className={clsx(
              "flex h-full min-w-0 flex-1 items-center justify-center",
              state !== "empty" && ["border", styles.board],
              state === "healthy" && styles.hashing,
              (state === "offline" || state === "unknown" || state === "sleeping") && styles.inactive,
              state === "attention" && "bg-intent-critical-80",
              state === "warning" && "bg-intent-warning-80",
            )}
          >
            {state === "offline" ? <span className="size-1 shrink-0 rounded-full bg-intent-warning-fill" /> : null}
            {state === "unknown" ? <span className="font-mono text-[10px] text-text-primary-70">?</span> : null}
          </span>
        ))}
      </span>
      <span className="flex items-center justify-center gap-0.5 font-mono text-300 leading-5 font-semibold text-text-primary">
        {showState ? (
          <span data-testid="module-state-marker" data-tank-status={state} className="flex items-center">
            <StateMarker state={state} severity={severity} />
          </span>
        ) : null}
        {number}
      </span>
    </Element>
  );
}
