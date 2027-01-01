import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";

import AddRuleModal from "./AddRuleModal";
import { ContainerSchema } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import type { ContainerCatalog } from "@/protoFleet/api/useContainerCatalog";
import { ContainerSelectionModal, MinerSelectionModal } from "@/protoFleet/components/TargetSelectionModal";
import { useScopeSampleMiners } from "@/protoFleet/features/alerts/api/useScopeSampleMiners";
import type { Rule, RuleScope } from "@/protoFleet/features/alerts/types";

const { createRule, updateRule, picked } = vi.hoisted(() => ({
  createRule: vi.fn(),
  updateRule: vi.fn(),
  picked: { sites: [] as string[], miners: [] as string[], allMiners: false, containers: [] as string[] },
}));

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
// The pickers fetch on mount. These stand-ins save the selection a test sets.
vi.mock("@/protoFleet/components/TargetSelectionModal", () => ({
  SiteSelectionModal: ({ onSave }: { onSave: (value: { siteIds: string[]; allSelected: boolean }) => void }) => (
    <button onClick={() => onSave({ siteIds: picked.sites, allSelected: false })}>Save sites</button>
  ),
  MinerSelectionModal: vi.fn(
    ({ onSave }: { onSave: (value: { selectedMinerIds: string[]; allSelected: boolean }) => void }) => (
      <button onClick={() => onSave({ selectedMinerIds: picked.miners, allSelected: picked.allMiners })}>
        Save miners
      </button>
    ),
  ),
  ContainerSelectionModal: vi.fn(({ onSave }: { onSave: (identifiers: string[]) => void }) => (
    <button onClick={() => onSave(picked.containers)}>Save containers</button>
  )),
}));

const north = { id: 7n, label: "North" };
const loaded: ContainerCatalog = {
  canRead: true,
  containers: [
    create(ContainerSchema, { deviceIdentifier: "ct-1", name: "North CT1", site: north }),
    create(ContainerSchema, { deviceIdentifier: "ct-2", name: "Spare CT1" }),
  ],
  identifiers: new Set(["ct-1", "ct-2"]),
  loading: false,
  failed: false,
};
const pending: ContainerCatalog = { ...loaded, containers: undefined, identifiers: new Set(), loading: true };
const failed: ContainerCatalog = { ...pending, loading: false, failed: true };

const ruleWith = (scope: Partial<RuleScope>) =>
  ({
    id: "rule-1",
    name: "Offline",
    config: {
      name: "Offline",
      duration_seconds: 1800,
      offline: {},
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

const renderEditor = (editingRule: Rule | null, containerCatalog = loaded) =>
  render(<AddRuleModal open editingRule={editingRule} containerCatalog={containerCatalog} onDismiss={vi.fn()} />);
const open = (row: string) => fireEvent.click(screen.getByRole("button", { name: new RegExp(`^${row} `) }));
const save = (picker: string) => fireEvent.click(screen.getByRole("button", { name: `Save ${picker}` }));
const saveRule = () => fireEvent.click(screen.getAllByRole("button", { name: "Save" })[0]);
const lastProps = <T,>(picker: T) => {
  const { calls } = vi.mocked(picker as typeof ContainerSelectionModal).mock;
  return calls[calls.length - 1][0];
};
const previewTotal = (total: number | null) =>
  vi.mocked(useScopeSampleMiners).mockReturnValue({ sample: [], total, loading: false });

beforeEach(() => {
  vi.clearAllMocks();
  Object.assign(picked, { sites: [], miners: [], allMiners: false, containers: [] });
  createRule.mockResolvedValue({});
  updateRule.mockResolvedValue({});
  previewTotal(null);
});

describe("AddRuleModal container targets", () => {
  it("creates a rule for one container", async () => {
    renderEditor(null);
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "Container offline" } });
    expect(screen.getByText("Applies to all miners")).toBeInTheDocument();
    picked.containers = ["ct-1"];
    open("Containers");
    save("containers");
    expect(screen.getByRole("button", { name: "Containers 1 container" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Miners Select" })).toBeInTheDocument();
    expect(screen.getByText("Applies to selected containers")).toBeInTheDocument();
    expect(screen.getByText("Covers 1 container selected individually.")).toBeInTheDocument();
    expect(screen.getByText(/when included containers are offline/)).toBeInTheDocument();
    saveRule();
    await waitFor(() => expect(createRule).toHaveBeenCalledOnce());
    expect(createRule.mock.calls[0][0].scope).toMatchObject({ device_ids: ["ct-1"], site_ids: [], all_sites: false });
  });

  it("shows the saved containers apart from the saved miners", () => {
    renderEditor(mixedRule);
    expect(screen.getByRole("button", { name: "Miners 2 miners" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Containers 1 container" })).toBeInTheDocument();
    expect(screen.getByText("Covers 2 miners and 1 container selected individually.")).toBeInTheDocument();
    expect(screen.getByText(/when included miners and containers are offline/)).toBeInTheDocument();
    // The preview looks up miners only; the miner list has no containers.
    expect(vi.mocked(useScopeSampleMiners).mock.lastCall?.[1].deviceIds).toEqual(["rig-1", "rig-2"]);
  });

  it("keeps the containers when the miner selection changes", async () => {
    renderEditor(mixedRule);
    open("Miners");
    expect(lastProps(MinerSelectionModal)).toMatchObject({ selectedMinerIds: ["rig-1", "rig-2"] });
    picked.miners = ["rig-2", "rig-3"];
    save("miners");
    saveRule();
    await waitFor(() => expect(updateRule).toHaveBeenCalledOnce());
    expect(updateRule.mock.calls[0][1].scope.device_ids).toEqual(["ct-1", "rig-2", "rig-3"]);
  });

  it("keeps the miners when the container selection changes", async () => {
    renderEditor(mixedRule);
    open("Containers");
    expect(lastProps(ContainerSelectionModal)).toMatchObject({ selectedIdentifiers: ["ct-1"] });
    picked.containers = ["ct-2"];
    save("containers");
    saveRule();
    await waitFor(() => expect(updateRule).toHaveBeenCalledOnce());
    expect(updateRule.mock.calls[0][1].scope.device_ids).toEqual(["rig-1", "rig-2", "ct-2"]);
  });

  it("keeps a container that leaves the catalog while its picker is open", async () => {
    const { rerender } = renderEditor(mixedRule);
    open("Containers");
    const withoutFirst = { ...loaded, containers: loaded.containers?.slice(1), identifiers: new Set(["ct-2"]) };
    rerender(<AddRuleModal open editingRule={mixedRule} containerCatalog={withoutFirst} onDismiss={vi.fn()} />);
    picked.containers = ["ct-2"];
    save("containers");
    saveRule();
    await waitFor(() => expect(updateRule).toHaveBeenCalledOnce());
    expect(updateRule.mock.calls[0][1].scope.device_ids).toEqual(["rig-1", "ct-1", "rig-2", "ct-2"]);
  });

  it("returns to an org-wide rule when every miner is selected", async () => {
    renderEditor(mixedRule);
    picked.allMiners = true;
    open("Miners");
    save("miners");
    expect(screen.getByText("Applies to all miners")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Containers Select" })).toBeInTheDocument();
    saveRule();
    await waitFor(() => expect(updateRule).toHaveBeenCalledOnce());
    expect(updateRule.mock.calls[0][1].scope).toBeUndefined();
  });

  it.each([
    { state: "is loading", catalog: pending, value: "Loading…", message: false },
    { state: "did not load", catalog: failed, value: "Unavailable", message: true },
  ])("never calls a saved container a miner when the catalog $state", async ({ catalog, value, message }) => {
    renderEditor(mixedRule, catalog);
    expect(screen.getByRole("button", { name: `Miners ${value}` })).toBeDisabled();
    expect(screen.getByRole("button", { name: `Containers ${value}` })).toBeDisabled();
    expect(screen.getByText("Covers 3 devices selected individually.")).toBeInTheDocument();
    expect(screen.queryByText(/Couldn't load containers/) !== null).toBe(message);
    saveRule();
    await waitFor(() => expect(updateRule).toHaveBeenCalledOnce());
    expect(updateRule.mock.calls[0][1].scope.device_ids).toEqual(["rig-1", "ct-1", "rig-2"]);
  });

  it("lets a new rule select miners before the catalog loads", () => {
    renderEditor(null, pending);
    picked.miners = ["rig-1"];
    open("Miners");
    save("miners");
    expect(screen.getByRole("button", { name: "Miners 1 miner" })).toBeEnabled();
  });

  it("hides the selector from a caller who cannot read containers", () => {
    renderEditor(null, { ...loaded, canRead: false, containers: [], identifiers: new Set() });
    expect(screen.getByRole("button", { name: "Miners All miners" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Containers / })).not.toBeInTheDocument();
  });
});

describe("AddRuleModal preview count", () => {
  it.each([
    { scope: { site_ids: ["7"] }, total: 0, label: "1 container currently included" },
    { scope: { site_ids: ["7"] }, total: 12, label: "12 miners and 1 container currently included" },
    { scope: { site_ids: ["8"] }, total: 0, label: "No miners currently included" },
    {
      scope: { site_ids: ["8"], device_ids: ["ct-2"] },
      total: 3,
      label: "3 miners and 1 container currently included",
    },
    { scope: { all_sites: true }, total: 20, label: "20 miners and 1 container currently included" },
    { scope: { building_ids: ["4"] }, total: 5, label: "5 miners currently included" },
    { scope: undefined, total: 20, label: "20 miners and 2 containers currently included" },
  ])("counts the containers that $scope covers", ({ scope, total, label }) => {
    previewTotal(total);
    renderEditor(ruleWith(scope ?? {}));
    expect(screen.getByText(label)).toBeInTheDocument();
  });

  it("does not report an empty site before the catalog loads", () => {
    previewTotal(0);
    renderEditor(ruleWith({ site_ids: ["7"] }), pending);
    expect(screen.queryByText(/currently included/)).not.toBeInTheDocument();
  });
});
