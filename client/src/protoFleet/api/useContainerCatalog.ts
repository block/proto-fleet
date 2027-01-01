import { useMemo, useState } from "react";
import type { Container } from "./generated/containers/v1/containers_pb";
import { useContainers } from "./useContainers";
import { useHasPermission } from "@/protoFleet/store";

const NO_CONTAINERS: Container[] = [];

export interface ContainerCatalog {
  canRead: boolean;
  // Undefined until a catalog loads. Empty for a caller who cannot read containers.
  containers: Container[] | undefined;
  identifiers: ReadonlySet<string>;
  // Both describe a catalog that has not loaded yet. A later refresh sets neither.
  loading: boolean;
  failed: boolean;
}

// A target scope keeps miners and containers in one list of device
// identifiers. The catalog of readable containers tells them apart.
export function useContainerCatalog(enabled = true): ContainerCatalog {
  const canReadSites = useHasPermission("site:read");
  const canReadFleet = useHasPermission("fleet:read");
  const canReadMiners = useHasPermission("miner:read");
  // ListContainers returns a container only to callers holding all three.
  const canRead = canReadSites && canReadFleet && canReadMiners;
  const latest = useContainers([], false, enabled && canRead);
  // The last catalog that loaded. A failed refresh keeps it, so an error never
  // turns saved containers into miners for the miner picker to drop.
  const [loaded, setLoaded] = useState<Container[]>();
  if (enabled && canRead && !latest.loading && latest.error === undefined && latest.containers !== loaded) {
    setLoaded(latest.containers);
  }
  const containers = canRead ? loaded : NO_CONTAINERS;
  const failed = containers === undefined && latest.error !== undefined;
  const loading = enabled && containers === undefined && !failed;
  const identifiers = useMemo(() => new Set(containers?.map((container) => container.deviceIdentifier)), [containers]);
  return useMemo(
    () => ({ canRead, containers, identifiers, loading, failed }),
    [canRead, containers, identifiers, loading, failed],
  );
}
