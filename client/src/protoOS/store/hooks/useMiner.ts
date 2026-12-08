import { useMemo } from "react";
import { asAsicId, asEntityKey, ROOT_MODULE_KEY, type Topology, type ViewSelection } from "../contract";
import type { HardwareSlice } from "../slices/hardwareSlice";
import type { AsicData, FanData, HashboardData, MinerData } from "../types";
import useMinerStore from "../useMinerStore";
import { getFanId, getHashboardId } from "../utils/entityIds";
import { buildKpiChartData, type KpiChartResult, type KpiMetricName } from "./kpiChartData";
import type { AsicData as AsicTableData } from "@/shared/components/AsicTablePreview";

const homeRollupKey = (topology: Topology | undefined) =>
  topology?.kind === "container" ? asEntityKey(String(topology.containerId)) : ROOT_MODULE_KEY;

const rollupKeyForSelection = (topology: Topology | undefined, selection: ViewSelection | undefined) => {
  if (selection?.level === "container") return asEntityKey(String(selection.containerId));
  if (selection?.level === "rig") return asEntityKey(String(selection.moduleId));
  return homeRollupKey(topology);
};

const selectedMinerHardware = (hardwareState: HardwareSlice) => {
  const rigHardware = hardwareState.getMiner();
  if (rigHardware) return rigHardware;

  if (hardwareState.topology?.kind !== "container") return null;

  return {
    hashboardSerials: [...hardwareState.topology.hashboards.values()].map((board) => board.identity.value),
    controlBoardSerial: [...hardwareState.controlBoards.values()][0]?.serialNumber,
  };
};

// =============================================================================
// Miner Convenience Hooks (combining hardware + telemetry slices)
// =============================================================================

/**
 * Get combined miner data combining hardware info + telemetry
 */
export const useMiner = (selection?: ViewSelection): MinerData | null => {
  const hardwareState = useMinerStore((state) => state.hardware);
  const rollups = useMinerStore((state) => state.telemetry.rollupsByEntity);

  return useMemo(() => {
    const hardware = selectedMinerHardware(hardwareState);
    const rollup = rollups.get(rollupKeyForSelection(hardwareState.topology, selection));

    if (!hardware || !rollup) return null;

    return {
      ...hardware,
      hashrate: rollup.hashrate,
      power: rollup.power,
      efficiency: rollup.efficiency,
      temperature: rollup.temperature,
    };
  }, [hardwareState, rollups, selection]);
};

/**
 * Get combined hashboard data combining hardware info + telemetry
 */
export const useMinerHashboard = (serial: string | null): HashboardData | null => {
  const hardwareState = useMinerStore((state) => state.hardware);
  const telemetry = useMinerStore((state) =>
    serial ? state.telemetry.hashboards.get(getHashboardId(serial)) : undefined,
  );

  return useMemo(() => {
    if (!serial) return null;
    const hardware = hardwareState.getHashboard(serial);
    if (!hardware) return null;

    return {
      ...hardware,
      ...telemetry,
    };
  }, [serial, hardwareState, telemetry]);
};

/**
 * Get all combined ASICs for a specific hashboard
 */
export const useMinerHashboardAsics = (hashboardSerial: string): AsicData[] => {
  const hardware = useMinerStore((state) => state.hardware);
  const telemetryData = useMinerStore((state) => state.telemetry.asics);

  return useMemo(() => {
    const hashboard = hardware.getHashboard(hashboardSerial);
    if (!hashboard || !hashboard.asicIds) return [];

    return hashboard.asicIds.reduce<AsicData[]>((acc, asicId) => {
      const asicHardware = hardware.getAsic(asicId);
      if (!asicHardware) return acc;

      const telemetry = telemetryData.get(asAsicId(asicId));

      acc.push({
        ...asicHardware,
        ...telemetry,
      });

      return acc;
    }, []);
  }, [hashboardSerial, hardware, telemetryData]);
};

/**
 * Get combined Fan data combining hardware info + telemetry
 */
export const useMinerFan = (id: number): FanData | null => {
  const hardwareState = useMinerStore((state) => state.hardware);
  const telemetry = useMinerStore((state) => state.telemetry.fans.get(getFanId(id)));

  return useMemo(() => {
    const hardware = hardwareState.getFan(id);
    if (!hardware) return null;

    return {
      ...hardware,
      ...telemetry,
    };
  }, [hardwareState, id, telemetry]);
};

// =============================================================================
// Chart Data Hooks
// =============================================================================

/**
 * Main chart data hook that combines miner and hashboard data for a specific metric
 * Transforms telemetry store data into chart-ready format
 */
export const useChartDataForMetric = (metricName: KpiMetricName): KpiChartResult => {
  const rollups = useMinerStore((state) => state.telemetry.rollupsByEntity);
  const hashboardsTelemetry = useMinerStore((state) => state.telemetry.hashboards);
  const hardware = useMinerStore((state) => state.hardware);
  const duration = useMinerStore((state) => state.ui.duration);

  return useMemo(() => {
    return buildKpiChartData({
      duration,
      hardware,
      hashboardsTelemetry,
      metricName,
      rollups,
    });
  }, [rollups, hashboardsTelemetry, hardware, metricName, duration]);
};

// =============================================================================
// Data Transformation Hooks
// =============================================================================

/**
 * Transforms ProtoOS ASIC data to the shared AsicData format used by AsicTablePreview component.
 *
 * This hook provides a consistent way to transform the store's ASIC data structure
 * (which includes hardware and telemetry information) into the simplified format
 * expected by the shared AsicTablePreview component.
 *
 * @param asics - Array of ProtoOS ASIC data from the store
 * @returns Array of AsicData formatted for AsicTablePreview component
 *
 * @example
 * ```typescript
 * const asics = useMinerHashboardAsics(serialNumber);
 * const asicData = useAsicDataTransform(asics);
 *
 * return <AsicTablePreview asics={asicData} />;
 * ```
 */
export const useAsicDataTransform = (asics: AsicData[] | undefined | null): AsicTableData[] => {
  return useMemo((): AsicTableData[] => {
    if (!asics || asics.length === 0) return [];

    return asics
      .filter((asic) => asic.row !== undefined && asic.column !== undefined)
      .map((asic) => ({
        row: asic.row!,
        col: asic.column!,
        value: asic.temperature?.latest?.value ?? null,
      }));
  }, [asics]);
};
