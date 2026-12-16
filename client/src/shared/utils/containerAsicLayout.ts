/** Each stack occupies two display rows. Stack F is at the top. */
export const CONTAINER_HASHBOARD_ROW_LETTERS = ["F", "E", "D", "C", "B", "A"] as const;
export const CONTAINER_HASHBOARD_ROWS = CONTAINER_HASHBOARD_ROW_LETTERS.length * 2;
export const CONTAINER_HASHBOARD_COLUMNS = 26;
export const CONTAINER_HASHBOARD_SIZE = { rows: CONTAINER_HASHBOARD_ROWS, columns: CONTAINER_HASHBOARD_COLUMNS };

/**
 * Limit the grid size if a controller sends a bad coordinate.
 * Other board layouts can have more than 12 rows.
 */
export const CONTAINER_HASHBOARD_MAX_ROWS = 64;

/** A controller-reported ASIC position on its hashboard. */
export type AsicLayoutPosition = {
  stackId?: number;
  stackIndex?: number;
  x?: number;
  y?: number;
};

type AsicPlacement = (position?: AsicLayoutPosition) => { row?: number; column?: number };

const inGrid = (value: number | undefined, size: number): value is number =>
  value !== undefined && Number.isInteger(value) && value >= 0 && value < size;

// A controller can send all ASICs in one long row before wrapping.
const validPosition = (
  position: AsicLayoutPosition | undefined,
  columns: number,
): position is AsicLayoutPosition & { x: number; y: number } =>
  inGrid(position?.y, CONTAINER_HASHBOARD_MAX_ROWS) && inGrid(position?.x, columns * CONTAINER_HASHBOARD_MAX_ROWS);

// Sparse Fleet frames may contain just one chip. Each CU1 stack runs down
// the right column and back up the left column in controller coordinates.
const matchesCu1Stack = ({ stackId, stackIndex, x, y }: AsicLayoutPosition, columns: number) => {
  if (!inGrid(stackId, CONTAINER_HASHBOARD_ROW_LETTERS.length) || !inGrid(stackIndex, 2 * columns)) return false;
  return stackIndex < columns
    ? x === 2 * stackId + 1 && y === stackIndex
    : x === 2 * stackId && y === 2 * columns - 1 - stackIndex;
};

/**
 * Map controller positions to display cells. Keep ASIC and stack IDs unchanged.
 * Missing or invalid positions have no cell.
 */
export const containerAsicPlacement = (
  entries: AsicLayoutPosition[],
  asicsPerStack: number | undefined,
  columns = CONTAINER_HASHBOARD_COLUMNS,
): AsicPlacement => {
  let width = 0;
  let height = 0;
  let stackCoordinates = true;
  let cu1Coordinates = asicsPerStack === 2 * columns;
  for (const entry of entries) {
    if (!validPosition(entry, columns)) continue;
    const { x, y } = entry;
    width = Math.max(width, x + 1);
    height = Math.max(height, y + 1);
    stackCoordinates &&= x === entry.stackIndex && y === entry.stackId;
    cu1Coordinates &&= matchesCu1Stack(entry, columns);
  }

  // CU1 firmware reports 12 columns by 26 rows. Rotate counterclockwise so
  // the right edge becomes F1..F26, even when a stack is missing.
  const partialBoard = width < CONTAINER_HASHBOARD_ROWS && asicsPerStack === 2 * columns;
  const portrait = height === columns && (width === CONTAINER_HASHBOARD_ROWS || partialBoard);
  if (portrait || (width > 0 && cu1Coordinates)) {
    return (position) => {
      const { x, y } = position ?? {};
      if (!inGrid(x, CONTAINER_HASHBOARD_ROWS) || !inGrid(y, columns)) return {};
      return { row: CONTAINER_HASHBOARD_ROWS - 1 - x, column: y };
    };
  }

  // Some controllers report each stack as one long row. Wrap it at the board width.
  const rowsPerStack = Math.max(Math.ceil((asicsPerStack || columns) / columns), Math.ceil(width / columns));
  const wrap = width > columns || (rowsPerStack > 1 && width > 0 && stackCoordinates);
  return (position) => {
    if (!validPosition(position, columns)) return {};
    const { x, y } = position;
    const row = wrap ? y * rowsPerStack + Math.floor(x / columns) : y;
    const column = wrap ? x % columns : x;
    return inGrid(row, CONTAINER_HASHBOARD_MAX_ROWS) && inGrid(column, columns) ? { row, column } : {};
  };
};
