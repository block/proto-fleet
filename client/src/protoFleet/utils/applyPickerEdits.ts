import type { ContainerCatalog } from "@/protoFleet/api/useContainerCatalog";

// Applies a picker's edits to the current identifiers. One the picker was
// offered and no longer returns is removed, and one it returns beyond those is
// added. Every other identifier is left as it is, so the other kind of device
// and a change rebased in while the picker was open both survive its save.
export function applyPickerEdits(current: string[], offered: string[], picked: string[]): string[] {
  const offeredIds = new Set(offered);
  const pickedIds = new Set(picked);
  return [
    ...new Set([
      ...current.filter((id) => pickedIds.has(id) || !offeredIds.has(id)),
      ...picked.filter((id) => !offeredIds.has(id)),
    ]),
  ];
}

// Applies a miner picker's edits. "Select none" also clears identifiers that
// its list never showed. Keep a container that the catalog has named since the
// picker opened, and an unknown device unless the list showed that it is a miner.
export function applyMinerPickerEdits(
  current: string[],
  offered: string[],
  { selectedMinerIds, listedMinerIds = [] }: { selectedMinerIds: string[]; listedMinerIds?: string[] },
  { identifiers }: ContainerCatalog,
  unknownIds: string[],
): string[] {
  const unlisted = new Set(unknownIds);
  listedMinerIds.forEach((id) => unlisted.delete(id));
  const removable = offered.filter((id) => !identifiers.has(id) && !unlisted.has(id));
  return applyPickerEdits(current, removable, selectedMinerIds);
}
