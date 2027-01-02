import { fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";

import RulesSection from "./RulesSection";
import { ContainerSchema } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import type { Rule } from "@/protoFleet/features/alerts/types";

const { context, denied, useContainers } = vi.hoisted(() => ({
  context: { rules: [] as unknown[], maintenanceWindows: [] },
  denied: new Set<string>(),
  useContainers: vi.fn(),
}));

vi.mock("@/protoFleet/store", () => ({ useHasPermission: (key: string) => !denied.has(key) }));
vi.mock("@/protoFleet/api/useContainers", () => ({ useContainers }));
vi.mock("@/protoFleet/features/alerts/api/AlertsContext", () => ({ useAlertsContext: () => context }));
vi.mock("./AddRuleModal", () => ({ default: () => null }));
vi.mock("./AddMaintenanceWindowModal", () => ({ default: () => null }));
vi.mock("./EditDeliveryModal", () => ({ default: () => null }));

const rule = (name: string, device_ids: string[]) =>
  ({
    id: name,
    name,
    group: "",
    origin: "user",
    enabled: true,
    config: { scope: { site_ids: [], device_ids, building_ids: [], rack_ids: [], group_ids: [], all_sites: false } },
    routing: { mode: "default", channel_ids: [] },
  }) as unknown as Rule;
const loaded = {
  containers: [create(ContainerSchema, { deviceIdentifier: "ct-1" })],
  error: undefined,
  loading: false,
};
const row = (name: string) => screen.getByText(name).closest("tr");

beforeEach(() => {
  context.rules = [];
  denied.clear();
  useContainers.mockReset().mockReturnValue(loaded);
});

describe("RulesSection scope column", () => {
  it("names containers apart from miners", () => {
    context.rules = [rule("One container", ["ct-1"]), rule("Mixed", ["rig-1", "ct-1", "rig-2"])];
    render(<RulesSection />);
    expect(row("One container")).toHaveTextContent("1 container");
    expect(row("One container")).not.toHaveTextContent("miner");
    expect(row("Mixed")).toHaveTextContent("2 miners, 1 container");
  });

  it("does not guess the kind of a device when the catalog does not load", () => {
    useContainers.mockReturnValue({ containers: [], error: "unavailable", loading: false });
    context.rules = [rule("One container", ["ct-1"])];
    render(<RulesSection />);
    expect(row("One container")).toHaveTextContent("1 device");
  });

  it("does not guess the kind of a device for a caller who cannot read containers", () => {
    denied.add("site:read");
    context.rules = [rule("Mixed", ["rig-1", "ct-1"])];
    render(<RulesSection />);
    expect(row("Mixed")).toHaveTextContent("2 devices");
  });

  // An organization-wide rule covers containers too.
  it("names every device for an organization-wide rule", () => {
    context.rules = [rule("Organization", [])];
    render(<RulesSection />);
    expect(row("Organization")).toHaveTextContent("All devices");
  });

  it("loads the catalog only for a rule that lists devices or an open editor", () => {
    context.rules = [rule("Organization", [])];
    render(<RulesSection />);
    expect(useContainers).toHaveBeenLastCalledWith([], false, false);
    fireEvent.click(screen.getByRole("button", { name: "Add rule" }));
    expect(useContainers).toHaveBeenLastCalledWith([], false, true);
  });

  it("polls the catalog only while the editor is open", () => {
    context.rules = [rule("One container", ["ct-1"])];
    render(<RulesSection />);
    expect(row("One container")).toHaveTextContent("1 container");
    expect(useContainers).toHaveBeenLastCalledWith([], false, false);
    fireEvent.click(screen.getByRole("button", { name: "Add rule" }));
    expect(useContainers).toHaveBeenLastCalledWith([], false, true);
  });
});
