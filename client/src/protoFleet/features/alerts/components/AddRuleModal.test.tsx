import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";

import AddRuleModal from "./AddRuleModal";
import { ContainerSchema } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import type { ContainerCatalog } from "@/protoFleet/api/useContainerCatalog";
import { useScopeSampleMiners } from "@/protoFleet/features/alerts/api/useScopeSampleMiners";
import type { Rule, RuleConfig, RuleScope } from "@/protoFleet/features/alerts/types";

const { createRule, updateRule, fleet, deviceSets } = vi.hoisted(() => {
  const minerIds = ["rig-1", "rig-2", "rig-3"];
  return {
    createRule: vi.fn(),
    updateRule: vi.fn(),
    // The one page of miners that the picker lists. It never has a container.
    fleet: {
      minerIds,
      miners: Object.fromEntries(minerIds.map((id) => [id, { deviceIdentifier: id, name: id }])),
      totalMiners: minerIds.length,
      currentPage: 0,
      availableModels: [],
      isLoading: false,
    },
    deviceSets: { listGroups: vi.fn(), listRacks: vi.fn() },
  };
});

vi.mock("@/protoFleet/store", () => ({ useHasPermission: () => true, useTemperatureUnit: () => "C" }));
vi.mock("@/shared/features/toaster", () => ({ pushToast: vi.fn(), STATUSES: {} }));
vi.mock("@/protoFleet/features/alerts/api/AlertsContext", () => ({
  useAlertsContext: () => ({ createRule, updateRule, refresh: vi.fn() }),
}));
vi.mock("@/protoFleet/features/alerts/api/useDeliveryRouting", () => ({
  useDeliveryRouting: () => ({ reset: () => {}, validate: () => null, toRuleRouting: () => ({ mode: "default" }) }),
}));
vi.mock("./DeliveryPicker", () => ({ default: () => null }));
vi.mock("@/protoFleet/features/alerts/api/useScopeSampleMiners", () => ({ useScopeSampleMiners: vi.fn() }));
// The pickers are real: what they return for a cleared list decides which devices a rule keeps.
vi.mock("@/protoFleet/api/useFleet", () => ({ default: () => fleet }));
vi.mock("@/protoFleet/api/useDeviceSets", () => ({ useDeviceSets: () => deviceSets }));
vi.mock("@/protoFleet/api/sites", () => ({ useSites: () => ({}) }));
vi.mock("@/protoFleet/api/buildings", () => ({ useBuildings: () => ({}) }));

const north = { id: 7n, label: "North" };
const loaded: ContainerCatalog = {
  canRead: true,
  containers: [
    create(ContainerSchema, { deviceIdentifier: "ct-1", name: "North CT1", site: north }),
    create(ContainerSchema, { deviceIdentifier: "ct-2", name: "Spare CT1" }),
  ],
  identifiers: new Set(["ct-1", "ct-2"]),
  complete: true,
  loading: false,
  failed: false,
};
const withoutContainers: ContainerCatalog = { ...loaded, containers: [], identifiers: new Set() };
const pending: ContainerCatalog = {
  ...withoutContainers,
  containers: undefined,
  complete: false,
  loading: true,
};
const failed: ContainerCatalog = { ...pending, loading: false, failed: true };
// A caller without all three read permissions, and one who lacks a permission at one site.
const noAccess: ContainerCatalog = { ...withoutContainers, canRead: false, complete: false };
const partial: ContainerCatalog = { ...loaded, complete: false };

const ruleWith = (scope: Partial<RuleScope>, condition: Partial<RuleConfig> = { offline: {} }) =>
  ({
    id: "rule-1",
    name: "Offline",
    config: {
      name: "Offline",
      duration_seconds: 1800,
      ...condition,
      scope: {
        site_ids: [],
        device_ids: [],
        building_ids: [],
        rack_ids: [],
        group_ids: [],
        all_sites: false,
        ...scope,
      },
    },
  }) as unknown as Rule;
const mixedRule = ruleWith({ device_ids: ["rig-1", "ct-1", "rig-2"] });

const editor = (editingRule: Rule | null, containerCatalog = loaded, open = true) => (
  <AddRuleModal open={open} editingRule={editingRule} containerCatalog={containerCatalog} onDismiss={vi.fn()} />
);
const renderEditor = (editingRule: Rule | null, containerCatalog?: ContainerCatalog) =>
  render(editor(editingRule, containerCatalog));
const click = (name: string | RegExp) => fireEvent.click(screen.getByRole("button", { name }));
const row = (name: string) => screen.getByRole("button", { name: new RegExp(`^${name} `) });
const open = (name: string) => fireEvent.click(row(name));
const toggleMiner = (name: string) =>
  fireEvent.click(within(screen.getByText(name).closest("tr")!).getByRole("checkbox"));
const toggleContainer = (name: RegExp) => fireEvent.click(screen.getByLabelText(name));
const saveRule = () => fireEvent.click(screen.getAllByRole("button", { name: "Save" })[0]);
const savedScope = async () => {
  saveRule();
  await waitFor(() => expect(updateRule).toHaveBeenCalledOnce());
  return updateRule.mock.calls[0][1].scope;
};
const previewTotal = (total: number | null) =>
  vi.mocked(useScopeSampleMiners).mockReturnValue({ sample: [], total, loading: false });

beforeEach(() => {
  vi.clearAllMocks();
  createRule.mockResolvedValue({});
  updateRule.mockResolvedValue({});
  previewTotal(null);
});

describe("AddRuleModal container targets", () => {
  it("creates a rule for one container", async () => {
    renderEditor(null);
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "Container offline" } });
    expect(screen.getByText("Applies to all devices")).toBeInTheDocument();
    open("Containers");
    toggleContainer(/North CT1/);
    click("Done");
    expect(screen.getByRole("button", { name: "Containers 1 container" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Miners Select" })).toBeInTheDocument();
    saveRule();
    await waitFor(() => expect(createRule).toHaveBeenCalledOnce());
    expect(createRule.mock.calls[0][0].scope).toMatchObject({ device_ids: ["ct-1"], site_ids: [], all_sites: false });
  });

  it("shows the saved containers apart from the saved miners", () => {
    renderEditor(mixedRule);
    expect(screen.getByRole("button", { name: "Miners 2 miners" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Containers 1 container" })).toBeInTheDocument();
    expect(screen.getByText("Covers 2 miners and 1 container selected individually.")).toBeInTheDocument();
    // The preview looks up miners only; the miner list has no containers.
    expect(vi.mocked(useScopeSampleMiners).mock.lastCall?.[1].deviceIds).toEqual(["rig-1", "rig-2"]);
  });

  it("keeps the containers when the miner selection changes", async () => {
    renderEditor(mixedRule);
    open("Miners");
    expect(screen.getByText("2 miners selected")).toBeInTheDocument();
    toggleMiner("rig-1");
    toggleMiner("rig-3");
    click("Done");
    expect((await savedScope()).device_ids).toEqual(["ct-1", "rig-2", "rig-3"]);
  });

  it("keeps the miners when the container selection changes", async () => {
    renderEditor(mixedRule);
    open("Containers");
    expect(screen.getByText("1 container selected")).toBeInTheDocument();
    toggleContainer(/North CT1/);
    toggleContainer(/Spare CT1/);
    click("Done");
    expect((await savedScope()).device_ids).toEqual(["rig-1", "rig-2", "ct-2"]);
  });

  it("keeps a container that leaves the catalog while its picker is open", async () => {
    const { rerender } = renderEditor(mixedRule);
    open("Containers");
    const withoutFirst = { ...loaded, containers: loaded.containers?.slice(1), identifiers: new Set(["ct-2"]) };
    rerender(editor(mixedRule, withoutFirst));
    toggleContainer(/Spare CT1/);
    click("Done");
    expect((await savedScope()).device_ids).toEqual(["rig-1", "ct-1", "rig-2", "ct-2"]);
  });

  it("keeps a container that the catalog names while the miner picker is open", async () => {
    const { rerender } = renderEditor(mixedRule, withoutContainers);
    open("Miners");
    rerender(editor(mixedRule, loaded));
    click("Select none");
    click("Done");
    expect((await savedScope()).device_ids).toEqual(["ct-1"]);
  });

  it("clears the miners that the picker did not list", async () => {
    renderEditor(ruleWith({ device_ids: ["rig-1", "rig-on-another-page", "ct-1"] }));
    open("Miners");
    click("Select none");
    click("Done");
    expect((await savedScope()).device_ids).toEqual(["ct-1"]);
  });

  it.each([
    { caller: "cannot read containers", catalog: noAccess },
    { caller: "cannot read the containers at one site", catalog: partial },
  ])("keeps a device that it cannot identify for a caller who $caller", async ({ catalog }) => {
    renderEditor(ruleWith({ device_ids: ["rig-1", "hidden-ct"] }), catalog);
    expect(screen.getByRole("button", { name: "Miners 2 devices" })).toBeEnabled();
    expect(screen.getByText("Covers 2 devices selected individually.")).toBeInTheDocument();
    expect(screen.getByText(/Devices that the miner list doesn't show stay in this rule/)).toBeInTheDocument();
    open("Miners");
    click("Select none");
    click("Done");
    expect(screen.getByRole("button", { name: "Miners 1 device" })).toBeInTheDocument();
    expect((await savedScope()).device_ids).toEqual(["hidden-ct"]);
  });

  it("returns to an org-wide rule when every miner is selected", async () => {
    renderEditor(mixedRule);
    open("Miners");
    click("Select all");
    click("Done");
    expect(screen.getByText("Applies to all devices")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Containers Select" })).toBeInTheDocument();
    expect(await savedScope()).toBeUndefined();
  });

  it.each([
    { state: "is loading", catalog: pending, value: "Loading…", message: false },
    { state: "did not load", catalog: failed, value: "Unavailable", message: true },
  ])("never calls a saved container a miner when the catalog $state", async ({ catalog, value, message }) => {
    renderEditor(mixedRule, catalog);
    expect(screen.getByRole("button", { name: `Miners ${value}` })).toBeDisabled();
    expect(screen.getByRole("button", { name: `Containers ${value}` })).toBeDisabled();
    expect(screen.getByText("Covers 3 devices selected individually.")).toBeInTheDocument();
    expect(screen.getByText("Applies to a subset of devices")).toBeInTheDocument();
    expect(screen.queryByText(/Couldn't load containers/) !== null).toBe(message);
    expect((await savedScope()).device_ids).toEqual(["rig-1", "ct-1", "rig-2"]);
  });

  it("waits for the catalog before it looks up the saved devices", () => {
    const { rerender } = renderEditor(mixedRule, pending);
    expect(vi.mocked(useScopeSampleMiners).mock.lastCall?.[0]).toBe(false);
    rerender(editor(mixedRule, loaded));
    expect(vi.mocked(useScopeSampleMiners).mock.lastCall?.[0]).toBe(true);
  });

  it.each([
    { kind: "a new rule", rule: null },
    { kind: "a saved rule that lists no devices", rule: ruleWith({ site_ids: ["7"] }) },
  ])("lets $kind change its miners without a catalog", ({ rule }) => {
    renderEditor(rule, failed);
    open("Miners");
    // A new rule starts org-wide, with every miner selected.
    if (rule === null) click("Select none");
    toggleMiner("rig-1");
    click("Done");
    expect(screen.getByRole("button", { name: "Miners 1 miner" })).toBeEnabled();
    open("Miners");
    toggleMiner("rig-1");
    click("Done");
    expect(screen.queryByRole("button", { name: "Miners 1 miner" })).not.toBeInTheDocument();
  });

  it("hides the selector from a caller who cannot read containers", () => {
    renderEditor(null, noAccess);
    expect(screen.getByRole("button", { name: "Miners All miners" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Containers / })).not.toBeInTheDocument();
  });

  it("holds the targets back while a rule saves", async () => {
    updateRule.mockReturnValue(new Promise(() => {}));
    renderEditor(mixedRule);
    saveRule();
    await waitFor(() => expect(updateRule).toHaveBeenCalledOnce());
    for (const name of ["Sites", "Buildings", "Racks", "Groups", "Miners", "Containers"]) {
      expect(row(name)).toBeDisabled();
    }
  });

  it("closes an open picker with the editor", () => {
    const { rerender } = renderEditor(mixedRule);
    open("Containers");
    expect(screen.getByText("Select containers")).toBeInTheDocument();
    rerender(editor(null, loaded, false));
    expect(screen.queryByText("Select containers")).not.toBeInTheDocument();
  });
});

describe("AddRuleModal preview", () => {
  it.each([
    { scope: {}, title: "Applies to all devices", detail: "Every device in the organization is included." },
    { scope: { site_ids: ["7"] }, title: "Applies to a subset of devices", detail: /^Covers devices in 1 site\./ },
    { scope: { group_ids: ["3"] }, title: "Applies to a subset of devices", detail: /^Covers devices in 1 group\./ },
    { scope: { rack_ids: ["5"] }, title: "Applies to a subset of miners", detail: /^Covers miners in 1 rack\./ },
    { scope: { device_ids: ["rig-1"] }, title: "Applies to a subset of miners", detail: /^Covers 1 miner / },
    { scope: { device_ids: ["ct-1"] }, title: "Applies to selected containers", detail: /^Covers 1 container / },
    {
      scope: { device_ids: ["rig-1", "ct-1"] },
      title: "Applies to a subset of devices",
      detail: /^Covers 1 miner and /,
    },
    {
      scope: { rack_ids: ["5"], device_ids: ["ct-1"] },
      title: "Applies to a subset of devices",
      detail: /^Covers miners in 1 rack, plus 1 container selected individually\./,
    },
  ])("names the devices that $scope can cover", ({ scope, title, detail }) => {
    renderEditor(ruleWith(scope));
    expect(screen.getByText(title)).toBeInTheDocument();
    expect(screen.getByText(detail)).toBeInTheDocument();
    // The trigger uses the same name for them as the title.
    const [noun] = title.split(" ").slice(-1);
    expect(
      screen.getByText(`This alert triggers when included ${noun} are offline for over 30 minutes.`),
    ).toBeInTheDocument();
  });

  it.each([
    { scope: { site_ids: ["7"] }, total: 0, label: "1 container currently included" },
    { scope: { site_ids: ["7"] }, total: 12, label: "12 miners and 1 container currently included" },
    { scope: { site_ids: ["8"] }, total: 0, label: "No devices currently included" },
    {
      scope: { site_ids: ["8"], device_ids: ["ct-2"] },
      total: 3,
      label: "3 miners and 1 container currently included",
    },
    { scope: { all_sites: true }, total: 20, label: "20 miners and 1 container currently included" },
    { scope: { building_ids: ["4"] }, total: 5, label: "5 miners currently included" },
    { scope: {}, total: 20, label: "20 miners and 2 containers currently included" },
  ])("counts the containers that $scope covers", ({ scope, total, label }) => {
    previewTotal(total);
    renderEditor(ruleWith(scope));
    expect(screen.getByText(label)).toBeInTheDocument();
  });

  it.each([
    { reason: "a group can hold one", scope: { group_ids: ["3"] }, catalog: loaded },
    { reason: "a group can hold another", scope: { group_ids: ["3"], device_ids: ["ct-2"] }, catalog: loaded },
    { reason: "the catalog did not load", scope: { site_ids: ["7"] }, catalog: failed },
    { reason: "the caller cannot read them", scope: {}, catalog: noAccess },
  ])("says that it leaves containers out of the count when $reason", ({ scope, catalog }) => {
    previewTotal(1);
    renderEditor(ruleWith(scope), catalog);
    expect(screen.getByText("1 miner currently included. Containers aren't counted.")).toBeInTheDocument();
  });

  it.each([
    { reason: "the fleet has no containers", scope: { group_ids: ["3"] }, catalog: withoutContainers },
    { reason: "a rack cannot hold one", scope: { rack_ids: ["5"] }, catalog: noAccess },
  ])("gives the exact count when $reason", ({ scope, catalog }) => {
    previewTotal(1);
    renderEditor(ruleWith(scope), catalog);
    expect(screen.getByText("1 miner currently included")).toBeInTheDocument();
  });

  it("does not report an empty site before the catalog loads", () => {
    previewTotal(0);
    renderEditor(ruleWith({ site_ids: ["7"] }), pending);
    expect(screen.queryByText(/currently included/)).not.toBeInTheDocument();
  });

  const percent: Partial<RuleConfig> = { hashrate: { mode: "pct_expected", value: 75 } };
  const absolute: Partial<RuleConfig> = { hashrate: { mode: "absolute", value: 900, unit: "TH" } };
  it.each([
    { rule: "a percentage rule for a container", scope: { device_ids: ["ct-1"] }, condition: percent, shown: true },
    { rule: "a percentage rule for its site", scope: { site_ids: ["7"] }, condition: percent, shown: true },
    { rule: "a percentage rule for a group", scope: { group_ids: ["3"] }, condition: percent, shown: true },
    { rule: "a percentage rule for miners", scope: { device_ids: ["rig-1"] }, condition: percent, shown: false },
    { rule: "a percentage rule for another site", scope: { site_ids: ["8"] }, condition: percent, shown: false },
    { rule: "a TH/s rule for a container", scope: { device_ids: ["ct-1"] }, condition: absolute, shown: false },
  ])("explains the zero-hashrate limit of a CT1: $rule -> $shown", ({ scope, condition, shown }) => {
    renderEditor(ruleWith(scope, condition));
    expect(screen.queryByText(/only when its hashrate is zero/) !== null).toBe(shown);
  });
});
