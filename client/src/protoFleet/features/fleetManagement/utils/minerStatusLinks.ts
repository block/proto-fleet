import { create } from "@bufbuild/protobuf";
import { encodeFilterToURL } from "./filterUrlParams";
import { DeviceStatus, MinerListFilterSchema } from "@/protoFleet/api/generated/fleetmanagement/v1/fleetmanagement_pb";
import { scopedPath } from "@/protoFleet/routing/siteScope";
import type { ActiveSite } from "@/protoFleet/store/types/activeSite";

// Fleet-health counts that link to the miner list. Healthy has no link.
export type MinerHealthLinkStatus = "needsAttention" | "offline" | "sleeping";

// Device statuses behind each fleet-health count. The miner list decodes the
// matching `status` URL value back to the same set, so a count and the list it
// links to agree.
const MINER_HEALTH_DEVICE_STATUSES: Record<MinerHealthLinkStatus, DeviceStatus[]> = {
  needsAttention: [
    DeviceStatus.ERROR,
    DeviceStatus.NEEDS_MINING_POOL,
    DeviceStatus.UPDATING,
    DeviceStatus.REBOOT_REQUIRED,
  ],
  offline: [DeviceStatus.OFFLINE],
  sleeping: [DeviceStatus.INACTIVE, DeviceStatus.MAINTENANCE],
};

/**
 * Path to the Fleet miner list filtered to one health status, under the site
 * scope of `activeSite`. `extraParams` (for example `group=12`) narrows the
 * list further.
 */
export const minerHealthListPath = (
  status: MinerHealthLinkStatus,
  activeSite: ActiveSite,
  extraParams?: string,
): string => {
  const params = encodeFilterToURL(
    create(MinerListFilterSchema, { deviceStatus: MINER_HEALTH_DEVICE_STATUSES[status] }),
  );
  if (extraParams) {
    new URLSearchParams(extraParams).forEach((value, key) => params.set(key, value));
  }
  return scopedPath(`/fleet/miners?${params.toString()}`, activeSite);
};
