import { render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { InventoryCell } from "./InventoryCell";
import { EntityKind, InventoryItemSchema } from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";

const preferences = vi.hoisted(() => ({ unit: "C" as "C" | "F" }));
vi.mock("@/protoFleet/store", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/protoFleet/store")>()),
  useTemperatureUnit: () => preferences.unit,
}));

it.each([
  ["C", 60.1, "60.1 °C"],
  ["F", 60.1, "140.2 °F"],
  ["C", 0, "0.0 °C"],
  ["C", undefined, "—"],
] as const)("shows one module mean in %s for %s", (unit, mean, expected) => {
  preferences.unit = unit;
  const item = create(InventoryItemSchema, {
    ref: { kind: EntityKind.MODULE, id: 1n },
    minTemperatureC: mean,
    maxTemperatureC: mean,
  });
  render(<InventoryCell item={item} column="temperature" />);
  expect(screen.getByText(expected)).toBeInTheDocument();
});

it("retains module-mean ranges for tanks", () => {
  preferences.unit = "C";
  const item = create(InventoryItemSchema, {
    ref: { kind: EntityKind.TANK, id: 1n },
    minTemperatureC: 59.2,
    maxTemperatureC: 61.3,
  });
  render(<InventoryCell item={item} column="temperature" />);
  expect(screen.getByText("59.2 °C – 61.3 °C")).toBeInTheDocument();
});

it("keeps partial board coverage beside the module mean", () => {
  preferences.unit = "C";
  const item = create(InventoryItemSchema, {
    ref: { kind: EntityKind.MODULE, id: 1n },
    minTemperatureC: 60.1,
    maxTemperatureC: 60.1,
    coverage: { temperature: { reporting: 2, expected: 3, topologyComplete: true } },
  });
  render(<InventoryCell item={item} column="temperature" />);
  expect(screen.getByText("60.1 °C")).toBeInTheDocument();
  expect(screen.getByText("2/3 boards reporting")).toBeInTheDocument();
});

it.each([
  [EntityKind.MODULE, "MAC address", "MAC address"],
  [EntityKind.MODULE, "", "—"],
  [EntityKind.MODULE, "rack-one", "rack-one"],
  [EntityKind.MODULE, "Mixed", "Mixed"],
  [EntityKind.TANK, "MAC address", "—"],
])("shows the module worker summary for %s (%s)", (kind, workerNameSummary, expected) => {
  const item = create(InventoryItemSchema, { ref: { kind, id: 1n }, workerNameSummary });
  render(<InventoryCell item={item} column="workerName" />);
  expect(screen.getByText(expected)).toBeInTheDocument();
});

it.each([
  [EntityKind.MODULE, "A moderately long container name T1 M12", "A moderately long container name", "T1 M12"],
  [EntityKind.TANK, "North yard CT1 T3", "North yard CT1", "T3"],
] as const)("keeps the position of a %s name visible when the container name truncates", (kind, name, start, end) => {
  render(<InventoryCell item={create(InventoryItemSchema, { ref: { kind, id: 1n }, name })} column="name" />);
  expect(screen.getByTitle(name)).toHaveTextContent(name);
  expect(screen.getByText(start)).toHaveClass("truncate");
  expect(screen.getByText(end)).toHaveClass("shrink-0");
});

it.each(["Spare PSU bay", "North T1 M2", "North T12 M1", "Row T2"])(
  "shows the current position of a module with the custom name %s",
  (name) => {
    const item = create(InventoryItemSchema, {
      ref: { kind: EntityKind.MODULE, id: 1n },
      name,
      tankPosition: 2,
      position: 1,
    });
    render(<InventoryCell item={item} column="name" />);
    expect(screen.getByText(name)).toHaveClass("truncate");
    expect(screen.getByText("T2 M1")).toHaveClass("shrink-0");
    expect(screen.getByTitle(`${name} (T2 M1)`)).toBeInTheDocument();
  },
);

it("shows the position one time in a generated module name", () => {
  const item = create(InventoryItemSchema, {
    ref: { kind: EntityKind.MODULE, id: 1n },
    name: "North yard T2 M1",
    tankPosition: 2,
    position: 1,
  });
  render(<InventoryCell item={item} column="name" />);
  expect(screen.getByTitle("North yard T2 M1").textContent).toBe("North yard T2 M1");
});

it("does not split a name that is not a tank or module position", () => {
  const item = create(InventoryItemSchema, { ref: { kind: EntityKind.CONTAINER, id: 1n }, name: "Depot T1" });
  render(<InventoryCell item={item} column="name" />);
  expect(screen.getByText("Depot T1")).toHaveClass("truncate");
});
