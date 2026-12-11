import { useCallback, useMemo } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import type { Container } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import { EntityKind, type InventoryItem } from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";
import {
  buildContainerMetadata,
  type EmbeddedViewRouteState,
  rememberEmbeddedView,
} from "@/protoFleet/components/EmbeddedDeviceWrapper/routeState";

export const embeddedDevicePath = (identifier: string) => `/miners/${encodeURIComponent(identifier)}`;

/** Fleet tank `position` is the controller tank slot that the ProtoOS module filter matches. */
export const embeddedTankPath = (identifier: string, tankSlot: number) =>
  `${embeddedDevicePath(identifier)}/modules?tank=${encodeURIComponent(String(tankSlot))}`;

export type EmbeddedViewLink = { to: string; state?: EmbeddedViewRouteState; onClick?: () => void };

/** Module-only view: controller tank and module slots, which ProtoOS route params match. */
export const embeddedModulePath = (identifier: string, tankSlot: number, moduleSlot: number) =>
  `${embeddedDevicePath(identifier)}/module/${encodeURIComponent(String(tankSlot))}/${encodeURIComponent(String(moduleSlot))}`;

/** Embedded ProtoOS link to a container page. `page` is a ProtoOS route, for example "logs". */
export const embeddedContainerLink = (
  identifier: string,
  returnTo: string,
  metadata?: EmbeddedViewRouteState["singleMinerMetadata"],
  page?: string,
): EmbeddedViewLink => {
  const state: EmbeddedViewRouteState = { kind: "container", returnTo, singleMinerMetadata: metadata };
  return {
    to: page ? `${embeddedDevicePath(identifier)}/${page}` : embeddedDevicePath(identifier),
    state,
    onClick: () => rememberEmbeddedView(identifier, state),
  };
};

/** Embedded ProtoOS link for a container, or undefined when the proxy cannot reach it. */
export const containerViewLink = (
  container: Container,
  returnTo: string,
  page?: string,
): EmbeddedViewLink | undefined =>
  container.embeddedWebViewAvailable
    ? embeddedContainerLink(container.deviceIdentifier, returnTo, buildContainerMetadata(container), page)
    : undefined;

/** A tank opens when Fleet can reach its controller and knows the controller tank slot. */
export const canOpenTankView = (item: InventoryItem) =>
  item.ref?.kind === EntityKind.TANK && !!item.deviceIdentifier && item.embeddedWebViewAvailable && item.position > 0;

/** Embedded ProtoOS link for a tank, or undefined when the tank has no embedded route. */
export const tankViewLink = (item: InventoryItem, returnTo: string): EmbeddedViewLink | undefined => {
  if (!canOpenTankView(item)) return undefined;
  const state: EmbeddedViewRouteState = {
    kind: "container",
    returnTo,
    singleMinerMetadata: { minerName: item.facilityName || undefined, site: item.siteName || undefined },
  };
  return {
    to: embeddedTankPath(item.deviceIdentifier, item.position),
    state,
    onClick: () => rememberEmbeddedView(item.deviceIdentifier, state),
  };
};

/** A module opens when Fleet can reach its controller and knows the tank and module slots. */
export const canOpenModuleView = (item: InventoryItem) =>
  item.ref?.kind === EntityKind.MODULE &&
  !!item.deviceIdentifier &&
  item.state !== "retired" &&
  item.embeddedWebViewAvailable &&
  item.tankPosition > 0 &&
  item.position > 0;

/** Embedded ProtoOS link for a module, or undefined when the module has no embedded route. */
export const moduleViewLink = (item: InventoryItem, returnTo: string): EmbeddedViewLink | undefined => {
  if (!canOpenModuleView(item)) return undefined;
  const state: EmbeddedViewRouteState = {
    kind: "module",
    returnTo,
    singleMinerMetadata: { minerName: item.facilityName || undefined, site: item.siteName || undefined },
  };
  return {
    to: embeddedModulePath(item.deviceIdentifier, item.tankPosition, item.position),
    state,
    onClick: () => rememberEmbeddedView(item.deviceIdentifier, state),
  };
};

/**
 * Opens container hardware the same way from every Fleet entry point. The
 * opener records the page of origin so close returns there, with its filters.
 */
export function useOpenEmbeddedView() {
  const navigate = useNavigate();
  const { pathname, search } = useLocation();
  const returnTo = `${pathname}${search}`;

  const follow = useCallback(
    (link: EmbeddedViewLink | undefined) => {
      if (!link) return;
      link.onClick?.();
      navigate(link.to, link.state ? { state: link.state } : undefined);
    },
    [navigate],
  );

  const openContainer = useCallback(
    (container: Container, page?: string) => follow(containerViewLink(container, returnTo, page)),
    [follow, returnTo],
  );
  const openTank = useCallback((item: InventoryItem) => follow(tankViewLink(item, returnTo)), [follow, returnTo]);
  const openModule = useCallback((item: InventoryItem) => follow(moduleViewLink(item, returnTo)), [follow, returnTo]);

  return useMemo(
    () => ({ openContainer, openTank, openModule, returnTo }),
    [openContainer, openTank, openModule, returnTo],
  );
}
