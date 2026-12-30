import {
  asComponentId,
  asHashboardId,
  asModuleId,
  type ComponentId,
  type HashboardId,
  type ModuleId,
  ROOT_MODULE_ID,
  type TankId,
} from "../contract";

import { isMacAddress } from "@/protoOS/utils/macAddress";

export const getHashboardId = (identity: string): HashboardId => {
  if (identity.startsWith("serial:") || identity.startsWith("mac:")) return asHashboardId(identity);
  return asHashboardId(isMacAddress(identity) ? `mac:${identity}` : `serial:${identity}`);
};

export const getModuleIdAt = (tankId: TankId, slot: number) => asModuleId(`${tankId}:module:${slot}`);

export const getPsuId = (slot: number, moduleId: ModuleId = ROOT_MODULE_ID): ComponentId =>
  asComponentId(`${moduleId}:psu:${slot}`);

export const getFanId = (slot: number, moduleId: ModuleId = ROOT_MODULE_ID): ComponentId =>
  asComponentId(`${moduleId}:fan:${slot}`);

export const getControlBoardId = (slot: number = 1, moduleId: ModuleId = ROOT_MODULE_ID): ComponentId =>
  asComponentId(`${moduleId}:controlBoard:${slot}`);

// Inverse of the slot-based id builders above: pull the trailing slot number back
// out of a `${moduleId}:<kind>:<slot>` component id (0 when absent).
export const getComponentSlot = (componentId: string): number => Number(componentId.match(/:(\d+)$/)?.[1] ?? 0);
