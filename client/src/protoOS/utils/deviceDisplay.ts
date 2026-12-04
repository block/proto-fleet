import type { DeviceType } from "@/protoOS/store/contract";

/**
 * The noun for the connected device, for labels such as "Container ID".
 * "Device" applies while the type is unknown, so a container never shows "Miner" first.
 */
export const deviceLabel = (deviceType: DeviceType | undefined) =>
  deviceType === "container" ? "Container" : deviceType === "rig" ? "Miner" : "Device";

/**
 * The name to show for the connected device. Container firmware reports its
 * controller product code (for example "CT1"), which does not identify the
 * device to an operator, so containers use the product name instead.
 */
export const deviceDisplayName = (deviceType: DeviceType, productName?: string) =>
  deviceType === "container" ? "Proto Container" : productName;
