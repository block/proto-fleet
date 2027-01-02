import type { ContainerCatalog } from "@/protoFleet/api/useContainerCatalog";
import { getTargetButtonLabel } from "@/protoFleet/components/TargetSelectButton";

// A scope's explicit device ids, by kind.
export interface DeviceCounts {
  miners: number;
  containers: number;
  // All the ids, when the container catalog cannot tell some of them apart.
  unclassified: number;
}

export interface ScopeCounts extends DeviceCounts {
  allSites: boolean;
  sites: number;
  buildings: number;
  racks: number;
  groups: number;
  // Server withheld the device ids (no miner:read); the subset must still read as a subset.
  minersRedacted?: boolean;
}

// The ids that can be a miner or a container, because an incomplete catalog does not have them.
export const unknownDevices = (deviceIds: string[], { complete, identifiers }: ContainerCatalog): string[] =>
  complete ? [] : deviceIds.filter((id) => !identifiers.has(id));

// device_ids holds miners and containers; containerIds says which are which once `classified`.
export const countDevices = (
  deviceIds: string[],
  containerIds: ReadonlySet<string>,
  classified: boolean,
): DeviceCounts => {
  if (!classified) return { miners: 0, containers: 0, unclassified: deviceIds.length };
  const containers = deviceIds.filter((id) => containerIds.has(id)).length;
  return { miners: deviceIds.length - containers, containers, unclassified: 0 };
};

export const deviceLabels = ({ miners, containers, unclassified }: DeviceCounts): string[] => {
  const parts: string[] = [];
  if (miners > 0) parts.push(getTargetButtonLabel(miners, "miner"));
  if (containers > 0) parts.push(getTargetButtonLabel(containers, "container"));
  if (unclassified > 0) parts.push(getTargetButtonLabel(unclassified, "device"));
  return parts;
};

// One label per populated scope dimension ("All sites", "2 sites"); empty for org-wide.
// Single owner of the dimension list so the editor summary and rules-table column can't drift.
export const scopePartLabels = ({
  allSites,
  sites,
  buildings,
  racks,
  groups,
  minersRedacted,
  ...devices
}: ScopeCounts): string[] => {
  const parts: string[] = [];
  if (allSites) {
    parts.push("All sites");
  } else if (sites > 0) {
    parts.push(getTargetButtonLabel(sites, "site"));
  }
  if (buildings > 0) parts.push(getTargetButtonLabel(buildings, "building"));
  if (racks > 0) parts.push(getTargetButtonLabel(racks, "rack"));
  if (groups > 0) parts.push(getTargetButtonLabel(groups, "group"));
  const deviceParts = deviceLabels(devices);
  if (deviceParts.length > 0) {
    parts.push(...deviceParts);
  } else if (minersRedacted) {
    parts.push("selected devices (restricted)");
  }
  return parts;
};
