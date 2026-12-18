import type { AsicData } from "@/protoOS/store";
import type { AsicGridSize } from "@/shared/utils/asicGrid";

/**
 * Which hashboard rail temperature a rail end displays. Airflow direction
 * decides where each reading physically surfaces, so the descriptor names the
 * reading and the consumer resolves the value.
 */
export type RailReading = "inlet" | "outlet";

/** One end (left or right) of a rail running alongside the ASIC grid. */
export interface RailEnd {
  /** Physical edge name shown to the user, e.g. "Front", "Rear", "Top". */
  label: string;
  reading: RailReading;
}

/** A rail framing the ASIC grid, with an end at each side. */
export interface Rail {
  left: RailEnd;
  right: RailEnd;
}

/**
 * The hashboard rendering settings that vary by module model.
 *
 * `layouts.ts` maps each module model to a descriptor, and components read the
 * applicable one through `useHashboardLayout()`.
 */
export interface HashboardLayout {
  /**
   * Label for an ASIC in the grid, e.g. "F1" (serpentine) or "A3" (index).
   * Returns "" when the ASIC lacks the position/index data the label needs.
   */
  labelCell: (asic: AsicData, totalAsicCount: number) => string;

  /**
   * Label for an ASIC in its detail popover. Deliberately separate from
   * `labelCell`: the rig grid labels by ASIC index while the rig popover labels
   * by grid position, and those disagree. Container modules use the same
   * position-based label for both.
   */
  labelDetail: (asic: AsicData) => string;

  /** Rails framing the grid. `bottom` is omitted when airflow is horizontal. */
  rails: {
    top: Rail;
    bottom?: Rail;
  };

  /** Class names for the ASIC grid on the hashboard detail screen. */
  grid: {
    /** Keep empty positions on boards with a fixed physical layout. */
    minSize?: AsicGridSize;
    /** Wraps all rows. */
    frame: string;
    /** Applied to each row, alongside a base `flex`. */
    row: string;
    rowClass: (row: number) => string;
    /** Minimum width of the scrollable grid area. */
    minWidth: string;
  };

  /** Class names for a single ASIC cell. */
  cell: {
    /** Outermost wrapper, which sizes the cell within its row. */
    frame: string;
    /** Applied to each nested element between the frame and the label. */
    fill: string;
    /** Innermost content column, which sets vertical padding. */
    content: string;
  };

  /** Presentation of the hashboard summary card in the diagnostics list. */
  card: {
    title: (slot: number | undefined) => string;
    showEfficiency: boolean;
    /** Shows the slot-position indicator for `totalSlots` slots on the summary card. */
    showSlotIndicator: boolean;
    totalSlots: number;
    /** Pixel height per ASIC row in the preview heatmap; undefined = default. */
    previewRowHeight?: number;
  };

  headerIcon: "back" | "dismiss";
  detailStats: {
    metric: "maximumAsicTemperature" | "averageAsicTemperature" | "power" | "efficiency" | "hashrate";
    label: string;
  }[];
  fitBoardToScreen: boolean;
  detailStatsGrid: string;

  /** Title size for the hashboard detail screen header. */
  headerTitleSize: string;
}
