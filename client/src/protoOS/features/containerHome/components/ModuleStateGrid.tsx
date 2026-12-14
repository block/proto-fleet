import type { CSSProperties } from "react";
import clsx from "clsx";
import { type ModuleGrid, type ModuleGridCell, overviewModuleStatuses } from "../types";
import ModuleStateTile, { StateMarker } from "@/shared/components/ModuleStateTile/ModuleStateTile";
import { tankAttentionLabel, tileLabels } from "@/shared/utils/ct1ModuleState";

const tankOrder = new Map([3, 2, 1, 6, 5, 4].map((slot, index) => [slot, index]));

/** Service-side view of the six physical tanks. */
export default function ModuleStateGrid({
  grid,
  onSelectModule,
}: {
  grid: ModuleGrid;
  onSelectModule?: (id: string) => void;
}) {
  if (!grid.tanks.length) return <p className="text-300 text-text-primary-50">No tanks reported.</p>;
  const tanks = [...grid.tanks].sort((a, b) => (a.slot ?? Infinity) - (b.slot ?? Infinity));
  const rows = new Map<number, typeof tanks>();
  tanks.forEach((tank, index) => {
    const row = Math.floor((tankOrder.get(tank.slot ?? 0) ?? index) / 3);
    rows.set(row, [...(rows.get(row) ?? []), tank]);
  });
  const renderModule = (module: ModuleGridCell, position?: ModuleGridCell["position"]) => (
    <ModuleStateTile
      key={module.id}
      state={module.state}
      severity={module.attentionSeverity}
      boards={module.boards}
      number={module.label}
      name={module.name}
      onClick={onSelectModule ? () => onSelectModule(module.id) : undefined}
      style={position ? { gridRow: position.row, gridColumn: position.column } : undefined}
    />
  );
  return (
    <div className="flex flex-col gap-5">
      <div aria-label="Tank layout" className="grid gap-4">
        {[...rows].map(([row, members]) => (
          <div key={row} className="grid grid-cols-1 gap-4 desktop:grid-cols-3">
            {members.map((tank) => {
              const positioned: ModuleGridCell[] = [];
              const unpositioned: ModuleGridCell[] = [];
              const occupiedPositions = new Set<string>();
              for (const module of tank.modules) {
                const position = module.position;
                const positionKey = position && `${position.row}:${position.column}`;
                if (positionKey && !occupiedPositions.has(positionKey)) {
                  occupiedPositions.add(positionKey);
                  positioned.push(module);
                } else {
                  unpositioned.push(module);
                }
              }
              const attention = tankAttentionLabel(tank.modules);
              return (
                <section
                  key={tank.id}
                  aria-label={tank.label}
                  className="min-w-0 rounded-xl bg-surface-elevated-base p-3 shadow-100 desktop:[grid-column:var(--tank-column)] desktop:row-start-1"
                  style={
                    tank.slot && tank.slot <= 6
                      ? ({
                          "--tank-column": 3 - ((tank.slot - 1) % 3),
                        } as CSSProperties)
                      : undefined
                  }
                >
                  <div className="mb-3 flex flex-wrap items-baseline justify-between gap-x-2">
                    <h3 className="text-heading-100 text-text-primary">{tank.label}</h3>
                    {attention ? <span className="text-200 text-text-primary-70">{attention}</span> : null}
                  </div>
                  <div className="overflow-x-auto p-0.5">
                    <div
                      role="group"
                      aria-label={`${tank.label} module positions`}
                      className="grid gap-1"
                      style={{
                        gridTemplateColumns: `repeat(${tank.columns}, minmax(32px, 1fr))`,
                        gridTemplateRows: positioned.length ? `repeat(${tank.rows}, minmax(104px, auto))` : undefined,
                      }}
                    >
                      {positioned.map((module) => renderModule(module, module.position))}
                    </div>
                  </div>
                  {unpositioned.length > 0 ? (
                    <div
                      role="group"
                      aria-label="Modules without a known position"
                      className="mt-3 flex flex-col gap-2 p-0.5"
                    >
                      <p className="text-200 text-text-primary-70">Modules without a known position</p>
                      <div className="flex flex-wrap gap-1">
                        {unpositioned.map((module) => (
                          <div key={module.id} className="w-max max-w-full min-w-14 wrap-anywhere">
                            {renderModule(module)}
                          </div>
                        ))}
                      </div>
                    </div>
                  ) : null}
                </section>
              );
            })}
          </div>
        ))}
      </div>
      <ul aria-label="Modules by state" className="flex flex-wrap gap-x-5 gap-y-2 text-200 text-text-primary-50">
        {overviewModuleStatuses.map((status) => (
          <li key={status} className={clsx("flex items-center gap-2", grid.counts[status] > 0 && "text-text-primary")}>
            <StateMarker state={status} />
            {status === "attention" ? (
              <>
                <StateMarker state="attention" severity="warning" />
                Error / warning
              </>
            ) : (
              tileLabels[status]
            )}
          </li>
        ))}
      </ul>
    </div>
  );
}
