import { usePermissions } from "@/protoFleet/store";
import type { ActiveSite } from "@/protoFleet/store/types/activeSite";
import { useFleetStore } from "@/protoFleet/store/useFleetStore";

const canReadInventory = (keys: string[]) =>
  keys.includes("site:read") && keys.includes("fleet:read") && keys.includes("miner:read");

// ListInventory filters rows on the server. One complete grant opens All sites.
// An explicit assignment replaces the defaults, even when it grants nothing.
export function useCanReadInventory(scope: ActiveSite) {
  const defaults = usePermissions();
  const sites = useFleetStore((state) => state.auth.sitePermissions);
  if (scope.kind === "site") return canReadInventory(sites[scope.id]?.permissions ?? defaults);
  return (
    canReadInventory(defaults) ||
    (scope.kind === "all" && Object.values(sites).some((site) => canReadInventory(site.permissions)))
  );
}

export function useModulePermissions(siteId: bigint | undefined) {
  const defaults = usePermissions();
  const override = useFleetStore((state) =>
    siteId === undefined ? undefined : state.auth.sitePermissions[siteId.toString()],
  );
  const keys = override?.permissions ?? defaults;
  return {
    canRename: canReadInventory(keys) && keys.includes("miner:rename"),
    // Skip the options request when a site assignment rules out both actions.
    // Otherwise the server checks the full selection and current readiness.
    checkMiningOptions: !override || keys.includes("miner:start_mining") || keys.includes("miner:stop_mining"),
  };
}
