import { useCallback, useMemo } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import { tankPath } from "./buildTankOverview";
import { modulePath } from "./moduleDetail";
import { containerDetailPath } from "./useOpenContainerView";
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

/** Link target for a container: the embedded ProtoOS shell, or the native page when the proxy cannot reach it. */
export const containerViewLink = (container: Container, returnTo: string): EmbeddedViewLink => {
  if (!container.embeddedWebViewAvailable) return { to: containerDetailPath(container) };
  const state: EmbeddedViewRouteState = {
    kind: "container",
    returnTo,
    singleMinerMetadata: buildContainerMetadata(container),
  };
  return {
    to: embeddedDevicePath(container.deviceIdentifier),
    state,
    onClick: () => rememberEmbeddedView(container.deviceIdentifier, state),
  };
};

/** Link target for a tank inventory item, or undefined when the tank has no controller route. */
export const tankViewLink = (item: InventoryItem, returnTo: string): EmbeddedViewLink | undefined => {
  if (item.ref?.kind !== EntityKind.TANK || !item.deviceIdentifier) return undefined;
  if (!item.embeddedWebViewAvailable || item.position <= 0)
    return { to: tankPath(item.deviceIdentifier, item.ref.id.toString()) };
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

/** Link target for a module inventory item, or undefined when the module has no route. */
export const moduleViewLink = (item: InventoryItem, returnTo: string): EmbeddedViewLink | undefined => {
  if (item.ref?.kind !== EntityKind.MODULE || !item.deviceIdentifier || item.state === "retired") return undefined;
  if (!item.embeddedWebViewAvailable || item.tankPosition <= 0 || item.position <= 0) {
    const native = modulePath(item);
    return native ? { to: native } : undefined;
  }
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
    (container: Container) => follow(containerViewLink(container, returnTo)),
    [follow, returnTo],
  );
  const openTank = useCallback((item: InventoryItem) => follow(tankViewLink(item, returnTo)), [follow, returnTo]);
  const openModule = useCallback((item: InventoryItem) => follow(moduleViewLink(item, returnTo)), [follow, returnTo]);

  return useMemo(
    () => ({ openContainer, openTank, openModule, returnTo }),
    [openContainer, openTank, openModule, returnTo],
  );
}
