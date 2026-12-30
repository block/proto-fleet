import { useMemo } from "react";
import type { AsicCellProps, AsicTablePreviewProps } from "./types";
import { buildAsicGrid } from "@/shared/utils/asicGrid";
import { map } from "@/shared/utils/math";

// Get color and opacity for a temperature value
const AsicCell = ({
  value,
  min,
  row,
  col,
  warningThreshold,
  criticalThreshold,
  dangerThreshold,
  rowHeight,
  colors,
}: AsicCellProps) => {
  // Calculate opacity based on temperature ranges
  let opacity: number;
  if (value === null || value === undefined) {
    opacity = 1.0;
  } else if (value >= criticalThreshold) {
    opacity = 1.0;
  } else if (value >= warningThreshold) {
    opacity = map(value, warningThreshold, criticalThreshold, 0.4, 1);
  } else {
    opacity = map(value, min, warningThreshold, 0.4, 0.05);
  }

  // Round opacity to nearest 0.05
  opacity = Math.round(opacity * 20) / 20;

  // Determine color based on thresholds
  let color: string;
  if (value === null || value === undefined) {
    color = colors.empty;
  } else if (value >= dangerThreshold) {
    color = colors.critical;
  } else if (value >= warningThreshold) {
    color = colors.warning;
  } else {
    color = colors.normal;
  }

  return (
    <div
      className={`flex-1 rounded-sm ${rowHeight === undefined ? "h-1.5" : ""}`}
      style={{
        backgroundColor: color,
        opacity,
        ...(rowHeight === undefined ? {} : { height: rowHeight }),
      }}
      data-testid={`asic-${row}-${col}`}
      data-value={value}
    />
  );
};

const AsicTablePreview = ({
  asics,
  minSize,
  min = 0,
  warningThreshold = 65,
  dangerThreshold = 82,
  criticalThreshold = 90,
  colors = {
    normal: "var(--color-intent-info-fill)",
    warning: "var(--color-intent-warning-fill)",
    critical: "var(--color-intent-critical-fill)",
    empty: "var(--color-surface-5)",
  },
  rowHeight,
  className = "",
}: AsicTablePreviewProps) => {
  const grid = useMemo(() => buildAsicGrid(asics, (asic) => asic.col, minSize), [asics, minSize]);

  return (
    <div className={`flex flex-col gap-1 ${className}`}>
      {grid.map((row, rowIndex) => (
        <div key={rowIndex} className="flex gap-1">
          {row.map((asic, colIndex) => (
            <AsicCell
              key={`${rowIndex}-${colIndex}`}
              row={rowIndex}
              col={colIndex}
              value={asic?.value ?? null}
              min={min}
              warningThreshold={warningThreshold}
              criticalThreshold={criticalThreshold}
              dangerThreshold={dangerThreshold}
              rowHeight={rowHeight}
              colors={colors}
            />
          ))}
        </div>
      ))}
    </div>
  );
};

export default AsicTablePreview;
