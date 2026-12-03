import { ReactNode } from "react";
import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";

import DeviceSetList from "./DeviceSetList";
import type { DeviceSetListItem } from "./DeviceSetList";
import { DeviceSetSchema, DeviceSetStatsSchema } from "@/protoFleet/api/generated/device_set/v1/device_set_pb";
import type { DeviceSet, DeviceSetStats } from "@/protoFleet/api/generated/device_set/v1/device_set_pb";
import { EntityKind, InventoryItemSchema } from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";
import NoFilterResultsEmptyState from "@/protoFleet/components/NoFilterResultsEmptyState";

vi.mock("recharts", () => ({
  ResponsiveContainer: ({ children }: { children: ReactNode }) => (
    <div data-testid="recharts-responsive-container">{children}</div>
  ),
  LineChart: ({ children }: { children: ReactNode }) => <div data-testid="recharts-line-chart">{children}</div>,
  ReferenceLine: () => <div data-testid="recharts-reference-line" />,
  Line: () => <div data-testid="recharts-line" />,
  XAxis: () => <div data-testid="recharts-xaxis" />,
  YAxis: () => <div data-testid="recharts-yaxis" />,
}));

const createMockDeviceSet = (id: bigint, label: string): DeviceSet =>
  create(DeviceSetSchema, {
    id,
    label,
    deviceCount: 5,
    typeDetails: { case: "groupInfo", value: {} },
  });

const createMockStats = (deviceSetId: bigint): DeviceSetStats =>
  create(DeviceSetStatsSchema, {
    deviceSetId,
    deviceCount: 5,
    reportingCount: 5,
    totalHashrateThs: 100,
    avgEfficiencyJth: 25,
    totalPowerKw: 10,
    minTemperatureC: 30,
    maxTemperatureC: 60,
    hashingCount: 4,
    brokenCount: 1,
    offlineCount: 0,
    sleepingCount: 0,
    hashrateReportingCount: 5,
    efficiencyReportingCount: 5,
    powerReportingCount: 5,
    temperatureReportingCount: 5,
  });

const defaultProps = {
  renderName: (item: DeviceSetListItem) => <span>{item.deviceSet.label}</span>,
  renderMiners: (item: DeviceSetListItem) => <span>{item.deviceSet.deviceCount}</span>,
  currentSort: { field: "name" as const, direction: "asc" as const },
  onSort: vi.fn(),
  itemName: { singular: "group", plural: "groups" },
};

describe("DeviceSetList", () => {
  it("keeps mixed server order and excludes tanks from rack selection", () => {
    const rack = createMockDeviceSet(1n, "A rack");
    const tank = create(InventoryItemSchema, {
      ref: { kind: EntityKind.TANK, id: 1n },
      name: "Z tank",
      assetCount: 3n,
    });
    const onSelectedIdsChange = vi.fn();
    const onTankClick = vi.fn();
    render(
      <DeviceSetList
        {...defaultProps}
        deviceSets={[rack]}
        statsMap={new Map()}
        inventoryItems={[
          tank,
          create(InventoryItemSchema, {
            ref: { kind: EntityKind.RACK, id: 1n },
            details: { case: "rack", value: rack },
          }),
        ]}
        selectedIds={[]}
        onSelectedIdsChange={onSelectedIdsChange}
        onTankClick={onTankClick}
      />,
    );
    const body = screen.getByTestId("list-body");
    expect(body.textContent!.indexOf("Z tank")).toBeLessThan(body.textContent!.indexOf("A rack"));
    expect(body.querySelectorAll('input[type="checkbox"]:not(:disabled)')).toHaveLength(1);
    expect(body.querySelectorAll('input[type="checkbox"]:disabled')).toHaveLength(1);
    fireEvent.click(body.querySelector('input[type="checkbox"]:not(:disabled)')!);
    expect(onSelectedIdsChange).toHaveBeenCalledWith(["1"]);
    fireEvent.click(screen.getByText("Z tank"));
    expect(onTankClick).toHaveBeenCalledWith(tank);
  });

  it("keeps tank selection separate when a rack has the same numeric ID", () => {
    const rack = createMockDeviceSet(1n, "A rack");
    const tank = create(InventoryItemSchema, { ref: { kind: EntityKind.TANK, id: 1n }, name: "Tank 1" });
    const selectRack = vi.fn();
    const selectTank = vi.fn();
    render(
      <DeviceSetList
        {...defaultProps}
        deviceSets={[rack]}
        statsMap={new Map()}
        inventoryItems={[
          tank,
          create(InventoryItemSchema, {
            ref: { kind: EntityKind.RACK, id: 1n },
            details: { case: "rack", value: rack },
          }),
        ]}
        selectedIds={[]}
        onSelectedIdsChange={selectRack}
        selectedTankIds={[]}
        onSelectedTankIdsChange={selectTank}
      />,
    );
    const body = screen.getByTestId("list-body");
    fireEvent.click(body.querySelector('input[type="checkbox"]')!);
    expect(selectTank).toHaveBeenCalledWith(["1"]);
    expect(selectRack).toHaveBeenCalledWith([]);
  });

  it("includes tanks in the pagination range", () => {
    const tanks = Array.from({ length: 10 }, (_, i) =>
      create(InventoryItemSchema, {
        ref: { kind: EntityKind.TANK, id: BigInt(i + 1) },
        name: `Tank ${i + 1}`,
      }),
    );
    render(
      <DeviceSetList
        {...defaultProps}
        deviceSets={[]}
        inventoryItems={tanks}
        statsMap={new Map()}
        total={10}
        itemName={{ singular: "equipment group", plural: "equipment groups" }}
      />,
    );
    expect(screen.getByText("Showing 1–10 of 10 equipment groups")).toBeInTheDocument();
  });

  it("uses descending sort when the issues header is selected", () => {
    const deviceSet = createMockDeviceSet(1n, "Group A");
    const stats = createMockStats(1n);
    const onSort = vi.fn();

    render(
      <DeviceSetList {...defaultProps} deviceSets={[deviceSet]} statsMap={new Map([[1n, stats]])} onSort={onSort} />,
    );

    fireEvent.click(screen.getByRole("button", { name: "Issues" }));
    expect(onSort).toHaveBeenCalledWith("issues", "desc");
  });

  it("shows partial rack metrics without reporting indicators", () => {
    const deviceSet = createMockDeviceSet(1n, "Group A");
    const stats = { ...createMockStats(1n), efficiencyReportingCount: 3, powerReportingCount: 3 };
    render(<DeviceSetList {...defaultProps} deviceSets={[deviceSet]} statsMap={new Map([[1n, stats]])} />);
    expect(screen.getByText("25.0 J/TH")).toBeInTheDocument();
    expect(screen.getByText("10.0 kW")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /reporting/ })).not.toBeInTheDocument();
    expect(screen.getByTestId("list-body")).not.toHaveTextContent(/reporting/);
  });

  it("shows controlled row checkboxes when selection props are supplied", () => {
    const deviceSet = createMockDeviceSet(7n, "Rack A");
    const stats = createMockStats(7n);
    const onSelectedIdsChange = vi.fn();

    render(
      <DeviceSetList
        {...defaultProps}
        deviceSets={[deviceSet]}
        statsMap={new Map([[7n, stats]])}
        selectedIds={[]}
        onSelectedIdsChange={onSelectedIdsChange}
      />,
    );

    const checkbox = screen.getByTestId("list-body").querySelector("input[type='checkbox']") as HTMLInputElement;
    fireEvent.click(checkbox);

    expect(onSelectedIdsChange).toHaveBeenCalledWith(["7"]);
  });

  describe("emptyStateRow prop", () => {
    it("renders empty state row when items are empty and emptyStateRow is provided", () => {
      render(
        <DeviceSetList
          {...defaultProps}
          deviceSets={[]}
          statsMap={new Map()}
          emptyStateRow={<div>No matching items</div>}
        />,
      );

      expect(screen.getByTestId("list-empty-row")).toBeInTheDocument();
      expect(screen.getByText("No matching items")).toBeInTheDocument();
    });

    it("does not render empty state row when items are present", () => {
      const deviceSet = createMockDeviceSet(1n, "Group A");
      const stats = createMockStats(1n);

      render(
        <DeviceSetList
          {...defaultProps}
          deviceSets={[deviceSet]}
          statsMap={new Map([[1n, stats]])}
          emptyStateRow={<div>No matching items</div>}
        />,
      );

      expect(screen.queryByTestId("list-empty-row")).not.toBeInTheDocument();
      expect(screen.getByText("Group A")).toBeInTheDocument();
    });

    it("does not render empty state row when items are empty and emptyStateRow is undefined", () => {
      render(<DeviceSetList {...defaultProps} deviceSets={[]} statsMap={new Map()} />);

      expect(screen.queryByTestId("list-empty-row")).not.toBeInTheDocument();
    });

    it("keeps column headers visible when showing empty state row", () => {
      render(
        <DeviceSetList
          {...defaultProps}
          deviceSets={[]}
          statsMap={new Map()}
          emptyStateRow={<div>No matching items</div>}
        />,
      );

      expect(screen.getByTestId("list-header")).toBeInTheDocument();
      expect(screen.getByText("Name")).toBeInTheDocument();
    });
  });

  describe("no results empty state content", () => {
    const renderEmptyState = (onClearFilters: () => void) => (
      <NoFilterResultsEmptyState hasActiveFilters onClearFilters={onClearFilters} />
    );

    it("renders the heading, the description and a 'Clear all filters' button that calls the handler", () => {
      const handleClearFilters = vi.fn();

      render(
        <DeviceSetList
          {...defaultProps}
          deviceSets={[]}
          statsMap={new Map()}
          emptyStateRow={renderEmptyState(handleClearFilters)}
        />,
      );

      expect(screen.getByText("No results")).toBeInTheDocument();
      expect(screen.getByText("Try adjusting or clearing your filters.")).toBeInTheDocument();
      expect(screen.getByTestId("clear-all-filters-button")).toBeInTheDocument();
      expect(screen.getByText("Clear all filters")).toBeInTheDocument();

      fireEvent.click(screen.getByTestId("clear-all-filters-button"));
      expect(handleClearFilters).toHaveBeenCalledTimes(1);
    });
  });

  describe("pagination visibility with empty state", () => {
    it("does not render pagination when items are empty and empty state is shown", () => {
      render(
        <DeviceSetList
          {...defaultProps}
          deviceSets={[]}
          statsMap={new Map()}
          total={0}
          emptyStateRow={<div>No results</div>}
        />,
      );

      expect(screen.queryByLabelText("Previous page")).not.toBeInTheDocument();
      expect(screen.queryByLabelText("Next page")).not.toBeInTheDocument();
    });
  });
});

it("omits coverage from tank rows with partial metrics", () => {
  const tank = create(InventoryItemSchema, {
    ref: { kind: EntityKind.TANK, id: 42n },
    name: "Partial inventory",
    deviceIdentifier: "42",
    hashrateThs: 600,
    powerKw: 18,
    efficiencyJth: 30,
    minTemperatureC: 62,
    maxTemperatureC: 62,
    coverage: {
      hashrate: { reporting: 2, expected: 3, topologyComplete: true },
      power: { reporting: 2, expected: 3, topologyComplete: true },
      temperature: { reporting: 2, expected: 3, topologyComplete: true },
    },
  });
  render(<DeviceSetList {...defaultProps} deviceSets={[]} statsMap={new Map()} inventoryItems={[tank]} />);
  expect(screen.getByTestId("list-body")).toHaveTextContent(/600/);
  expect(screen.getByTestId("list-body")).toHaveTextContent(/30/);
  expect(screen.getByTestId("list-body")).not.toHaveTextContent(/reporting|coverage/i);
  expect(screen.queryByRole("button", { name: /reporting|coverage/i })).not.toBeInTheDocument();
});
