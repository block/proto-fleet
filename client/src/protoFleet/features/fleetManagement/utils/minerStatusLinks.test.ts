import { describe, expect, it } from "vitest";
import { parseFilterFromURL } from "./filterUrlParams";
import { type MinerHealthLinkStatus, minerHealthListPath } from "./minerStatusLinks";
import { DeviceStatus } from "@/protoFleet/api/generated/fleetmanagement/v1/fleetmanagement_pb";
import { DEFAULT_ACTIVE_SITE } from "@/protoFleet/store/types/activeSite";

const decode = (href: string) => {
  const url = new URL(href, "https://fleet.test");
  return { pathname: url.pathname, filter: parseFilterFromURL(url.searchParams), params: url.searchParams };
};

describe("minerHealthListPath", () => {
  it.each<[MinerHealthLinkStatus, DeviceStatus[]]>([
    [
      "needsAttention",
      [DeviceStatus.ERROR, DeviceStatus.NEEDS_MINING_POOL, DeviceStatus.UPDATING, DeviceStatus.REBOOT_REQUIRED],
    ],
    ["offline", [DeviceStatus.OFFLINE]],
    ["sleeping", [DeviceStatus.INACTIVE, DeviceStatus.MAINTENANCE]],
  ])("links %s to the miner list filtered to its device statuses", (status, deviceStatus) => {
    const { pathname, filter } = decode(minerHealthListPath(status, DEFAULT_ACTIVE_SITE));
    expect(pathname).toBe("/fleet/miners");
    expect(filter?.deviceStatus).toEqual(deviceStatus);
  });

  it("prefixes the path with the site slug or the unassigned segment", () => {
    expect(minerHealthListPath("offline", { kind: "site", id: "7", slug: "austin" })).toBe(
      "/austin/fleet/miners?status=offline",
    );
    expect(minerHealthListPath("offline", { kind: "unassigned" })).toBe("/unassigned/fleet/miners?status=offline");
  });

  it("adds extra params alongside the status filter", () => {
    const { params } = decode(minerHealthListPath("sleeping", DEFAULT_ACTIVE_SITE, "group=12"));
    expect(params.get("status")).toBe("sleeping");
    expect(params.get("group")).toBe("12");
  });
});
