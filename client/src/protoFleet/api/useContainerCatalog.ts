import { useMemo, useState } from "react";
import type { Container } from "./generated/containers/v1/containers_pb";
import { useContainers } from "./useContainers";
import { useHasPermission } from "@/protoFleet/store";
import { useFleetStore } from "@/protoFleet/store/useFleetStore";

const NO_CONTAINERS: Container[] = [];

// ListContainers returns a container only to callers holding all three at its site.
const READ_PERMISSIONS = ["site:read", "fleet:read", "miner:read"];

export interface ContainerCatalog {
  canRead: boolean;
  // Undefined until a catalog loads. Empty for a caller who cannot read containers.
  containers: Container[] | undefined;
  identifiers: ReadonlySet<string>;
  // True once the catalog has every container. Until then, or for a caller who
  // cannot read the containers at every site, a device outside it can be one.
  complete: boolean;
  // Both describe a catalog that has not loaded yet. A later refresh sets neither.
  loading: boolean;
  failed: boolean;
}

// The ids that can be a miner or a container, because an incomplete catalog does
// not have them. Only a saved id can be one of these: an id that was picked in
// the editor came from a picker that lists one kind.
export function unknownDevices(
  ids: string[],
  savedIds: string[],
  { complete, identifiers }: ContainerCatalog,
): string[] {
  if (complete) return [];
  const saved = new Set(savedIds);
  return ids.filter((id) => saved.has(id) && !identifiers.has(id));
}

// A target scope keeps miners and containers in one list of device
// identifiers. The catalog of readable containers tells them apart.
// Without `poll`, the requests stop when one catalog has loaded.
export function useContainerCatalog(enabled = true, poll = true): ContainerCatalog {
  const canReadSites = useHasPermission("site:read");
  const canReadFleet = useHasPermission("fleet:read");
  const canReadMiners = useHasPermission("miner:read");
  const canRead = canReadSites && canReadFleet && canReadMiners;
  // An assignment at a site replaces the organization permissions there.
  const sitePermissions = useFleetStore((state) => state.auth.sitePermissions);
  const canReadEverySite =
    canRead &&
    Object.values(sitePermissions).every((site) => READ_PERMISSIONS.every((key) => site.permissions.includes(key)));
  // The last catalog that loaded. A failed refresh keeps it, so an error never
  // turns saved containers into miners for the miner picker to drop.
  const [loaded, setLoaded] = useState<Container[]>();
  const active = enabled && canRead && (poll || loaded === undefined);
  const latest = useContainers([], false, active);
  if (active && !latest.loading && latest.error === undefined && latest.containers !== loaded) {
    setLoaded(latest.containers);
  }
  const containers = canRead ? loaded : NO_CONTAINERS;
  const complete = canReadEverySite && containers !== undefined;
  const failed = containers === undefined && latest.error !== undefined;
  const loading = enabled && containers === undefined && !failed;
  const identifiers = useMemo(() => new Set(containers?.map((container) => container.deviceIdentifier)), [containers]);
  return useMemo(
    () => ({ canRead, containers, identifiers, complete, loading, failed }),
    [canRead, containers, identifiers, complete, loading, failed],
  );
}
