import { fireEvent, render, screen, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";

import { applyChannelSettings, manageViewProps, openChannelSettings } from "./__tests__/helpers";
import { defaultBehavior } from "./behaviorUtils";
import ReleaseChannelManageView from "./ReleaseChannelManageView";
import { ContainerSchema } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import { ReleaseChannelSchema, type ReleaseChannelScope } from "@/protoFleet/api/generated/rollout/v1/rollout_pb";
import type { ChannelView } from "@/protoFleet/api/useReleaseChannels";
import { useFleetStore } from "@/protoFleet/store/useFleetStore";

const { denied, deviceSets, fleet, useContainers } = vi.hoisted(() => {
  const minerIds = ["rig-1", "rig-2"];
  return {
    denied: new Set<string>(),
    deviceSets: { listGroups: vi.fn(), listRacks: vi.fn() },
    // The one page of miners that the picker lists. It never has a container.
    fleet: {
      minerIds,
      miners: Object.fromEntries(minerIds.map((id) => [id, { deviceIdentifier: id, name: id }])),
      totalMiners: minerIds.length,
      currentPage: 0,
      availableModels: [],
      isLoading: false,
    },
    useContainers: vi.fn(),
  };
});

vi.mock("@/protoFleet/store", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/protoFleet/store")>()),
  useHasPermission: (key: string) => !denied.has(key),
}));
vi.mock("@/shared/features/toaster", () => ({ pushToast: vi.fn(), STATUSES: {} }));
vi.mock("@/protoFleet/api/useContainers", () => ({ useContainers }));
// The miner picker is real: what it returns for a cleared list decides which devices stay in the channel.
vi.mock("@/protoFleet/api/useFleet", () => ({ default: () => fleet }));
vi.mock("@/protoFleet/api/useDeviceSets", () => ({ useDeviceSets: () => deviceSets }));
vi.mock("@/protoFleet/api/sites", () => ({ useSites: () => ({}) }));
vi.mock("@/protoFleet/api/buildings", () => ({ useBuildings: () => ({}) }));

const catalog = (...identifiers: string[]) => {
  const loaded = {
    containers: identifiers.map((deviceIdentifier) => create(ContainerSchema, { deviceIdentifier })),
    error: undefined,
    loading: false,
  };
  const disabled = { containers: [], error: undefined, loading: false };
  useContainers.mockImplementation((_sites: bigint[], _unassigned: boolean, enabled: boolean) =>
    enabled ? loaded : disabled,
  );
};
const channelOf = (scope: Partial<Pick<ReleaseChannelScope, "siteIds" | "deviceIdentifiers">>): ChannelView => ({
  ...create(ReleaseChannelSchema, { id: 1n, name: "Production", scope, behavior: defaultBehavior() }),
  modelGroups: [],
});
const renderSettings = (channel: ChannelView) => {
  const props = { ...manageViewProps(), channel };
  const { rerender } = render(<ReleaseChannelManageView {...props} />);
  openChannelSettings();
  return { onSave: props.onSave, refresh: () => rerender(<ReleaseChannelManageView {...props} />) };
};
const click = (name: string | RegExp) => fireEvent.click(screen.getByRole("button", { name }));
const toggleMiner = (name: string) =>
  fireEvent.click(within(screen.getByText(name).closest("tr")!).getByRole("checkbox"));
const clearMiners = () => {
  click("Select none");
  click("Done");
};

beforeEach(() => {
  denied.clear();
  useFleetStore.getState().auth.setPermissions([], {});
  catalog("ct-1");
});

describe("release channel that targets a container and miners", () => {
  it.each<{ caller: string; deny: string[]; sites: Record<string, { permissions: string[] }> }>([
    { caller: "cannot read sites", deny: ["site:read"], sites: {} },
    { caller: "cannot read one site", deny: [], sites: { 7: { permissions: ["fleet:read", "miner:read"] } } },
  ])("keeps a device that it cannot identify for a caller who $caller", async ({ deny, sites }) => {
    deny.forEach((permission) => denied.add(permission));
    useFleetStore.getState().auth.setPermissions([], sites);
    // The server leaves out the container at the site that the caller cannot read.
    catalog();
    const { onSave } = renderSettings(channelOf({ deviceIdentifiers: ["rig-1", "ct-1"] }));
    expect(screen.getByText(/Devices that the miner list doesn't show stay in this channel/)).toBeInTheDocument();
    click("Miners 2 devices");
    clearMiners();
    expect(screen.getByRole("button", { name: "Miners 1 device" })).toBeInTheDocument();
    await applyChannelSettings();
    expect(onSave.mock.calls[0][0].scope.deviceIdentifiers).toEqual(["ct-1"]);
  });

  it("keeps a container that the catalog names while the miner picker is open", async () => {
    catalog();
    const { onSave, refresh } = renderSettings(channelOf({ deviceIdentifiers: ["rig-1", "ct-1"] }));
    click("Miners 2 miners");
    catalog("ct-1");
    refresh();
    clearMiners();
    await applyChannelSettings();
    expect(onSave.mock.calls[0][0].scope.deviceIdentifiers).toEqual(["ct-1"]);
  });

  it("clears the miners that the picker did not list", async () => {
    const { onSave } = renderSettings(channelOf({ deviceIdentifiers: ["rig-1", "rig-on-another-page", "ct-1"] }));
    expect(screen.queryByText(/stay in this channel/)).not.toBeInTheDocument();
    click("Miners 2 miners");
    clearMiners();
    await applyChannelSettings();
    expect(onSave.mock.calls[0][0].scope.deviceIdentifiers).toEqual(["ct-1"]);
  });

  it("lets a channel that lists no devices change its miners without a catalog", () => {
    useContainers.mockReturnValue({ containers: [], error: "unavailable", loading: false });
    renderSettings(channelOf({ siteIds: [1n] }));
    click("Miners Select");
    toggleMiner("rig-1");
    click("Done");
    expect(screen.getByRole("button", { name: "Miners 1 miner" })).toBeEnabled();
    click("Miners 1 miner");
    toggleMiner("rig-1");
    click("Done");
    expect(screen.getByRole("button", { name: "Miners Select" })).toBeEnabled();
  });
});
