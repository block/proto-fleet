import type { ContainerTank } from "./components/ContainerOverviewLayout";
import type { ContainerOverviewData } from "./hooks/useContainerOverview";
import { tankMetricCoverage } from "./tankMetricCoverage";
import { inventoryModuleStates, isCurrentTankModule, tankModuleReading } from "./tankModuleReading";
import { EntityKind, type EntityRef } from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";
import { pluralize } from "@/shared/utils/countLabel";
import { ct1ModulePosition, ct1TankLayout } from "@/shared/utils/ct1ModulePosition";
import { tankAttentionLabel } from "@/shared/utils/ct1ModuleState";
import {
  formatEfficiencyOrDash,
  formatHashrateOrDash,
  formatPowerKwOrDash,
  formatTempRange,
} from "@/shared/utils/telemetryFormat";

const hasRef = <T extends { ref?: EntityRef }>(item: T): item is T & { ref: EntityRef } => item.ref !== undefined;

export function buildContainerOverview(data: ContainerOverviewData, unit: "C" | "F", failed = false) {
  const { container, hashboards } = data;
  const tanks = data.tanks.filter(hasRef);
  const modules = data.modules.filter(isCurrentTankModule);
  const stale = container.stale || failed;
  const hashrate = stale || container.hashrateHs === undefined ? null : container.hashrateHs / 1e12;
  const power = stale || container.powerW === undefined ? null : container.powerW / 1000;
  const allStatesKnown =
    modules.length > 0 &&
    modules.length === tanks.reduce((total, tank) => total + Number(tank.assetCount), 0) &&
    modules.every((module) => inventoryModuleStates[module.state]);
  const kpis = [
    {
      label: "Hashrate",
      value: formatHashrateOrDash(hashrate),
      preformatted: true,
    },
    { label: "Container power", value: formatPowerKwOrDash(power), preformatted: true },
    {
      label: "Efficiency",
      value: formatEfficiencyOrDash(
        !stale && container.efficiencyJh !== undefined ? container.efficiencyJh * 1e12 : null,
      ),
      preformatted: true,
    },
    {
      label: "Modules hashing",
      value:
        !stale && allStatesKnown
          ? `${modules.filter((module) => module.state === "active").length}/${modules.length}`
          : INACTIVE_PLACEHOLDER,
      preformatted: true,
    },
  ];
  const cards: ContainerTank[] = [...tanks]
    .sort((a, b) => a.position - b.position)
    .map((tank) => {
      const children = modules
        .filter((module) =>
          module.ancestors.some((parent) => parent.kind === EntityKind.TANK && parent.id === tank.ref.id),
        )
        .sort((a, b) => a.position - b.position);

      const complete =
        children.length === Number(tank.assetCount) &&
        children.every((module) => !!inventoryModuleStates[module.state]);
      const hashingCount = children.filter((module) => module.state === "active").length;
      const moduleUnit = pluralize(tank.assetCount, "module");
      const hashingLabel = hashingCount === children.length ? `${hashingCount}` : `${hashingCount}/${children.length}`;
      let moduleSummary = `${tank.assetCount} ${moduleUnit}`;
      if (stale || !complete) {
        moduleSummary += " · readings incomplete";
      } else if (tank.assetCount !== 0n) {
        moduleSummary = `${hashingLabel} ${moduleUnit} hashing`;
      }

      const { minTemperatureC, maxTemperatureC } = tank;
      const hasTemperature = !stale && minTemperatureC !== undefined && maxTemperatureC !== undefined;
      const temperatureCoverage = hasTemperature ? tankMetricCoverage(tank, "temperature") : undefined;
      const powerCoverage = !stale && tank.powerKw !== undefined ? tankMetricCoverage(tank, "power") : undefined;
      const reportingSummary: string[] = [];
      if (temperatureCoverage && temperatureCoverage === powerCoverage) {
        reportingSummary.push(`Temperature and power: ${temperatureCoverage}`);
      } else {
        if (temperatureCoverage) reportingSummary.push(`Temperature: ${temperatureCoverage}`);
        if (powerCoverage) reportingSummary.push(`Power: ${powerCoverage}`);
      }
      const occupiedPositions = new Set<number>();
      const slots = children.map((module) => {
        const id = String(module.ref.id);
        const coordinates = occupiedPositions.has(module.position) ? undefined : ct1ModulePosition(module.position);
        if (coordinates) occupiedPositions.add(module.position);
        return {
          id,
          position: module.position > 0 ? module.position : undefined,
          label: module.name,
          ...coordinates,
          ...tankModuleReading(module, hashboards?.[id]?.data, {
            stale,
            boardDetailExpected: hashboards !== undefined,
          }),
        };
      });
      return {
        id: tank.ref.id.toString(),
        label: `Tank ${tank.position}`,
        cols: ct1TankLayout.columns,
        rows: ct1TankLayout.rows,
        on: undefined,
        modules: slots.map((slot) => slot.state),
        slots,
        reportingSummary,
        moduleSummary: [moduleSummary, tankAttentionLabel(slots)].filter(Boolean).join(" · "),
        stats: [
          hasTemperature ? formatTempRange(minTemperatureC, maxTemperatureC, unit) : INACTIVE_PLACEHOLDER,
          formatPowerKwOrDash(stale ? null : tank.powerKw),
        ],
      };
    });
  const boardResults =
    !stale && hashboards ? cards.flatMap((card) => card.slots?.map(({ id }) => hashboards[id]) ?? []) : [];
  let hashboardNotice: { role: "alert" | "status"; text: string } | undefined;
  if (boardResults.some((result) => result?.error !== undefined)) {
    hashboardNotice = {
      role: "alert",
      text: "Some hashboard readings are unavailable. Module health counts may be incomplete.",
    };
  } else if (boardResults.some((result) => !result)) {
    hashboardNotice = { role: "status", text: "Loading hashboard readings…" };
  }
  return {
    kpis,
    tanks: cards,
    stale,
    hashboardNotice,
    unlocatedHashboards: stale ? undefined : container.unlocatedHashboards,
  };
}
