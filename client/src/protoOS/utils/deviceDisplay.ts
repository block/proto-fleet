import type { DeviceType } from "@/protoOS/store/contract";

/** The noun for the connected device, for labels such as "Container ID". */
export const deviceLabel = (deviceType: DeviceType) => (deviceType === "container" ? "Container" : "Miner");

/**
 * The name to show for the connected device. Container firmware reports its
 * controller product code (for example "CT1"), which does not identify the
 * device to an operator, so containers use the product name instead.
 */
export const deviceDisplayName = (deviceType: DeviceType, productName?: string) =>
  deviceType === "container" ? "Proto Container" : productName;
