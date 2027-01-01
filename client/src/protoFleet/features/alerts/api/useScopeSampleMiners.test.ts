import { renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { UseAlertScopeResult } from "./useAlertScope";
import { useScopeSampleMiners } from "./useScopeSampleMiners";

const { listMiners, listSites } = vi.hoisted(() => ({ listMiners: vi.fn(), listSites: vi.fn() }));
vi.mock("@/protoFleet/api/clients", () => ({
  fleetManagementClient: { listMinerStateSnapshots: listMiners },
}));
vi.mock("@/protoFleet/api/sites", () => ({ useSites: () => ({ listSites }) }));

const scope = (isOrgWide: boolean) =>
  ({
    allSites: false,
    siteIds: [],
    buildingIds: [],
    rackIds: [],
    groupIds: [],
    deviceIds: [],
    isOrgWide,
  }) as unknown as UseAlertScopeResult;

beforeEach(() => {
  listMiners.mockReset().mockResolvedValue({ miners: [{ deviceIdentifier: "rig-1" }], totalMiners: 1 });
});

describe("useScopeSampleMiners", () => {
  // The editor leaves containers out of deviceIds, so a rule for containers
  // only and an org-wide rule list the same ids.
  it("drops the org-wide sample when a rule narrows to containers only", async () => {
    const { result, rerender } = renderHook(({ isOrgWide }) => useScopeSampleMiners(true, scope(isOrgWide)), {
      initialProps: { isOrgWide: true },
    });
    await waitFor(() => expect(result.current).toMatchObject({ sample: [{ deviceIdentifier: "rig-1" }], total: 1 }));

    rerender({ isOrgWide: false });
    await waitFor(() => expect(result.current).toMatchObject({ sample: [], total: null }));

    rerender({ isOrgWide: true });
    await waitFor(() => expect(result.current.total).toBe(1));
  });
});
