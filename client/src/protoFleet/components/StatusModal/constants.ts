import { ComponentType as ErrorComponentType } from "@/protoFleet/api/generated/errors/v1/errors_pb";
import type { ComponentType } from "@/shared/components/StatusModal/types";

/**
 * Mapping from error API component types to shared component types
 * Only includes supported component types - unsupported types will return undefined
 */
export const ERROR_COMPONENT_TO_SHARED: Partial<Record<ErrorComponentType, ComponentType>> = {
  [ErrorComponentType.HASH_BOARD]: "hashboard",
  [ErrorComponentType.PSU]: "psu",
  [ErrorComponentType.FAN]: "fan",
  [ErrorComponentType.CONTROL_BOARD]: "controlBoard",
};

/**
 * Set of component types that are supported in the UI
 * Components not in this set (like EEPROM, IO_MODULE) will be ignored since they are not yet accommodated in the UI
 *
 * TODO: Add support for these component types in the UI
 */
export const SUPPORTED_COMPONENT_TYPES = new Set<ErrorComponentType>([
  ErrorComponentType.HASH_BOARD,
  ErrorComponentType.PSU,
  ErrorComponentType.FAN,
  ErrorComponentType.CONTROL_BOARD,
]);
