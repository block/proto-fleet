import { ModuleIssues } from "./ModuleIssues";
import { ModuleStatus } from "./ModuleStatus";
import { type TankMetric, tankMetricCoverage } from "./tankMetricCoverage";
import { EntityKind, type InventoryItem } from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";
import { HealthBar } from "@/protoFleet/components/HealthBar";
import { BoardPoolConfigurationCell } from "@/protoFleet/features/poolConfigurations/BoardPoolConfigurationCell";
import { PoolRecoveryStatus } from "@/protoFleet/features/poolConfigurations/PoolRecoveryStatus";
import { useTemperatureUnit } from "@/protoFleet/store";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";
import { getDisplayValue } from "@/shared/utils/stringUtils";
import {
  convertCtoF,
  formatEfficiencyOrDash,
  formatHashrateOrDash,
  formatPowerKwOrDash,
  formatPowerMwOrDash,
  formatTempRange,
} from "@/shared/utils/telemetryFormat";

// Shared read-only cells for tanks and modules. A controller's network address,
// and firmware are not module attributes. Worker names summarize the hashboards.
export function InventoryCell({
  item,
  column,
  showCoverage = true,
}: {
  item: InventoryItem;
  column: string;
  /** Cards can present metric coverage together above their health bar. */
  showCoverage?: boolean;
}) {
  const unit = useTemperatureUnit();
  const stats = item.listStats;
  const metricValue = (metric: TankMetric, value: string) => {
    const coverage = !showCoverage || value === INACTIVE_PLACEHOLDER ? undefined : tankMetricCoverage(item, metric);
    return (
      <span>
        <span className="block">{value}</span>
        {coverage ? <span className="text-100 block text-text-primary-70">{coverage}</span> : null}
      </span>
    );
  };
  switch (column) {
    case "poolConfiguration":
      return item.ref?.kind === EntityKind.MODULE ? (
        <BoardPoolConfigurationCell moduleId={item.ref.id} />
      ) : (
        <span>{INACTIVE_PLACEHOLDER}</span>
      );
    case "name": {
      const modulePosition =
        item.ref?.kind === EntityKind.MODULE && item.tankPosition > 0 && item.position > 0
          ? `T${item.tankPosition} M${item.position}`
          : undefined;
      // A custom module name stays with the module when it moves, so text such
      // as "T1 M2" at its end can be different from the current position.
      const customNamePosition = item.name.endsWith(` ${modulePosition}`) ? undefined : modulePosition;
      // Generated tank and module names end with their position. Only the
      // container part truncates, so a long container name cannot hide it.
      const [, containerName, position] =
        !customNamePosition && (item.ref?.kind === EntityKind.TANK || item.ref?.kind === EntityKind.MODULE)
          ? (/^(.*\S) (T\d+(?: M\d+)?)$/.exec(item.name) ?? [])
          : [];
      return position ? (
        // A flex container does not render the space, so the gap replaces it.
        // The space keeps the text and the accessible name the same as before.
        <span className="flex min-w-0 gap-1 text-emphasis-300" title={item.name}>
          <span className="truncate">{containerName}</span> <span className="shrink-0">{position}</span>
        </span>
      ) : customNamePosition ? (
        <span className="flex min-w-0 gap-1 text-emphasis-300" title={`${item.name} (${customNamePosition})`}>
          <span className="truncate">{item.name}</span>{" "}
          <span className="shrink-0 text-300 text-text-primary-70">{customNamePosition}</span>
        </span>
      ) : (
        <span className="block truncate text-emphasis-300" title={item.name}>
          {item.name}
        </span>
      );
    }
    case "workerName":
      return (
        <span>
          {item.ref?.kind === EntityKind.MODULE ? item.workerNameSummary || INACTIVE_PLACEHOLDER : INACTIVE_PLACEHOLDER}
        </span>
      );
    case "site":
      return <span>{item.siteName || INACTIVE_PLACEHOLDER}</span>;
    case "rack":
      return <span>{item.groupName || INACTIVE_PLACEHOLDER}</span>;
    case "building":
      return <span>{item.facilityName || INACTIVE_PLACEHOLDER}</span>;
    case "miners":
      return <span>{item.assetCount.toString()}</span>;
    case "hashrate":
      return metricValue("hashrate", formatHashrateOrDash(item.hashrateThs ?? null));
    case "power":
    case "powerUsage":
      return metricValue(
        "power",
        item.ref?.kind === EntityKind.CONTAINER
          ? formatPowerMwOrDash(item.powerKw ?? null)
          : formatPowerKwOrDash(item.powerKw),
      );
    case "efficiency":
      return metricValue("efficiency", formatEfficiencyOrDash(item.efficiencyJth ?? null));
    case "temperature":
      if (item.ref?.kind === EntityKind.MODULE) {
        // The inventory API puts the single stored module mean in both bounds.
        // Render it like a miner temperature, not a range of board readings.
        const mean = item.minTemperatureC;
        return metricValue(
          "temperature",
          mean === undefined
            ? INACTIVE_PLACEHOLDER
            : `${getDisplayValue(unit === "F" ? convertCtoF(mean) : mean)} °${unit}`,
        );
      }
      return metricValue(
        "temperature",
        item.minTemperatureC === undefined || item.maxTemperatureC === undefined
          ? INACTIVE_PLACEHOLDER
          : formatTempRange(item.minTemperatureC, item.maxTemperatureC, unit),
      );
    case "issues":
      return item.ref?.kind === EntityKind.MODULE ? <ModuleIssues item={item} /> : <span>{INACTIVE_PLACEHOLDER}</span>;
    case "status":
      return (
        <PoolRecoveryStatus moduleId={item.ref?.kind === EntityKind.MODULE ? item.ref.id : undefined}>
          <ModuleStatus state={item.state} />
        </PoolRecoveryStatus>
      );
    case "health":
      return stats ? (
        <HealthBar
          healthy={stats.hashingCount}
          needsAttention={stats.brokenCount}
          offline={stats.offlineCount}
          sleeping={stats.sleepingCount}
        />
      ) : (
        <span>{INACTIVE_PLACEHOLDER}</span>
      );
    default:
      return <span>{INACTIVE_PLACEHOLDER}</span>;
  }
}
