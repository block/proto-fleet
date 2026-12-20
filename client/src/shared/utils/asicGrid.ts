export type AsicGridSize = { rows: number; columns: number };

/** Keep gaps between readings and at the edges of partially populated boards. */
export function buildAsicGrid<T extends { row?: number }>(
  asics: T[],
  columnOf: (asic: T) => number | undefined,
  minSize?: AsicGridSize,
): (T | null)[][] {
  const cells: T[][] = [];
  let width = minSize?.columns ?? 0;
  for (const asic of asics) {
    const { row } = asic;
    const column = columnOf(asic);
    if (row === undefined || column === undefined || row < 0 || column < 0) continue;
    if (!Number.isInteger(row) || !Number.isInteger(column)) continue;
    cells[row] ??= [];
    cells[row][column] = asic;
    width = Math.max(width, column + 1);
  }
  if (!cells.length) return [];

  const height = Math.max(cells.length, minSize?.rows ?? 0);
  return Array.from({ length: height }, (_, row) =>
    Array.from({ length: width }, (_, column) => cells[row]?.[column] ?? null),
  );
}
