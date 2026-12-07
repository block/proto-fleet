import { useLocation } from "react-router-dom";
import { useSitesContext } from "@/protoFleet/api/SitesContext";
import { unscopedScopablePath } from "@/protoFleet/routing/siteScope";
import { useHasPermission } from "@/protoFleet/store";

export function useHeaderSitePicker() {
  const { pathname } = useLocation();
  const canReadSites = useHasPermission("site:read");
  const catalog = useSitesContext();
  // Dashboard has its own selector. Keep loading and retry states on other routes.
  const visible =
    unscopedScopablePath(pathname) !== "/dashboard" &&
    canReadSites &&
    (catalog.sites === undefined || catalog.sites.length > 0 || catalog.sitesError != null);
  return { ...catalog, visible };
}
