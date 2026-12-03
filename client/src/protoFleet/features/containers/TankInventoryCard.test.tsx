import { render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import userEvent from "@testing-library/user-event";
import TankInventoryCard from "./TankInventoryCard";
import { EquipmentCoverageSchema } from "@/protoFleet/api/generated/common/v1/equipment_coverage_pb";
import { EntityKind, InventoryItemSchema } from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";

vi.mock("@/protoFleet/store", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/protoFleet/store")>()),
  useTemperatureUnit: () => "C",
}));

const tank = () =>
  create(InventoryItemSchema, {
    ref: { kind: EntityKind.TANK, id: 1n },
    name: "CT1 T2",
    assetCount: 16n,
    hashrateThs: 7850,
    powerKw: 121.7,
    hashrateReportingCount: 15n,
    powerReportingCount: 15n,
    listStats: { hashingCount: 13, brokenCount: 1, offlineCount: 1, sleepingCount: 1 },
  });

it.each(["matching", "different", "board and meter"])(
  "shows module count and metrics without %s coverage labels",
  (coverage) => {
    const item = tank();
    if (coverage === "different") item.powerReportingCount = 14n;
    if (coverage === "board and meter") {
      item.coverage = create(EquipmentCoverageSchema, {
        hashrate: { reporting: 47, expected: 48, topologyComplete: true },
        power: { reporting: 14, expected: 16, topologyComplete: false },
      });
    }
    render(<TankInventoryCard item={item} onClick={() => {}} />);
    expect(screen.getByText("16 modules")).toBeInTheDocument();
    expect(screen.getByText("121.7 kW")).toBeInTheDocument();
    expect(screen.queryByText(/reporting|topology incomplete/)).not.toBeInTheDocument();
  },
);

it.each([
  [0n, "0 modules"],
  [1n, "1 module"],
] as const)("formats the inventory count %s as %s", (count, label) => {
  const item = tank();
  item.assetCount = count;
  item.hashrateReportingCount = 0n;
  item.powerReportingCount = 0n;
  render(<TankInventoryCard item={item} onClick={() => {}} />);
  expect(screen.getByText(label)).toBeInTheDocument();
  expect(screen.queryByText(/reporting/)).not.toBeInTheDocument();
});

it("keeps missing readings distinct from measured zero", () => {
  const item = tank();
  item.hashrateThs = undefined;
  item.powerKw = 0;
  render(<TankInventoryCard item={item} onClick={() => {}} />);
  expect(screen.getByText("—")).toBeInTheDocument();
  expect(screen.getByText("0.0 kW")).toBeInTheDocument();
  expect(screen.queryByText(/reporting/)).not.toBeInTheDocument();
});

it("keeps the action button separate from tank navigation", async () => {
  const onClick = vi.fn();
  const onAction = vi.fn();
  const user = userEvent.setup();
  render(<TankInventoryCard item={tank()} onClick={onClick} actions={<button onClick={onAction}>Actions</button>} />);
  await user.click(screen.getByRole("button", { name: "Actions" }));
  expect(onAction).toHaveBeenCalledOnce();
  expect(onClick).not.toHaveBeenCalled();
  const card = screen.getByTestId("tank-inventory-card");
  await user.click(within(card).getByRole("button", { name: /CT1 T2/ }));
  expect(onClick).toHaveBeenCalledOnce();
});
