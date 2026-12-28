import type { InventoryItem } from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";
import { usePermissions } from "@/protoFleet/store";
import type { ActiveSite } from "@/protoFleet/store/types/activeSite";
import { useFleetStore } from "@/protoFleet/store/useFleetStore";

const canReadInventory = (keys: string[]) =>
  keys.includes("site:read") && keys.includes("fleet:read") && keys.includes("miner:read");

// ListInventory filters rows on the server. One complete grant opens All sites.
// An explicit assignment replaces the defaults, even when it grants nothing.
export function useInventoryPermissions(scope: ActiveSite) {
  const defaults = usePermissions();
  const sites = useFleetStore((state) => state.auth.sitePermissions);
  const override = scope.kind === "site" ? sites[scope.id] : undefined;
  const canReadAny =
    canReadInventory(defaults) || Object.values(sites).some((site) => canReadInventory(site.permissions));
  const here = override?.permissions ?? defaults;
  const canReadHere = scope.kind === "all" ? canReadAny : canReadInventory(here);
  // A restrictive assignment must never fall back to organization-only snapshots.
  return { canReadAny, canReadHere, canReadSite: here.includes("site:read"), siteDenied: !!override && !canReadHere };
}

export function useModulePermissions(items: InventoryItem[]) {
  const defaults = usePermissions();
  const sites = useFleetStore((state) => state.auth.sitePermissions);
  const assignments = items.map(({ siteId }) =>
    siteId === undefined ? undefined : sites[siteId.toString()]?.permissions,
  );
  const keys = assignments[0] ?? defaults;
  const allHave = (permission: string) => assignments.every((site) => (site ?? defaults).includes(permission));
  return {
    canRename: items.length === 1 && canReadInventory(keys) && keys.includes("miner:rename"),
    canStartGroup: allHave("miner:start_mining"),
    canStopGroup: allHave("miner:stop_mining"),
    // The server checks readiness and the complete selection. Skip requests
    // when a site assignment rules out both operations.
    checkMiningOptions: assignments.every(
      (site) => !site || site.includes("miner:start_mining") || site.includes("miner:stop_mining"),
    ),
  };
}
