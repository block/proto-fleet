import type { AsicGridSize } from "@/shared/utils/asicGrid";

export interface AsicData {
  row: number;
  col: number;
  value: number | null;
}

export interface AsicTablePreviewProps {
  asics: AsicData[];
  minSize?: AsicGridSize;
  min?: number; // Start of scale (default: 0°C)
  warningThreshold?: number; // Warning threshold (default: 65°C)
  dangerThreshold?: number; // Danger threshold (default: 82°C)
  criticalThreshold?: number; // Critical threshold (default: 90°C)

  // Color props (defaults use CSS custom properties for theme support)
  colors?: {
    normal: string; // Default: var(--color-intent-info-fill)
    warning: string; // Default: var(--color-intent-warning-fill)
    critical: string; // Default: var(--color-intent-critical-fill)
    empty: string; // Default: var(--color-surface-5)
  };

  // Fixed pixel height for each ASIC cell/row. Defaults to the compact 6px bar
  // (`h-1.5`). container modules pass 16px to reinforce the vertical layout.
  rowHeight?: number;

  className?: string;
}

export interface AsicCellProps {
  row: number;
  col: number;
  value: number | null;
  min: number;
  warningThreshold: number;
  criticalThreshold: number;
  dangerThreshold: number;
  rowHeight?: number;
  colors: {
    normal: string;
    warning: string;
    critical: string;
    empty: string;
  };
}
