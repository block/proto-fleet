// CT1 module numbers start at the top left and increase down each column.
export const ct1TankLayout = { columns: 8, rows: 2 } as const;

export function ct1ModulePosition(slot?: number) {
  if (!slot || !Number.isInteger(slot) || slot < 1 || slot > ct1TankLayout.rows * ct1TankLayout.columns)
    return undefined;
  return { row: slot % 2 === 0 ? 2 : 1, column: Math.ceil(slot / 2) };
}
