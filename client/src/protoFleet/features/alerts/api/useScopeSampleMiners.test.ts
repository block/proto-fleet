import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { UseAlertScopeResult } from "./useAlertScope";
import { useScopeSampleMiners } from "./useScopeSampleMiners";
import { createDeferred } from "@/tests/deferred";

const { listMiners, listSites } = vi.hoisted(() => ({ listMiners: vi.fn(), listSites: vi.fn() }));
vi.mock("@/protoFleet/api/clients", () => ({
  fleetManagementClient: { listMinerStateSnapshots: listMiners },
}));
vi.mock("@/protoFleet/api/sites", () => ({ useSites: () => ({ listSites }) }));

const scope = (isOrgWide: boolean, siteIds: string[] = []) =>
  ({
    allSites: false,
    siteIds,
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

  it("does not show the miners of the previous scope while a new one loads", async () => {
    const { result, rerender } = renderHook(({ scope }) => useScopeSampleMiners(true, scope), {
      initialProps: { scope: scope(true) },
    });
    await waitFor(() => expect(result.current.total).toBe(1));

    const site = createDeferred<unknown>();
    listMiners.mockReturnValueOnce(site.promise);
    rerender({ scope: scope(false, ["7"]) });
    expect(result.current).toMatchObject({ sample: [], total: null, loading: true });

    await act(async () => site.resolve({ miners: [], totalMiners: 0 }));
    expect(result.current).toMatchObject({ sample: [], total: 0, loading: false });
  });
});
