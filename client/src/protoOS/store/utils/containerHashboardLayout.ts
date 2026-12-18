import {
  CONTAINER_HASHBOARD_COLUMNS,
  CONTAINER_HASHBOARD_ROW_LETTERS,
  CONTAINER_HASHBOARD_ROWS,
} from "@/shared/utils/containerAsicLayout";

export { CONTAINER_HASHBOARD_COLUMNS, CONTAINER_HASHBOARD_ROW_LETTERS, CONTAINER_HASHBOARD_ROWS };

/**
 * Label an ASIC by its display position. Each stack starts at 1 and reverses
 * direction on its second row. For example, the first two rows read F1 to F26
 * and F52 to F27 from left to right. Return "" outside the grid.
 */
export const getContainerAsicLabel = (row: number, col: number, columns = CONTAINER_HASHBOARD_COLUMNS): string => {
  if (
    !Number.isInteger(row) ||
    !Number.isInteger(col) ||
    row < 0 ||
    row >= CONTAINER_HASHBOARD_ROWS ||
    col < 0 ||
    col >= columns
  ) {
    return "";
  }

  const letter = CONTAINER_HASHBOARD_ROW_LETTERS[Math.floor(row / 2)];
  const isBottomSubRow = row % 2 === 1;

  const position = isBottomSubRow ? 2 * columns - col : col + 1;

  return `${letter}${position}`;
};
