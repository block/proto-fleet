// CT1 tank positions are numbered up each column from the service side.
export const ct1TankLayout = { columns: 8, rows: 2 } as const;

export function ct1ModulePosition(slot?: number) {
  if (!slot || !Number.isInteger(slot) || slot < 1 || slot > ct1TankLayout.rows * ct1TankLayout.columns)
    return undefined;
  return { row: slot % 2 === 0 ? 1 : 2, column: Math.ceil(slot / 2) };
}
