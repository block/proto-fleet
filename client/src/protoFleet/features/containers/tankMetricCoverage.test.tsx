import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { InventoryCell } from "./InventoryCell";
import { EquipmentCoverageSchema } from "@/protoFleet/api/generated/common/v1/equipment_coverage_pb";
import { EntityKind, InventoryItemSchema } from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";
vi.mock("@/protoFleet/store", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/protoFleet/store")>()),
  useTemperatureUnit: () => "C",
}));
function tankFixture() {
  return create(InventoryItemSchema, {
    ref: { kind: EntityKind.TANK, id: 81n },
    position: 1,
    ancestors: [{ kind: EntityKind.CONTAINER, id: 7n }],
    assetCount: 2n,
    hashrateThs: 1200,
    hashrateReportingCount: 2n,
    powerKw: 18,
    powerReportingCount: 1n,
    efficiencyJth: 30,
    minTemperatureC: 60,
    maxTemperatureC: 70,
    listStats: { temperatureReportingCount: 2, efficiencyReportingCount: 1 },
  });
}
it.each(["hashrate", "power", "temperature", "efficiency"])(
  "shows metric-specific inventory coverage for %s",
  (column) => {
    const item = tankFixture();
    render(<InventoryCell item={item} column={column} />);
    if (column === "power" || column === "efficiency")
      expect(screen.getByText("1/2 modules reporting")).toBeInTheDocument();
    else expect(screen.queryByText(/reporting/)).not.toBeInTheDocument();
  },
);
it("does not attach coverage to unavailable metrics", () => {
  const item = tankFixture();
  item.powerKw = undefined;
  item.powerReportingCount = 0n;
  render(<InventoryCell item={item} column="power" />);
  expect(screen.getByText("—")).toBeInTheDocument();
  expect(screen.queryByText(/reporting/)).not.toBeInTheDocument();
});

describe.each([
  [EntityKind.TANK, "hashrate", "hashrate", "boards"],
  [EntityKind.TANK, "power", "power", "meters"],
  [EntityKind.TANK, "temperature", "temperature", "modules"],
  [EntityKind.TANK, "efficiency", "hashrate", "boards"],
  [EntityKind.MODULE, "temperature", "temperature", "boards"],
  [EntityKind.CONTAINER, "temperature", "temperature", "modules"],
] as const)("coverage-backed subtitle for kind %s, %s", (kind, column, source, unit) => {
  it.each(["complete", "partial", "topology incomplete"] as const)("renders %s coverage", (state) => {
    const item = tankFixture();
    item.ref!.kind = kind;
    item.coverage = create(EquipmentCoverageSchema, {
      hashrate: { reporting: 9, expected: 9, topologyComplete: true },
      power: { reporting: 1, expected: 1, topologyComplete: true },
      temperature: { reporting: 9, expected: 9, topologyComplete: true },
    });
    const evidence = item.coverage[source]!;
    evidence.reporting = state === "complete" ? 2 : 1;
    evidence.expected = 2;
    evidence.topologyComplete = state !== "topology incomplete";
    render(<InventoryCell item={item} column={column} />);
    if (state === "complete") {
      expect(screen.queryByText(/reporting/)).not.toBeInTheDocument();
    } else {
      expect(
        screen.getByText(
          state === "partial" ? `1/2 ${unit} reporting` : `1 ${unit.slice(0, -1)} reporting · topology incomplete`,
        ),
      ).toBeInTheDocument();
    }
  });
});
