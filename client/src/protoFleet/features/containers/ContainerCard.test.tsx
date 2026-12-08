import { MemoryRouter } from "react-router-dom";
import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import ContainerCard from "./ContainerCard";
import { tankHealth } from "./containerHealth";
import { ContainerSchema, TankHealthSchema } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import { EntityKind, InventoryItemSchema } from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";
import { healthHeatBand } from "@/protoFleet/features/buildings/components/cardHealth";

// JSDOM has no layout; keep the real menu and portal, bypassing only positioning.
vi.mock("@/shared/components/Popover/usePopoverPosition", () => ({
  default: () => ({ popoverRef: { current: null }, popoverStyle: {}, popoverAnimation: "" }),
}));

vi.mock("@/protoFleet/api/clients", () => ({
  containersClient: { getMiningStatus: vi.fn().mockResolvedValue({ mining: true }) },
  miningGroupsClient: {
    getState: vi.fn().mockResolvedValue({ supported: false, enabled: false }),
  },
}));

vi.mock("@/protoFleet/store", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/protoFleet/store")>()),
  usePermissions: () => [
    "miner:stop_mining",
    "miner:start_mining",
    "miner:set_power_target",
    "miner:read",
    "miner:delete",
  ],
}));

describe("ContainerCard", () => {
  it("uses the same proportion bands as building racks", async () => {
    const tank = create(TankHealthSchema, { position: 1, hashingCount: 15, attentionCount: 1 });
    expect(tankHealth(tank, false).band).toBe(healthHeatBand(1 / 16));
    const container = create(ContainerSchema, {
      deviceIdentifier: "ct1",
      name: "Container 1",
      miningGroups: { supported: false, enabled: false },
      tanks: [tank],
    });
    render(
      <MemoryRouter>
        <ContainerCard container={container} />
      </MemoryRouter>,
    );
    expect(screen.getByRole("img", { name: "Tank 1: 1 of 16 modules affected" })).toHaveAttribute(
      "data-heat-band",
      "2",
    );
    expect(screen.getByRole("link")).toHaveAttribute("href", "/containers/ct1");
    const trigger = screen.getByRole("button", { name: "Actions for Container 1" });
    expect(trigger.closest("a")).toBeNull();
    fireEvent.click(trigger);
    expect(trigger).toHaveAttribute("aria-expanded", "true");
    expect(await screen.findByText("Sleep container")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Unpair" }));
    expect(screen.getByTestId("container-unpair-dialog")).toHaveTextContent("Unpair Container 1?");
  });
  it("never renders incomplete or stale observations as healthy", () => {
    expect(tankHealth(create(TankHealthSchema, { hashingCount: 15, unknownCount: 1 }), false).incomplete).toBe(true);
    expect(tankHealth(create(TankHealthSchema, { hashingCount: 16 }), true).incomplete).toBe(true);
    expect(tankHealth(create(TankHealthSchema), false).incomplete).toBe(true);
  });
  it("includes sleeping and isolated modules in the affected proportion", () => {
    const state = tankHealth(create(TankHealthSchema, { hashingCount: 2, sleepingCount: 1, isolatedCount: 1 }), false);
    expect(state.affected).toBe(2);
    expect(state.band).toBe(5);
  });
});

it("opens FleetNode-owned containers in Fleet without a proxy", () => {
  const container = create(ContainerSchema, {
    deviceIdentifier: "remote",
    name: "Remote CT1",
  });
  render(
    <MemoryRouter>
      <ContainerCard container={container} />
    </MemoryRouter>,
  );
  expect(screen.getByRole("link")).toHaveAttribute("href", "/containers/remote");
  expect(screen.getByRole("link")).not.toHaveAttribute("target");
});

it("opens stored details even without a controller web connection", () => {
  const container = create(ContainerSchema, { deviceIdentifier: "unavailable", name: "CT1" });
  render(
    <MemoryRouter>
      <ContainerCard container={container} />
    </MemoryRouter>,
  );
  expect(screen.getByRole("link")).toHaveAttribute("href", "/containers/unavailable");
  expect(screen.queryByText("Web view unavailable")).not.toBeInTheDocument();
});

it("shows inventory metrics without reporting labels", () => {
  const container = create(ContainerSchema, { deviceIdentifier: "ct1", name: "CT1" });
  const inventory = create(InventoryItemSchema, {
    ref: { kind: EntityKind.CONTAINER, id: 1n },
    hashrateThs: 500,
    powerKw: 1000,
    coverage: {
      hashrate: { reporting: 47, expected: 48, topologyComplete: true },
      power: { reporting: 14, expected: 16, topologyComplete: false },
    },
  });
  render(
    <MemoryRouter>
      <ContainerCard container={container} inventory={inventory} />
    </MemoryRouter>,
  );
  expect(screen.getByText("500.0 TH/s")).toBeInTheDocument();
  expect(screen.getByText("1.0 MW")).toBeInTheDocument();
  expect(screen.queryByText(/reporting|topology incomplete/)).not.toBeInTheDocument();
});
