/** Keep section boundaries when filtering actions, without changing the input. */
export function filterActionsKeepingDividers<T extends { showGroupDivider?: boolean }>(
  actions: readonly T[],
  keep: (action: T) => boolean,
): T[] {
  const result: T[] = [];
  for (const action of actions) {
    if (keep(action)) {
      result.push({ ...action });
    } else if (action.showGroupDivider && result.length) {
      result[result.length - 1].showGroupDivider = true;
    }
  }
  return result;
}
