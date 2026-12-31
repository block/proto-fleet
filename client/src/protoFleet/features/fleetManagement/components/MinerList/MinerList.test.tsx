import { useLayoutEffect, useRef } from "react";
import { BrowserRouter, MemoryRouter, useLocation, useNavigate } from "react-router-dom";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import userEvent from "@testing-library/user-event";

import MinerList from "./MinerList";
import { getMinerTableColumnPreferencesStorageKey } from "./minerTableColumnPreferences";
import useMinerTableColumnPreferences from "./useMinerTableColumnPreferences";
import { fleetInventoryClient } from "@/protoFleet/api/clients";
import {
  EntityKind,
  GetModuleHashboardsResponseSchema,
  InventoryItemSchema,
} from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";
import {
  type MinerStateSnapshot,
  MinerStateSnapshotSchema,
  PairingStatus,
} from "@/protoFleet/api/generated/fleetmanagement/v1/fleetmanagement_pb";
import { DeviceStatus } from "@/protoFleet/api/generated/telemetry/v1/telemetry_pb";
import type { EmbeddedViewRouteState } from "@/protoFleet/components/EmbeddedDeviceWrapper/routeState";
import { useFleetStore } from "@/protoFleet/store";

const { mockMinerListActionBar } = vi.hoisted(() => ({
  mockMinerListActionBar: vi.fn(
    ({
      selectedKeys,
      selectionMode,
      totalCount,
      filtersActive,
      selectionIncludesUnauthenticatedMiner,
      onSelectAll,
      onSelectNone,
    }: {
      selectedKeys: string[];
      selectionMode: string;
      totalCount?: number;
      filtersActive?: boolean;
      selectionIncludesUnauthenticatedMiner?: boolean;
      onSelectAll?: () => void;
      onSelectNone?: () => void;
      onRefetchMiners?: () => void;
    }) => {
      const selectedMiners = selectedKeys.map((key) => (key.startsWith("miner:") ? key.slice("miner:".length) : key));
      if (selectionMode === "none" && selectedMiners.length === 0) {
        return null;
      }

      return (
        <div data-testid="mock-miner-list-action-bar">
          <span data-testid="mock-miner-list-selection-mode">{selectionMode}</span>
          <span data-testid="mock-miner-list-selected-miners">{selectedMiners.join(",")}</span>
          <span data-testid="mock-miner-list-selection-count">
            {selectionMode === "all" ? (totalCount ?? selectedMiners.length) : selectedMiners.length}
          </span>
          <span data-testid="mock-miner-list-selection-includes-unauth">
            {String(Boolean(selectionIncludesUnauthenticatedMiner))}
          </span>
          <span data-testid="mock-miner-list-filters-active">{String(Boolean(filtersActive))}</span>
          {onSelectAll ? (
            <button type="button" data-testid="mock-action-bar-select-all" onClick={onSelectAll}>
              Select all
            </button>
          ) : null}
          {onSelectNone ? (
            <button type="button" data-testid="mock-action-bar-select-none" onClick={onSelectNone}>
              Select none
            </button>
          ) : null}
        </div>
      );
    },
  ),
}));

vi.mock("./MinerListActionBar", () => ({
  default: mockMinerListActionBar,
}));

// useMinerActions (used by SingleMinerActionsMenu/MinerActionsMenu in column
// config) imports batch operation hooks from the store that were removed during
// the fleet slice refactor. Mock the hook so tests don't crash.
// MinerActionsMenu components import hooks from the removed fleet store slice.
// Mock the entire menu components so they don't render real action menus.
vi.mock("@/protoFleet/features/fleetManagement/components/MinerActionsMenu", () => ({
  default: () => null,
}));
vi.mock("@/protoFleet/features/fleetManagement/components/MinerActionsMenu/SingleMinerActionsMenu", () => ({
  default: () => null,
}));

vi.mock("../MinerFirmwareHistoryModal/MinerFirmwareHistoryModal", () => ({
  default: ({
    deviceIdentifier,
    minerName,
    onClose,
  }: {
    deviceIdentifier: string;
    minerName: string;
    onClose: () => void;
  }) => (
    <div role="dialog" aria-label="Firmware update history">
      <span>{deviceIdentifier}</span>
      <span>{minerName}</span>
      <button type="button" onClick={onClose}>
        Close history
      </button>
    </div>
  ),
}));

const mockGetActiveBatches = vi.fn(() => []);

const installLocalStorageMock = () => {
  const storage = new Map<string, string>();
  const localStorageMock: Storage = {
    get length() {
      return storage.size;
    },
    clear: () => storage.clear(),
    getItem: (key) => storage.get(key) ?? null,
    key: (index) => Array.from(storage.keys())[index] ?? null,
    removeItem: (key) => {
      storage.delete(key);
    },
    setItem: (key, value) => {
      storage.set(key, value);
    },
  };

  Object.defineProperty(globalThis, "localStorage", {
    configurable: true,
    value: localStorageMock,
  });
};

if (typeof globalThis.localStorage === "undefined") {
  installLocalStorageMock();
}

const createMinerSnapshot = (deviceIdentifier: string, pairingStatus = PairingStatus.PAIRED): MinerStateSnapshot =>
  create(MinerStateSnapshotSchema, {
    deviceIdentifier,
    name: deviceIdentifier,
    macAddress: "",
    ipAddress: "",
    deviceStatus: DeviceStatus.ONLINE,
    pairingStatus,
    hashrate: [],
    efficiency: [],
    powerUsage: [],
    temperature: [],
    url: "",
    model: "",
    firmwareVersion: "",
    embeddedWebViewAvailable: false,
  });

/** Auto-generates miners map from minerIds when miners prop is not provided. */
const autoMiners = (minerIds: string[]): Record<string, MinerStateSnapshot> =>
  Object.fromEntries(minerIds.map((id) => [id, createMinerSnapshot(id)]));

const renderMinerList = (
  props: Omit<Parameters<typeof MinerList>[0], "miners" | "errorsByDevice" | "errorsLoaded" | "getActiveBatches"> &
    Partial<Pick<Parameters<typeof MinerList>[0], "miners" | "errorsByDevice" | "errorsLoaded" | "getActiveBatches">>,
  initialEntries?: string[],
) => {
  const Router = initialEntries ? MemoryRouter : BrowserRouter;
  const routerProps = initialEntries ? { initialEntries } : {};
  const fullProps = {
    errorsByDevice: {} as Record<string, never[]>,
    errorsLoaded: true,
    getActiveBatches: mockGetActiveBatches,
    ...props,
    miners: props.miners ?? autoMiners(props.minerIds ?? []),
  };

  return render(
    <Router {...routerProps}>
      <MinerList {...fullProps} />
      <PathDisplay />
      <RouteStateDisplay />
    </Router>,
  );
};

const LocationDisplay = () => {
  const location = useLocation();

  return <div data-testid="location-display">{location.search}</div>;
};

const PathDisplay = () => {
  const location = useLocation();

  return <div data-testid="path-display">{`${location.pathname}${location.search}`}</div>;
};

const RouteStateDisplay = () => {
  const location = useLocation();
  const metadata = (location.state as EmbeddedViewRouteState | undefined)?.singleMinerMetadata;

  return (
    <div>
      <div data-testid="route-state-miner-name">{metadata?.minerName ?? ""}</div>
      <div data-testid="route-state-ip-address">{metadata?.ipAddress ?? ""}</div>
      <div data-testid="route-state-mac-address">{metadata?.macAddress ?? ""}</div>
      <div data-testid="route-state-firmware-version">{metadata?.firmwareVersion ?? ""}</div>
    </div>
  );
};

const isModelColumnVisible = (preferences: { columns: { id: string; visible: boolean }[] }) =>
  preferences.columns.find((column) => column.id === "model")?.visible ?? false;

const PreferenceStorageKeyProbe = ({ username }: { username: string }) => {
  const { preferences, setPreferences } = useMinerTableColumnPreferences(username);
  const previousUsername = useRef(username);

  useLayoutEffect(() => {
    if (previousUsername.current === username) {
      return;
    }

    previousUsername.current = username;
    setPreferences(preferences);
  }, [preferences, setPreferences, username]);

  return <div data-testid="preference-probe-model-visible">{String(isModelColumnVisible(preferences))}</div>;
};

describe("MinerList", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    window.history.pushState({}, "", "/");
    localStorage.clear();
    useFleetStore.setState((state) => ({
      auth: {
        ...state.auth,
        username: "",
        permissions: [],
      },
    }));
  });

  it("omits coverage from module rows with partial metrics", () => {
    const module = create(InventoryItemSchema, {
      ref: { kind: EntityKind.MODULE, id: 42n },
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
    renderMinerList({ onAddMiners: vi.fn(), minerIds: [], totalMiners: 1, inventoryItems: [module] });
    expect(screen.getByTestId("list-body")).toHaveTextContent(/600/);
    expect(screen.getByTestId("list-body")).toHaveTextContent(/30/);
    expect(screen.getByTestId("list-body")).not.toHaveTextContent(/reporting|coverage/i);
    expect(screen.queryByRole("button", { name: /reporting|coverage/i })).not.toBeInTheDocument();
  });

  it.each([
    [true, "/miners/ct1/module/2/5"],
    [false, "/fleet/miners"],
  ])("opens the embedded module view only when it is available (%s)", (embeddedWebViewAvailable, path) => {
    renderMinerList(
      {
        onAddMiners: vi.fn(),
        minerIds: [],
        totalMiners: 1,
        inventoryItems: [
          create(InventoryItemSchema, {
            ref: { kind: EntityKind.MODULE, id: 91n },
            name: "CT1 module",
            deviceIdentifier: "ct1",
            ancestors: [{ kind: EntityKind.TANK, id: 81n }],
            tankPosition: 2,
            position: 5,
            embeddedWebViewAvailable,
          }),
        ],
      },
      ["/fleet/miners"],
    );
    fireEvent.click(screen.getByText("CT1 module"));
    expect(screen.getByTestId("path-display")).toHaveTextContent(path);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("keeps modules in server order and selects exact module and miner identities", () => {
    const miner = createMinerSnapshot("A miner");
    renderMinerList({
      onAddMiners: vi.fn(),
      onExportCsv: vi.fn(),
      minerIds: ["A miner"],
      miners: { "A miner": miner },
      totalMiners: 2,
      inventoryMinerCount: 1,
      inventoryItems: [
        create(InventoryItemSchema, { ref: { kind: EntityKind.MODULE, id: 1n }, name: "Z module", hashrateThs: 300 }),
        create(InventoryItemSchema, {
          ref: { kind: EntityKind.MINER, id: 1n },
          deviceIdentifier: "A miner",
          details: { case: "miner", value: miner },
        }),
      ],
    });
    const body = screen.getByTestId("list-body");
    expect(body.textContent!.indexOf("Z module")).toBeLessThan(body.textContent!.indexOf("A miner"));
    expect(body.querySelectorAll('input[type="checkbox"]:not(:disabled)')).toHaveLength(2);
    expect(body.querySelectorAll('input[type="checkbox"]:disabled')).toHaveLength(0);
    fireEvent.click(body.querySelector('input[type="checkbox"]:not(:disabled)')!);
    expect(screen.getByTestId("mock-miner-list-selected-miners")).toHaveTextContent("module:1");
    expect(screen.getByTestId("mock-miner-list-selected-miners")).not.toHaveTextContent("A miner");
    expect(screen.getByTestId("mock-miner-list-selection-count")).toHaveTextContent("1");
    expect(screen.getByRole("button", { name: "Export miners CSV" })).toBeInTheDocument();
  });

  it.each([false, true])("removes vanished modules from the selection after refresh (mixed: %s)", (mixed) => {
    const miner = createMinerSnapshot("miner-a");
    const module = create(InventoryItemSchema, { ref: { kind: EntityKind.MODULE, id: 1n }, name: "Module" });
    const minerItem = create(InventoryItemSchema, {
      ref: { kind: EntityKind.MINER, id: 2n },
      deviceIdentifier: miner.deviceIdentifier,
      details: { case: "miner", value: miner },
    });
    const props = {
      onAddMiners: vi.fn(),
      minerIds: mixed ? [miner.deviceIdentifier] : [],
      miners: mixed ? { [miner.deviceIdentifier]: miner } : {},
      errorsByDevice: {},
      errorsLoaded: true,
      getActiveBatches: mockGetActiveBatches,
    };
    const view = (includeModule: boolean) => (
      <BrowserRouter>
        <MinerList {...props} inventoryItems={[...(includeModule ? [module] : []), ...(mixed ? [minerItem] : [])]} />
      </BrowserRouter>
    );
    const { rerender } = render(view(true));
    fireEvent.click(screen.getByRole("checkbox", { name: "Select module:1" }));
    fireEvent.click(screen.getByTestId("mock-action-bar-select-all"));
    expect(screen.getByTestId("mock-miner-list-selection-count")).toHaveTextContent(mixed ? "2" : "1");

    rerender(view(false));
    if (mixed) {
      expect(screen.getByTestId("mock-miner-list-selection-count")).toHaveTextContent("1");
      expect(mockMinerListActionBar).toHaveBeenLastCalledWith(
        expect.objectContaining({ selectedKeys: ["miner:miner-a"], modules: [], selectionMode: "subset" }),
        undefined,
      );
    } else {
      expect(screen.queryByTestId("mock-miner-list-action-bar")).not.toBeInTheDocument();
    }

    rerender(view(true));
    expect(screen.getByRole("checkbox", { name: "Select module:1" })).not.toBeChecked();
  });

  it("keeps a module and a miner with a module-like identifier independently selectable", () => {
    const miner = createMinerSnapshot("module:1", PairingStatus.AUTHENTICATION_NEEDED);
    const module = create(InventoryItemSchema, { ref: { kind: EntityKind.MODULE, id: 1n }, name: "Module" });
    const itemRef = vi.fn();
    renderMinerList({
      onAddMiners: vi.fn(),
      minerIds: [miner.deviceIdentifier],
      miners: { [miner.deviceIdentifier]: miner },
      itemRef,
      inventoryItems: [
        module,
        create(InventoryItemSchema, {
          ref: { kind: EntityKind.MINER, id: 2n },
          deviceIdentifier: miner.deviceIdentifier,
          details: { case: "miner", value: miner },
        }),
      ],
    });
    const moduleCheckbox = screen.getByRole("checkbox", { name: "Select module:1" });
    const minerCheckbox = screen.getByRole("checkbox", { name: "Select miner:module:1" });
    expect(itemRef).toHaveBeenCalledWith("module:1", expect.any(HTMLTableRowElement));
    expect(itemRef).not.toHaveBeenCalledWith("miner:module:1", expect.anything());

    fireEvent.click(moduleCheckbox);
    expect(moduleCheckbox).toBeChecked();
    expect(minerCheckbox).not.toBeChecked();
    expect(mockMinerListActionBar).toHaveBeenLastCalledWith(
      expect.objectContaining({
        selectedKeys: ["module:1"],
        modules: [module],
        selectionIncludesUnauthenticatedMiner: false,
      }),
      undefined,
    );

    fireEvent.click(minerCheckbox);
    expect(moduleCheckbox).toBeChecked();
    expect(minerCheckbox).toBeChecked();
    expect(mockMinerListActionBar).toHaveBeenLastCalledWith(
      expect.objectContaining({
        selectedKeys: ["module:1", "miner:module:1"],
        modules: [module],
        selectionIncludesUnauthenticatedMiner: true,
      }),
      undefined,
    );

    fireEvent.click(moduleCheckbox);
    expect(moduleCheckbox).not.toBeChecked();
    expect(minerCheckbox).toBeChecked();
    expect(mockMinerListActionBar).toHaveBeenLastCalledWith(
      expect.objectContaining({
        selectedKeys: ["miner:module:1"],
        modules: [],
        selectionIncludesUnauthenticatedMiner: true,
      }),
      undefined,
    );

    fireEvent.click(screen.getByTestId("mock-action-bar-select-all"));
    expect(moduleCheckbox).toBeChecked();
    expect(minerCheckbox).toBeChecked();
    expect(screen.getByTestId("mock-miner-list-selection-count")).toHaveTextContent("2");
  });

  it.each([false, true])("keeps Select all page scoped when modules are present (mixed: %s)", (mixed) => {
    const miner = createMinerSnapshot("miner-a");
    const module = create(InventoryItemSchema, { ref: { kind: EntityKind.MODULE, id: 1n }, name: "Module" });
    renderMinerList({
      onAddMiners: vi.fn(),
      minerIds: mixed ? ["miner-a"] : [],
      miners: mixed ? { "miner-a": miner } : {},
      totalMiners: 200,
      inventoryMinerCount: mixed ? 100 : 0,
      inventoryItems: mixed
        ? [
            module,
            create(InventoryItemSchema, {
              ref: { kind: EntityKind.MINER, id: 2n },
              deviceIdentifier: "miner-a",
              details: { case: "miner", value: miner },
            }),
          ]
        : [module],
    });
    fireEvent.click(screen.getByTestId("list-body").querySelector('input[type="checkbox"]')!);
    fireEvent.click(screen.getByTestId("mock-action-bar-select-all"));

    expect(screen.getByTestId("mock-miner-list-selection-mode")).toHaveTextContent("subset");
    expect(screen.getByTestId("mock-miner-list-selection-count")).toHaveTextContent(mixed ? "2" : "1");
    expect(screen.getByTestId("mock-miner-list-selected-miners")).toHaveTextContent(
      mixed ? "module:1,miner-a" : "module:1",
    );
    expect(mockMinerListActionBar).toHaveBeenLastCalledWith(
      expect.objectContaining({ selectAllOnPage: true, selectionMode: "subset", modules: [module] }),
      undefined,
    );
  });

  it("preserves all-miner scope when polling introduces module rows", () => {
    const miner = createMinerSnapshot("miner-a");
    const minerItem = create(InventoryItemSchema, {
      ref: { kind: EntityKind.MINER, id: 1n },
      deviceIdentifier: "miner-a",
      details: { case: "miner", value: miner },
    });
    const module = create(InventoryItemSchema, { ref: { kind: EntityKind.MODULE, id: 2n }, name: "Module" });
    const view = (withModule: boolean) => (
      <BrowserRouter>
        <MinerList
          miners={{ "miner-a": miner }}
          minerIds={["miner-a"]}
          errorsByDevice={{}}
          errorsLoaded
          getActiveBatches={mockGetActiveBatches}
          onAddMiners={vi.fn()}
          totalMiners={withModule ? 101 : 100}
          inventoryMinerCount={100}
          inventoryItems={withModule ? [minerItem, module] : [minerItem]}
        />
      </BrowserRouter>
    );
    const { rerender } = render(view(false));
    fireEvent.click(screen.getByRole("checkbox", { name: "Select miner:miner-a" }));
    fireEvent.click(screen.getByTestId("mock-action-bar-select-all"));
    expect(screen.getByTestId("mock-miner-list-selection-mode")).toHaveTextContent("all");
    rerender(view(true));
    expect(screen.getByTestId("mock-miner-list-selection-mode")).toHaveTextContent("all");
    fireEvent.click(screen.getByTestId("mock-action-bar-select-all"));
    expect(screen.getByRole("checkbox", { name: "Select module:2" })).not.toBeChecked();
    expect(screen.getByRole("checkbox", { name: "Select module:2" })).toBeDisabled();
    expect(mockMinerListActionBar).toHaveBeenLastCalledWith(
      expect.objectContaining({ selectionMode: "all", selectAllOnPage: false, modules: [], totalCount: 100 }),
      undefined,
    );
  });

  it("keeps an action's refresh callback alive while the list body is loading", () => {
    const refresh = vi.fn();
    const miner = createMinerSnapshot("miner-a");
    const view = (loading: boolean) => (
      <BrowserRouter>
        <MinerList
          miners={{ "miner-a": miner }}
          minerIds={["miner-a"]}
          onAddMiners={vi.fn()}
          totalMiners={1}
          onRefetchMiners={refresh}
          loading={loading}
          errorsByDevice={{}}
          errorsLoaded
          getActiveBatches={mockGetActiveBatches}
        />
      </BrowserRouter>
    );
    const { rerender } = render(view(false));
    fireEvent.click(screen.getByRole("checkbox", { name: "Select miner:miner-a" }));
    const complete = mockMinerListActionBar.mock.lastCall![0].onRefetchMiners;
    rerender(view(true));
    complete?.();
    expect(refresh).toHaveBeenCalledOnce();
  });

  it("keeps Select all page scoped when modules are only on other pages", () => {
    const miner = createMinerSnapshot("miner-a");
    renderMinerList({
      onAddMiners: vi.fn(),
      minerIds: ["miner-a"],
      miners: { "miner-a": miner },
      totalMiners: 200,
      inventoryMinerCount: 100,
      inventoryItems: [
        create(InventoryItemSchema, {
          ref: { kind: EntityKind.MINER, id: 1n },
          deviceIdentifier: "miner-a",
          details: { case: "miner", value: miner },
        }),
      ],
    });
    fireEvent.click(screen.getByTestId("list-body").querySelector('input[type="checkbox"]')!);
    fireEvent.click(screen.getByTestId("mock-action-bar-select-all"));

    expect(screen.getByTestId("mock-miner-list-selection-mode")).toHaveTextContent("subset");
    expect(screen.getByTestId("mock-miner-list-selection-count")).toHaveTextContent("1");
    expect(screen.getByTestId("mock-miner-list-selected-miners")).toHaveTextContent("miner-a");
    expect(mockMinerListActionBar).toHaveBeenLastCalledWith(
      expect.objectContaining({ selectAllOnPage: true, selectionMode: "subset", modules: [] }),
      undefined,
    );
  });

  it("expands board matches without selecting parents and respects collapse until the search changes", async () => {
    const user = userEvent.setup();
    const fetch = vi.spyOn(fleetInventoryClient, "getModuleHashboards").mockResolvedValue(
      create(GetModuleHashboardsResponseSchema, {
        modules: [
          {
            moduleId: 7n,
            slots: [11n, 12n, 99n].map((installationId, index) => ({
              position: index + 1,
              occupancy: "occupied",
              board: { installationId, serial: "duplicate" },
            })),
          },
        ],
      }),
    );
    const view = (matches: bigint[]) => (
      <MemoryRouter initialEntries={["/?search=duplicate"]}>
        <MinerList
          minerIds={[]}
          miners={{}}
          errorsByDevice={{}}
          errorsLoaded
          getActiveBatches={mockGetActiveBatches}
          onAddMiners={vi.fn()}
          totalMiners={2}
          inventoryMinerCount={0}
          inventoryItems={[
            create(InventoryItemSchema, {
              ref: { kind: EntityKind.MODULE, id: 7n },
              name: "Module 7",
              matchingHashboardInstallationIds: matches,
            }),
            create(InventoryItemSchema, { ref: { kind: EntityKind.MODULE, id: 8n }, name: "duplicate" }),
          ]}
        />
      </MemoryRouter>
    );
    const { rerender } = render(view([]));
    expect(fetch).not.toHaveBeenCalled();
    rerender(view([11n, 12n, 13n]));
    const matches = await screen.findAllByRole("row", { name: /search match/ });
    expect(matches).toHaveLength(2);
    expect(fetch.mock.calls[0][0]).toEqual({ moduleIds: [7n] });
    expect(screen.getByRole("row", { name: "Hashboard 3 in Module 7" })).toBeInTheDocument();
    expect(screen.getAllByTestId("list-row")).toHaveLength(2);
    await user.click(matches[0]);
    expect(screen.getByRole("checkbox", { name: "Select module:7" })).not.toBeChecked();
    expect(screen.queryByTestId("mock-miner-list-action-bar")).toBeNull();
    rerender(view([12n]));
    expect(screen.getByRole("row", { name: /search match/ })).toHaveAccessibleName(
      "Hashboard 2 in Module 7, search match",
    );
    await user.click(screen.getByRole("button", { name: "Collapse hashboards for Module 7" }));
    rerender(view([12n]));
    expect(screen.queryByTestId("list-child-row")).toBeNull();
    await user.click(screen.getByRole("button", { name: "Expand hashboards for Module 7" }));
    await screen.findByRole("row", { name: /search match/ });
    await user.click(screen.getByRole("button", { name: "Clear Search miners" }));
    await waitFor(() => expect(screen.queryByTestId("list-child-row")).toBeNull());
    fetch.mockRestore();
  });

  it("keeps manual board expansion while page requests resolve and clears selection on paging", async () => {
    const user = userEvent.setup();
    const fetch = vi
      .spyOn(fleetInventoryClient, "getModuleHashboards")
      .mockResolvedValue(create(GetModuleHashboardsResponseSchema, { modules: [{ moduleId: 7n }, { moduleId: 8n }] }));
    const firstPage = [
      create(InventoryItemSchema, {
        ref: { kind: EntityKind.MODULE, id: 7n },
        name: "Module 7",
        matchingHashboardInstallationIds: [11n],
      }),
      create(InventoryItemSchema, {
        ref: { kind: EntityKind.MODULE, id: 8n },
        name: "Module 8",
        embeddedWebViewAvailable: true,
      }),
    ];
    const secondPage = [create(InventoryItemSchema, { ref: { kind: EntityKind.MODULE, id: 9n }, name: "Module 9" })];
    const view = (currentPage: number, inventoryItems: typeof firstPage) => (
      <MemoryRouter initialEntries={["/?search=board"]}>
        <MinerList
          minerIds={[]}
          miners={{}}
          errorsByDevice={{}}
          errorsLoaded
          getActiveBatches={mockGetActiveBatches}
          onAddMiners={vi.fn()}
          totalMiners={3}
          pageSize={2}
          currentPage={currentPage}
          inventoryItems={inventoryItems}
        />
      </MemoryRouter>
    );

    const { rerender } = render(view(0, firstPage));
    await user.click(screen.getByRole("button", { name: "Collapse hashboards for Module 7" }));
    await user.click(screen.getByRole("button", { name: "Expand hashboards for Module 8" }));
    await user.click(screen.getByRole("checkbox", { name: "Select module:8" }));
    expect(screen.getByRole("checkbox", { name: "Select module:8" })).toBeChecked();
    fetch.mockClear();

    // Fleet updates the page index before the next inventory response arrives.
    rerender(view(1, firstPage));
    expect(screen.getByRole("button", { name: "Expand hashboards for Module 7" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Collapse hashboards for Module 8" })).toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: "Select module:8" })).not.toBeChecked();
    expect(fetch).not.toHaveBeenCalled();

    rerender(view(1, secondPage));
    expect(screen.queryByTestId("list-child-row")).toBeNull();
    expect(fetch).not.toHaveBeenCalled();

    rerender(view(0, firstPage));
    expect(screen.getByRole("button", { name: "Expand hashboards for Module 7" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Collapse hashboards for Module 8" })).toBeInTheDocument();
    expect(fetch).toHaveBeenCalledTimes(1);
    expect(fetch.mock.calls[0][0]).toEqual({ moduleIds: [8n] });
    fetch.mockRestore();
  });

  it("clears the highlight when a board poll changes the MAC on a matching installation", async () => {
    vi.useFakeTimers();
    const response = (macAddress: string) =>
      create(GetModuleHashboardsResponseSchema, {
        modules: [
          {
            moduleId: 7n,
            slots: [
              { position: 1, occupancy: "occupied", board: { installationId: 11n, serial: "board", macAddress } },
            ],
          },
        ],
      });
    let macAddress = "aa:bb:cc:dd:ee:01";
    const fetch = vi.spyOn(fleetInventoryClient, "getModuleHashboards").mockImplementation(async () => {
      return response(macAddress);
    });
    try {
      renderMinerList(
        {
          minerIds: [],
          onAddMiners: vi.fn(),
          totalMiners: 1,
          inventoryItems: [
            create(InventoryItemSchema, {
              ref: { kind: EntityKind.MODULE, id: 7n },
              name: "Module 7",
              matchingHashboardInstallationIds: [11n],
            }),
          ],
        },
        ["/?search=AABB.CCDD.EE01"],
      );
      await act(async () => vi.advanceTimersByTimeAsync(0));
      expect(screen.getByRole("row", { name: "Hashboard 1 in Module 7, search match" })).toBeInTheDocument();

      // Board details change before Fleet refreshes the matching installation IDs.
      fetch.mockClear();
      macAddress = "aa:bb:cc:dd:ee:02";
      await act(async () => vi.advanceTimersByTimeAsync(10_000));
      expect(fetch).toHaveBeenCalledTimes(1);
      expect(screen.getByRole("row", { name: "Hashboard 1 in Module 7" })).toBeInTheDocument();
      expect(screen.queryByRole("row", { name: /search match/ })).toBeNull();
    } finally {
      fetch.mockRestore();
      vi.useRealTimers();
    }
  });

  it("expands a module by keyboard into three read-only slots and preserves expansion through refresh", async () => {
    const user = userEvent.setup();
    const fetch = vi.spyOn(fleetInventoryClient, "getModuleHashboards").mockResolvedValue(
      create(GetModuleHashboardsResponseSchema, {
        modules: [
          {
            moduleId: 7n,
            slots: [
              {
                position: 1,
                occupancy: "occupied",
                board: {
                  hashboardId: 20n,
                  state: "hashing",
                  serial: "board-A",
                  macAddress: "aa:bb:cc:00:00:01",
                  hashrateHs: 100e12,
                },
              },
              { position: 2, occupancy: "empty" },
              { position: 3, occupancy: "unknown" },
            ],
          },
        ],
      }),
    );
    const inventoryItems = [
      create(InventoryItemSchema, { ref: { kind: EntityKind.MODULE, id: 7n }, name: "Module 7" }),
    ];
    const props = {
      minerIds: [],
      miners: {},
      errorsByDevice: {},
      errorsLoaded: true,
      getActiveBatches: mockGetActiveBatches,
      onAddMiners: vi.fn(),
      totalMiners: 1,
      inventoryMinerCount: 0,
      inventoryItems,
    };
    const NavigationControls = () => {
      const navigate = useNavigate();
      return (
        <>
          <button onClick={() => navigate("?page=2")}>Next test page</button>
          <button onClick={() => navigate(-1)}>Back test page</button>
        </>
      );
    };
    const { rerender } = render(
      <MemoryRouter>
        <MinerList {...props} />
        <NavigationControls />
      </MemoryRouter>,
    );
    const button = screen.getByRole("button", { name: "Expand hashboards for Module 7" });
    button.focus();
    await user.keyboard("{Enter}");
    const occupiedRow = () => within(screen.getByRole("row", { name: "Hashboard 1 in Module 7" }));
    await within(occupiedRow().getByTestId("serialNumber")).findByText("board-A");
    expect(occupiedRow().getByTestId("macAddress")).toHaveTextContent(/^aa:bb:cc:00:00:01$/);
    expect(occupiedRow().getByTestId("name")).toHaveTextContent(/^Hashboard 1$/);
    expect(screen.getAllByTestId("list-child-row")).toHaveLength(3);
    expect(screen.getByText("Empty slot")).toBeInTheDocument();
    expect(
      within(screen.getByRole("row", { name: "Hashboard 3 in Module 7" })).getByText("Unavailable"),
    ).toBeInTheDocument();
    for (const row of screen.getAllByTestId("list-child-row")) expect(within(row).queryByRole("checkbox")).toBeNull();
    expect(button).toHaveAttribute("aria-expanded", "true");
    expect(fetch.mock.calls[0][0]).toEqual({ moduleIds: [7n] });
    rerender(
      <MemoryRouter>
        <MinerList {...props} inventoryItems={[...inventoryItems]} />
        <NavigationControls />
      </MemoryRouter>,
    );
    expect(screen.getAllByTestId("list-child-row")).toHaveLength(3);
    await user.click(screen.getByRole("button", { name: "Collapse hashboards for Module 7" }));
    expect(screen.queryAllByTestId("list-child-row")).toHaveLength(0);
    await user.click(screen.getByRole("button", { name: "Expand hashboards for Module 7" }));
    await screen.findByText("board-A");
    await user.click(screen.getByRole("button", { name: "Manage columns" }));
    await user.click(screen.getByRole("checkbox", { name: "Toggle Serial number column" }));
    await user.click(screen.getByTestId("manage-columns-save-button"));
    expect(occupiedRow().queryByTestId("serialNumber")).not.toBeInTheDocument();
    expect(occupiedRow().getByTestId("macAddress")).toHaveTextContent(/^aa:bb:cc:00:00:01$/);
    expect(occupiedRow().getByTestId("name")).toHaveTextContent(/^Hashboard 1$/);
    await user.click(screen.getByRole("button", { name: "Next test page" }));
    expect(screen.queryAllByTestId("list-child-row")).toHaveLength(0);
    await user.click(screen.getByRole("button", { name: "Back test page" }));
    expect(screen.queryAllByTestId("list-child-row")).toHaveLength(0);
    fetch.mockRestore();
  });

  it("renders loading, a single error and retry, while retaining other expanded boards", async () => {
    const user = userEvent.setup();
    let rejectLoad!: (reason: Error) => void;
    let finishBatch!: (value: ReturnType<typeof create<typeof GetModuleHashboardsResponseSchema>>) => void;
    const response = (serial: string) =>
      create(GetModuleHashboardsResponseSchema, {
        modules: [
          {
            moduleId: 7n,
            slots: [
              {
                position: 1,
                occupancy: "occupied",
                board: {
                  hashboardId: serial === "board-A" ? 20n : 21n,
                  serial,
                  state: "hashing",
                  health: { errors: [{ cause: "BOARD_FAULT" }] },
                  issues: [
                    {
                      component: "hashboard",
                      cause: "BOARD_FAULT",
                      severity: "fault",
                      observedAt: timestampFromDate(new Date()),
                    },
                  ],
                  observedAt: timestampFromDate(new Date()),
                },
              },
              { position: 2, occupancy: "unknown", unavailableReason: "identity_conflict" },
              { position: 3, occupancy: "empty" },
            ],
          },
        ],
      });
    const fetch = vi
      .spyOn(fleetInventoryClient, "getModuleHashboards")
      .mockImplementationOnce(
        () =>
          new Promise((_resolve, reject) => {
            rejectLoad = reject;
          }),
      )
      .mockResolvedValueOnce(response("board-A"))
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            finishBatch = resolve;
          }),
      )
      .mockResolvedValue(response("replacement-board"));
    render(
      <MemoryRouter>
        <MinerList
          minerIds={[]}
          miners={{}}
          errorsByDevice={{}}
          errorsLoaded
          getActiveBatches={mockGetActiveBatches}
          onAddMiners={vi.fn()}
          totalMiners={2}
          inventoryMinerCount={0}
          inventoryItems={[
            create(InventoryItemSchema, { ref: { kind: EntityKind.MODULE, id: 7n }, name: "Module 7" }),
            create(InventoryItemSchema, { ref: { kind: EntityKind.MODULE, id: 8n }, name: "Module 8" }),
          ]}
        />
      </MemoryRouter>,
    );
    await user.click(screen.getByRole("button", { name: "Expand hashboards for Module 7" }));
    const rows = screen.getAllByTestId("list-child-row");
    expect(rows).toHaveLength(3);
    for (const row of rows) expect(within(row).getByRole("status")).toHaveTextContent("Loading");
    await act(async () => rejectLoad(new Error("offline")));
    expect(await screen.findByRole("alert")).toHaveTextContent("Hashboards unavailable");
    expect(screen.getAllByRole("alert")).toHaveLength(1);
    expect(within(rows[0]).getByRole("button", { name: "Retry hashboards" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Retry hashboards" }));
    await screen.findByText("board-A");
    expect(fetch).toHaveBeenCalledTimes(2);
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(screen.getByText("Board identity conflict")).toBeInTheDocument();
    await user.click(screen.getByText("Hashboard 1 failure"));
    const details = screen.getByTestId("module-issues");
    expect(details).toHaveTextContent("Hashboard · Fault");
    await user.click(screen.getByRole("button", { name: "Done" }));
    await user.click(screen.getByRole("button", { name: "Expand hashboards for Module 8" }));
    expect(screen.getByText("board-A")).toBeInTheDocument();
    expect(screen.getByText("Hashboard 1 failure")).toBeInTheDocument();
    expect(screen.getAllByTestId("list-child-row")).toHaveLength(6);
    await act(async () => finishBatch(response("board-A")));
    expect(await screen.findByRole("alert")).toHaveTextContent("Hashboards unavailable");
    expect(screen.getByText("board-A")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Retry hashboards" }));
    await screen.findByText("replacement-board");
    expect(screen.queryByText("board-A")).not.toBeInTheDocument();
    fetch.mockRestore();
  });

  it.each(["tank=7", "container=9", "container=9&container=10&tank=7", "pool-config=alpha&pool-config=beta"])(
    "preserves ancestor scope when applying filters (%s)",
    async (ancestor) => {
      const user = userEvent.setup();
      renderMinerList({ minerIds: ["miner"], totalMiners: 1, onAddMiners: vi.fn() }, [`/?${ancestor}`]);
      await user.click(screen.getByRole("button", { name: "Add Filter" }));
      await user.click(screen.getByText("Status", { exact: true, selector: "button *" }));
      await user.click(screen.getByText("Offline", { exact: true }));
      await waitFor(() => expect(screen.getByTestId("path-display")).toHaveTextContent("status=offline"));
      ancestor.split("&").forEach((param) => expect(screen.getByTestId("path-display")).toHaveTextContent(param));
    },
  );

  it("selects and clears Pool Config without losing the existing filters", async () => {
    const user = userEvent.setup();
    renderMinerList(
      {
        minerIds: ["miner"],
        totalMiners: 1,
        onAddMiners: vi.fn(),
        availablePoolConfigurations: [
          { id: "alpha", label: "Alpha pool" },
          { id: "beta", label: "Beta pool" },
        ],
      },
      ["/?status=offline&sort=pool-config&dir=asc"],
    );
    await user.click(screen.getByRole("button", { name: "Add Filter" }));
    await user.click(screen.getByText("Pool Config", { exact: true, selector: "button *" }));
    await user.click(screen.getByText("Alpha pool", { exact: true }));
    await waitFor(() => expect(screen.getByTestId("path-display")).toHaveTextContent("pool-config=alpha"));
    expect(screen.getByTestId("path-display")).toHaveTextContent("status=offline");
    expect(screen.getByTestId("path-display")).toHaveTextContent("sort=pool-config");
    await user.click(screen.getByRole("button", { name: "Clear Pool Config filter" }));
    await waitFor(() => expect(screen.getByTestId("path-display")).not.toHaveTextContent("pool-config=alpha"));
    expect(screen.getByTestId("path-display")).toHaveTextContent("status=offline");
  });

  it("selects and clears containers while preserving tank, search, sort, and view state", async () => {
    const user = userEvent.setup();
    renderMinerList(
      {
        minerIds: ["miner"],
        totalMiners: 1,
        onAddMiners: vi.fn(),
        availableContainers: [
          { id: "9", label: "CT1 North" },
          { id: "10", label: "CT1 South" },
        ],
      },
      ["/?building=9&tank=7&search=module&sort=name&dir=asc&view=my-view"],
    );
    await user.click(screen.getByRole("button", { name: "Add Filter" }));
    await user.click(screen.getByText("Buildings", { exact: true, selector: "button *" }));
    await user.click(screen.getByText("CT1 North (Container)", { exact: true }));
    await waitFor(() => expect(screen.getByTestId("path-display")).toHaveTextContent("container=9"));
    expect(screen.getByTestId("path-display")).toHaveTextContent("tank=7");
    expect(screen.getByTestId("path-display")).toHaveTextContent("search=module");
    expect(screen.getByTestId("path-display")).toHaveTextContent("sort=name");
    expect(screen.getByTestId("path-display")).toHaveTextContent("view=my-view");
    await user.click(screen.getByRole("button", { name: "Clear Buildings filter" }));
    await waitFor(() => expect(screen.getByTestId("path-display")).not.toHaveTextContent("container="));
    expect(screen.getByTestId("path-display")).not.toHaveTextContent("building=");
    expect(screen.getByTestId("path-display")).toHaveTextContent("tank=7");
    expect(screen.getByTestId("path-display")).toHaveTextContent("search=module");
  });

  it("selects colliding tanks and racks in one selector and clears the whole category", async () => {
    const user = userEvent.setup();
    renderMinerList(
      {
        minerIds: ["miner"],
        totalMiners: 1,
        onAddMiners: vi.fn(),
        availableTanks: [
          { id: "7", label: "CT1 North T1 · North" },
          { id: "8", label: "CT1 South T1 · South" },
        ],
      },
      ["/?container=9&site=1&rack=7&search=module&sort=name&dir=asc&view=my-view"],
    );
    await user.click(screen.getByRole("button", { name: "Add Filter" }));
    await user.click(screen.getByText("Racks", { exact: true, selector: "button *" }));
    await user.click(screen.getByText("CT1 North T1 · North (Tank)", { exact: true }));
    await waitFor(() => expect(screen.getByTestId("path-display")).toHaveTextContent("tank=7"));
    await user.click(screen.getByText("CT1 South T1 · South (Tank)", { exact: true }));
    await waitFor(() => expect(screen.getByTestId("path-display")).toHaveTextContent("tank=8"));
    for (const param of [
      "tank=7",
      "container=9",
      "site=1",
      "rack=7",
      "search=module",
      "sort=name",
      "dir=asc",
      "view=my-view",
    ]) {
      expect(screen.getByTestId("path-display")).toHaveTextContent(param);
    }
    await user.click(screen.getByRole("button", { name: "Clear Racks filter" }));
    await waitFor(() => expect(screen.getByTestId("path-display")).not.toHaveTextContent("tank="));
    expect(screen.getByTestId("path-display")).not.toHaveTextContent("rack=");
    for (const param of ["container=9", "site=1", "search=module", "sort=name", "dir=asc", "view=my-view"]) {
      expect(screen.getByTestId("path-display")).toHaveTextContent(param);
    }
  });

  it("restores tanks from the URL and keeps unavailable selections through unrelated filter changes", async () => {
    const user = userEvent.setup();
    renderMinerList(
      {
        minerIds: ["miner"],
        totalMiners: 1,
        onAddMiners: vi.fn(),
        availableTanks: [{ id: "7", label: "CT1 North T1 · North" }],
      },
      ["/?tank=7&tank=999&container=9"],
    );
    expect(screen.getByRole("button", { name: "Clear Racks filter" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Add Filter" }));
    await user.click(screen.getByText("Status", { exact: true, selector: "button *" }));
    await user.click(screen.getByText("Offline", { exact: true }));
    await waitFor(() => expect(screen.getByTestId("path-display")).toHaveTextContent("status=offline"));
    for (const param of ["tank=7", "tank=999", "container=9"]) {
      expect(screen.getByTestId("path-display")).toHaveTextContent(param);
    }
  });

  const getColumnHeaders = () =>
    within(screen.getByTestId("list-header"))
      .getAllByRole("columnheader")
      .map((header) => header.textContent?.trim() ?? "")
      .filter(Boolean);

  describe("firmware history", () => {
    const permitHistory = (allowed: boolean) =>
      act(() => {
        useFleetStore.setState((state) => ({
          auth: { ...state.auth, permissions: allowed ? ["miner:firmware_update"] : ["miner:read"] },
        }));
      });

    it.each([
      [DeviceStatus.ONLINE, PairingStatus.PAIRED],
      [DeviceStatus.OFFLINE, PairingStatus.PAIRED],
      [DeviceStatus.OFFLINE, PairingStatus.AUTHENTICATION_NEEDED],
    ])("opens history without navigating or selecting a miner (%s, %s)", async (deviceStatus, pairingStatus) => {
      const user = userEvent.setup();
      const miner = createMinerSnapshot("miner-a", pairingStatus);
      miner.name = "Rack 1";
      miner.deviceStatus = deviceStatus;
      miner.firmwareVersion = "1.2.3";
      miner.embeddedWebViewAvailable = true;
      permitHistory(true);
      renderMinerList(
        { minerIds: [miner.deviceIdentifier], miners: { [miner.deviceIdentifier]: miner }, onAddMiners: vi.fn() },
        ["/fleet/miners"],
      );

      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      const trigger = screen.getByRole("button", { name: "View firmware history for Rack 1" });
      expect(trigger.parentElement).not.toHaveClass("opacity-50");
      await user.click(trigger);
      const dialog = screen.getByRole("dialog", { name: "Firmware update history" });
      expect(dialog).toHaveTextContent("miner-a");
      expect(dialog).toHaveTextContent("Rack 1");
      expect(screen.getByTestId("path-display")).toHaveTextContent("/fleet/miners");
      expect(screen.queryByTestId("mock-miner-list-action-bar")).not.toBeInTheDocument();

      await user.click(within(dialog).getByRole("button", { name: "Close history" }));
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      trigger.focus();
      await user.keyboard("{Enter}");
      expect(screen.getByRole("dialog", { name: "Firmware update history" })).toBeInTheDocument();
      expect(screen.getByTestId("path-display")).toHaveTextContent("/fleet/miners");
    });

    it("updates the entry point when permission changes and hides an open history when access is revoked", async () => {
      const user = userEvent.setup();
      renderMinerList({ minerIds: ["miner-a"], onAddMiners: vi.fn() });
      expect(screen.getByText("Unknown")).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: /View firmware history/ })).not.toBeInTheDocument();

      permitHistory(true);
      await user.click(screen.getByRole("button", { name: "View firmware history for miner-a" }));
      expect(screen.getByRole("dialog", { name: "Firmware update history" })).toBeInTheDocument();
      permitHistory(false);
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: /View firmware history/ })).not.toBeInTheDocument();
    });

    it("keeps the selected miner's history open when the table moves to another page", async () => {
      const user = userEvent.setup();
      permitHistory(true);
      const view = (id: string) => (
        <MemoryRouter>
          <MinerList
            minerIds={[id]}
            miners={autoMiners([id])}
            errorsByDevice={{}}
            errorsLoaded
            getActiveBatches={mockGetActiveBatches}
            onAddMiners={vi.fn()}
          />
        </MemoryRouter>
      );
      const { rerender } = render(view("miner-a"));
      await user.click(screen.getByRole("button", { name: "View firmware history for miner-a" }));
      rerender(view("miner-b"));
      const dialog = screen.getByRole("dialog", { name: "Firmware update history" });
      expect(dialog).toHaveTextContent("miner-a");
      expect(dialog).not.toHaveTextContent("miner-b");
    });
  });

  describe("miner count subtitle", () => {
    it("shows total miner count", () => {
      // loading must be false: the count line now renders inside the List
      // (beneath the filter row), which mounts once the initial load completes.
      renderMinerList({
        title: "Miners",
        minerIds: [],
        totalMiners: 14,
        onAddMiners: vi.fn(),
        loading: false,
      });

      expect(screen.getByText("14 miners")).toBeInTheDocument();
    });

    it("shows 'X of Y miners' when filters are active and filtered count differs from total", () => {
      renderMinerList(
        {
          title: "Miners",
          minerIds: [],
          totalMiners: 5,
          totalUnfilteredMiners: 14,
          onAddMiners: vi.fn(),
          loading: false,
        },
        ["/?status=hashing"],
      );

      expect(screen.getByText("5 of 14 miners")).toBeInTheDocument();
    });

    it("shows total count when filters are active but filtered count equals total", () => {
      renderMinerList(
        {
          title: "Miners",
          minerIds: [],
          totalMiners: 14,
          totalUnfilteredMiners: 14,
          onAddMiners: vi.fn(),
          loading: false,
        },
        ["/?status=hashing"],
      );

      expect(screen.getByText("14 miners")).toBeInTheDocument();
    });
  });

  describe("export csv", () => {
    it.each(["/?pool-config=alpha", "/?sort=pool-config", "/?container=1"])(
      "hides desktop and mobile export controls without a callback (%s)",
      async (url) => {
        const user = userEvent.setup();
        renderMinerList({ minerIds: ["m1"], totalMiners: 1, onAddMiners: vi.fn(), onExportCsv: undefined }, [url]);
        expect(screen.queryByRole("button", { name: /Export.*CSV/ })).not.toBeInTheDocument();
        await user.click(screen.getByTestId("overflow-menu-trigger"));
        expect(screen.getByTestId("list-header-action-sheet-content")).not.toHaveTextContent(/Export.*CSV/);
      },
    );

    it("renders an export button and calls the export handler", async () => {
      const user = userEvent.setup();
      const onExportCsv = vi.fn();

      renderMinerList({
        title: "Miners",
        minerIds: ["m1"],
        totalMiners: 1,
        onAddMiners: vi.fn(),
        onExportCsv,
        loading: false,
      });

      await user.click(screen.getByRole("button", { name: "Export CSV" }));

      expect(onExportCsv).toHaveBeenCalledTimes(1);
    });

    it("disables the export button while export is in progress", () => {
      renderMinerList({
        title: "Miners",
        minerIds: ["m1"],
        totalMiners: 1,
        onAddMiners: vi.fn(),
        onExportCsv: vi.fn(),
        exportCsvLoading: true,
        loading: false,
      });

      expect(screen.getByRole("button", { name: "Export CSV" })).toBeDisabled();
    });

    it("disables the export button when there are no miners", () => {
      renderMinerList(
        {
          title: "Miners",
          minerIds: [],
          totalMiners: 0,
          onAddMiners: vi.fn(),
          onExportCsv: vi.fn(),
          loading: false,
        },
        ["/?status=hashing"],
      );

      expect(screen.getByRole("button", { name: "Export CSV" })).toBeDisabled();
    });
  });

  describe("manage columns", () => {
    it("shows miner serial numbers independently of MAC addresses", async () => {
      const user = userEvent.setup();
      const miner = createMinerSnapshot("m1");
      miner.serialNumber = "MINER-01";
      miner.macAddress = "aa:bb:cc:00:00:01";
      renderMinerList({ minerIds: ["m1"], miners: { m1: miner }, totalMiners: 1, onAddMiners: vi.fn() });

      expect(screen.getByText("Serial number")).toBeInTheDocument();
      expect(screen.getByTestId("serialNumber")).toHaveTextContent("MINER-01");
      await user.click(screen.getByRole("button", { name: "Manage columns" }));
      expect(screen.getByRole("checkbox", { name: "Toggle Serial number column" })).toBeChecked();
      expect(screen.getByTestId("manage-columns-reorder-serialNumber")).toBeInTheDocument();
      await user.click(screen.getByRole("checkbox", { name: "Toggle MAC address column" }));
      await user.click(screen.getByTestId("manage-columns-save-button"));

      expect(screen.queryByTestId("macAddress")).not.toBeInTheDocument();
      expect(screen.getByTestId("serialNumber")).toHaveTextContent("MINER-01");
    });

    it("opens the manage columns modal", async () => {
      const user = userEvent.setup();

      renderMinerList({
        title: "Miners",
        minerIds: ["m1"],
        totalMiners: 1,
        onAddMiners: vi.fn(),
        loading: false,
      });

      await user.click(screen.getByRole("button", { name: "Manage columns" }));

      expect(screen.getByTestId("manage-columns-modal")).toBeInTheDocument();
      expect(
        screen.getByText("Choose which data to display and rearrange columns to match your workflow."),
      ).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Close dialog" }).closest(".sticky")).toBeTruthy();
      expect(screen.getByTestId("manage-columns-reset-button").closest(".sticky")).toBeTruthy();
      expect(screen.getByTestId("manage-columns-save-button").closest(".sticky")).toBeTruthy();
      expect(screen.getByTestId("manage-columns-reorder-model").firstChild).toHaveClass("w-4", "h-4", "shrink-0");
    });

    it("omits the Allocated to toggle outside hosted roots and keeps its stored preference", async () => {
      const user = userEvent.setup();
      const key = getMinerTableColumnPreferencesStorageKey("alice");
      localStorage.setItem(
        key,
        JSON.stringify({
          columns: [
            { id: "model", visible: true },
            { id: "assignedAccount", visible: false },
            { id: "groups", visible: true },
          ],
        }),
      );
      useFleetStore.setState((state) => ({ auth: { ...state.auth, username: "alice" } }));

      renderMinerList({
        title: "Miners",
        minerIds: ["m1"],
        totalMiners: 1,
        onAddMiners: vi.fn(),
        loading: false,
      });

      await user.click(screen.getByRole("button", { name: "Manage columns" }));
      expect(screen.queryByRole("checkbox", { name: "Toggle Allocated to column" })).not.toBeInTheDocument();
      await user.click(screen.getByRole("checkbox", { name: "Toggle Model column" }));
      await user.click(screen.getByTestId("manage-columns-save-button"));

      const saved = JSON.parse(localStorage.getItem(key) ?? "null").columns as { id: string; visible: boolean }[];
      expect(saved.slice(0, 3)).toEqual([
        { id: "model", visible: false },
        { id: "assignedAccount", visible: false },
        { id: "groups", visible: true },
      ]);
    });

    it("saves hidden columns for the current user and reapplies them on rerender", async () => {
      const user = userEvent.setup();

      useFleetStore.setState((state) => ({
        auth: {
          ...state.auth,
          username: "alice",
        },
      }));

      const { rerender } = render(
        <BrowserRouter>
          <MinerList
            title="Miners"
            minerIds={["m1"]}
            miners={autoMiners(["m1"])}
            errorsByDevice={{}}
            errorsLoaded={true}
            getActiveBatches={mockGetActiveBatches}
            totalMiners={1}
            onAddMiners={vi.fn()}
            loading={false}
          />
        </BrowserRouter>,
      );

      expect(getColumnHeaders()).toContain("Model");

      await user.click(screen.getByRole("button", { name: "Manage columns" }));
      await user.click(screen.getByRole("checkbox", { name: "Toggle Model column" }));
      await user.click(screen.getByTestId("manage-columns-save-button"));

      expect(getColumnHeaders()).not.toContain("Model");

      rerender(
        <BrowserRouter>
          <MinerList
            title="Miners"
            minerIds={["m1"]}
            miners={autoMiners(["m1"])}
            errorsByDevice={{}}
            errorsLoaded={true}
            getActiveBatches={mockGetActiveBatches}
            totalMiners={1}
            onAddMiners={vi.fn()}
            loading={false}
          />
        </BrowserRouter>,
      );

      expect(getColumnHeaders()).not.toContain("Model");
    });

    it("keeps the modal draft in sync when the active user changes while it is open", async () => {
      const user = userEvent.setup();

      localStorage.setItem(
        getMinerTableColumnPreferencesStorageKey("alice"),
        JSON.stringify({
          columns: [
            { id: "groups", visible: true },
            { id: "model", visible: false },
          ],
        }),
      );

      useFleetStore.setState((state) => ({
        auth: {
          ...state.auth,
          username: "alice",
        },
      }));

      renderMinerList({
        title: "Miners",
        minerIds: ["m1"],
        totalMiners: 1,
        onAddMiners: vi.fn(),
        loading: false,
      });

      await user.click(screen.getByRole("button", { name: "Manage columns" }));
      expect(screen.getByRole("checkbox", { name: "Toggle Model column" })).not.toBeChecked();

      act(() => {
        useFleetStore.setState((state) => ({
          auth: {
            ...state.auth,
            username: "bob",
          },
        }));
      });

      expect(screen.getByRole("checkbox", { name: "Toggle Model column" })).toBeChecked();

      await user.click(screen.getByTestId("manage-columns-save-button"));

      expect(localStorage.getItem(getMinerTableColumnPreferencesStorageKey("bob"))).toBeNull();
    });

    it("switches to the new user's preferences before layout effects can resave stale state", () => {
      localStorage.setItem(
        getMinerTableColumnPreferencesStorageKey("alice"),
        JSON.stringify({
          columns: [
            { id: "groups", visible: true },
            { id: "model", visible: false },
          ],
        }),
      );

      const { rerender } = render(<PreferenceStorageKeyProbe username="alice" />);

      expect(screen.getByTestId("preference-probe-model-visible")).toHaveTextContent("false");

      rerender(<PreferenceStorageKeyProbe username="bob" />);

      expect(screen.getByTestId("preference-probe-model-visible")).toHaveTextContent("true");
      expect(localStorage.getItem(getMinerTableColumnPreferencesStorageKey("bob"))).toBeNull();
    });

    it("keeps the table usable when persistence writes fail while saving preferences", async () => {
      const user = userEvent.setup();

      useFleetStore.setState((state) => ({
        auth: {
          ...state.auth,
          username: "alice",
        },
      }));

      renderMinerList({
        title: "Miners",
        minerIds: ["m1"],
        totalMiners: 1,
        onAddMiners: vi.fn(),
        loading: false,
      });

      await user.click(screen.getByRole("button", { name: "Manage columns" }));
      await user.click(screen.getByRole("checkbox", { name: "Toggle Model column" }));

      const setItemSpy = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
        throw new Error("quota exceeded");
      });

      try {
        await user.click(screen.getByTestId("manage-columns-save-button"));
      } finally {
        setItemSpy.mockRestore();
      }

      expect(getColumnHeaders()).not.toContain("Model");
    });

    it("clears the active sort when the saved preferences hide the sorted column", async () => {
      const user = userEvent.setup();

      render(
        <MemoryRouter initialEntries={["/?sort=model&dir=asc"]}>
          <MinerList
            title="Miners"
            minerIds={["m1"]}
            miners={autoMiners(["m1"])}
            errorsByDevice={{}}
            errorsLoaded={true}
            getActiveBatches={mockGetActiveBatches}
            totalMiners={1}
            onAddMiners={vi.fn()}
            loading={false}
          />
          <LocationDisplay />
        </MemoryRouter>,
      );

      expect(screen.getByTestId("location-display")).toHaveTextContent("?sort=model&dir=asc");

      await user.click(screen.getByRole("button", { name: "Manage columns" }));
      await user.click(screen.getByRole("checkbox", { name: "Toggle Model column" }));
      await user.click(screen.getByTestId("manage-columns-save-button"));

      expect(getColumnHeaders()).not.toContain("Model");
      expect(screen.getByTestId("location-display").textContent).toBe("");
    });

    it("clears a hidden URL sort when stored preferences load on first render", async () => {
      localStorage.setItem(
        getMinerTableColumnPreferencesStorageKey("alice"),
        JSON.stringify({
          columns: [
            { id: "groups", visible: true },
            { id: "model", visible: false },
          ],
        }),
      );

      useFleetStore.setState((state) => ({
        auth: {
          ...state.auth,
          username: "alice",
        },
      }));

      render(
        <MemoryRouter initialEntries={["/?sort=model&dir=asc"]}>
          <MinerList
            title="Miners"
            minerIds={["m1"]}
            miners={autoMiners(["m1"])}
            errorsByDevice={{}}
            errorsLoaded={true}
            getActiveBatches={mockGetActiveBatches}
            totalMiners={1}
            onAddMiners={vi.fn()}
            loading={false}
          />
          <LocationDisplay />
        </MemoryRouter>,
      );

      await waitFor(() => {
        expect(screen.getByTestId("location-display").textContent).toBe("");
      });

      expect(getColumnHeaders()).not.toContain("Model");
    });

    it("clears a hidden URL sort when the active user changes", async () => {
      localStorage.setItem(
        getMinerTableColumnPreferencesStorageKey("bob"),
        JSON.stringify({
          columns: [
            { id: "groups", visible: true },
            { id: "model", visible: false },
          ],
        }),
      );

      useFleetStore.setState((state) => ({
        auth: {
          ...state.auth,
          username: "alice",
        },
      }));

      render(
        <MemoryRouter initialEntries={["/?sort=model&dir=asc"]}>
          <MinerList
            title="Miners"
            minerIds={["m1"]}
            miners={autoMiners(["m1"])}
            errorsByDevice={{}}
            errorsLoaded={true}
            getActiveBatches={mockGetActiveBatches}
            totalMiners={1}
            onAddMiners={vi.fn()}
            loading={false}
          />
          <LocationDisplay />
        </MemoryRouter>,
      );

      expect(screen.getByTestId("location-display")).toHaveTextContent("?sort=model&dir=asc");
      expect(getColumnHeaders()).toContain("Model");

      act(() => {
        useFleetStore.setState((state) => ({
          auth: {
            ...state.auth,
            username: "bob",
          },
        }));
      });

      await waitFor(() => {
        expect(screen.getByTestId("location-display").textContent).toBe("");
      });

      expect(getColumnHeaders()).not.toContain("Model");
    });

    it("resets column preferences back to the default layout", async () => {
      const user = userEvent.setup();

      useFleetStore.setState((state) => ({
        auth: {
          ...state.auth,
          username: "alice",
        },
      }));

      localStorage.setItem(
        getMinerTableColumnPreferencesStorageKey("alice"),
        JSON.stringify({
          columns: [
            { id: "groups", visible: true },
            { id: "model", visible: false },
          ],
        }),
      );

      renderMinerList({
        title: "Miners",
        minerIds: ["m1"],
        totalMiners: 1,
        onAddMiners: vi.fn(),
        loading: false,
      });

      expect(getColumnHeaders()).not.toContain("Model");

      await user.click(screen.getByRole("button", { name: "Manage columns" }));
      await user.click(screen.getByTestId("manage-columns-reset-button"));
      await user.click(screen.getByTestId("manage-columns-save-button"));

      expect(getColumnHeaders()).toContain("Model");
    });

    it("keeps the table usable when clearing persisted defaults fails", async () => {
      const user = userEvent.setup();

      useFleetStore.setState((state) => ({
        auth: {
          ...state.auth,
          username: "alice",
        },
      }));

      localStorage.setItem(
        getMinerTableColumnPreferencesStorageKey("alice"),
        JSON.stringify({
          columns: [
            { id: "groups", visible: true },
            { id: "model", visible: false },
          ],
        }),
      );

      renderMinerList({
        title: "Miners",
        minerIds: ["m1"],
        totalMiners: 1,
        onAddMiners: vi.fn(),
        loading: false,
      });

      await user.click(screen.getByRole("button", { name: "Manage columns" }));
      await user.click(screen.getByTestId("manage-columns-reset-button"));

      const removeItemSpy = vi.spyOn(Storage.prototype, "removeItem").mockImplementation(() => {
        throw new Error("storage denied");
      });

      try {
        await user.click(screen.getByTestId("manage-columns-save-button"));
      } finally {
        removeItemSpy.mockRestore();
      }

      expect(getColumnHeaders()).toContain("Model");
    });

    it("loads column preferences per user without leaking between accounts", async () => {
      localStorage.setItem(
        getMinerTableColumnPreferencesStorageKey("alice"),
        JSON.stringify({
          columns: [
            { id: "groups", visible: true },
            { id: "model", visible: false },
          ],
        }),
      );

      useFleetStore.setState((state) => ({
        auth: {
          ...state.auth,
          username: "alice",
        },
      }));

      renderMinerList({
        title: "Miners",
        minerIds: ["m1"],
        totalMiners: 1,
        onAddMiners: vi.fn(),
        loading: false,
      });

      expect(getColumnHeaders()).not.toContain("Model");

      act(() => {
        useFleetStore.setState((state) => ({
          auth: {
            ...state.auth,
            username: "bob",
          },
        }));
      });

      expect(getColumnHeaders()).toContain("Model");

      act(() => {
        useFleetStore.setState((state) => ({
          auth: {
            ...state.auth,
            username: "alice",
          },
        }));
      });

      expect(getColumnHeaders()).not.toContain("Model");
    });
  });

  describe("pagination footer", () => {
    it("shows correct range for the first page", () => {
      renderMinerList({
        title: "Miners",
        minerIds: ["m1", "m2", "m3"],
        totalMiners: 10,
        currentPage: 0,
        onAddMiners: vi.fn(),
        loading: false,
      });

      expect(screen.getByText("Showing 1–3 of 10 miners")).toBeInTheDocument();
    });

    it("shows correct range for a subsequent page", () => {
      renderMinerList({
        title: "Miners",
        minerIds: ["m1", "m2"],
        totalMiners: 102,
        currentPage: 1,
        pageSize: 100,
        onAddMiners: vi.fn(),
        loading: false,
      });

      expect(screen.getByText("Showing 101–102 of 102 miners")).toBeInTheDocument();
    });

    it("does not show pagination footer when there are no miners", () => {
      renderMinerList({
        title: "Miners",
        minerIds: [],
        totalMiners: 0,
        onAddMiners: vi.fn(),
        loading: false,
      });

      expect(screen.queryByText(/Showing/)).not.toBeInTheDocument();
    });

    it("does not show pagination footer while loading", () => {
      renderMinerList({
        title: "Miners",
        minerIds: ["m1"],
        totalMiners: 5,
        currentPage: 0,
        onAddMiners: vi.fn(),
        loading: true,
      });

      expect(screen.queryByText(/Showing/)).not.toBeInTheDocument();
    });

    it("disables the prev button on the first page", () => {
      renderMinerList({
        title: "Miners",
        minerIds: ["m1"],
        totalMiners: 5,
        currentPage: 0,
        hasPreviousPage: false,
        onPrevPage: vi.fn(),
        onAddMiners: vi.fn(),
        loading: false,
      });

      expect(screen.getByRole("button", { name: "Previous page" })).toBeDisabled();
    });

    it("disables the next button on the last page", () => {
      renderMinerList({
        title: "Miners",
        minerIds: ["m1"],
        totalMiners: 5,
        hasNextPage: false,
        onNextPage: vi.fn(),
        onAddMiners: vi.fn(),
        loading: false,
      });

      expect(screen.getByRole("button", { name: "Next page" })).toBeDisabled();
    });

    it("calls onPrevPage when prev button is clicked", async () => {
      const user = userEvent.setup();
      const onPrevPage = vi.fn();

      renderMinerList({
        title: "Miners",
        minerIds: ["m1"],
        totalMiners: 5,
        hasPreviousPage: true,
        onPrevPage,
        onAddMiners: vi.fn(),
        loading: false,
      });

      await user.click(screen.getByRole("button", { name: "Previous page" }));

      expect(onPrevPage).toHaveBeenCalledTimes(1);
    });

    it("calls onNextPage when next button is clicked", async () => {
      const user = userEvent.setup();
      const onNextPage = vi.fn();

      renderMinerList({
        title: "Miners",
        minerIds: ["m1"],
        totalMiners: 5,
        hasNextPage: true,
        onNextPage,
        onAddMiners: vi.fn(),
        loading: false,
      });

      await user.click(screen.getByRole("button", { name: "Next page" }));

      expect(onNextPage).toHaveBeenCalledTimes(1);
    });

    it("scrolls to top when next button is clicked", async () => {
      const user = userEvent.setup();
      const scrollIntoView = vi.fn();

      renderMinerList({
        title: "Miners",
        minerIds: ["m1"],
        totalMiners: 5,
        hasNextPage: true,
        onNextPage: vi.fn(),
        onAddMiners: vi.fn(),
        loading: false,
      });

      screen.getByText("Miners").closest("div")!.scrollIntoView = scrollIntoView;

      await user.click(screen.getByRole("button", { name: "Next page" }));

      expect(scrollIntoView).toHaveBeenCalledWith({ behavior: "smooth", block: "start" });
    });

    it("scrolls to top when prev button is clicked", async () => {
      const user = userEvent.setup();
      const scrollIntoView = vi.fn();

      renderMinerList({
        title: "Miners",
        minerIds: ["m1"],
        totalMiners: 5,
        hasPreviousPage: true,
        onPrevPage: vi.fn(),
        onAddMiners: vi.fn(),
        loading: false,
      });

      screen.getByText("Miners").closest("div")!.scrollIntoView = scrollIntoView;

      await user.click(screen.getByRole("button", { name: "Previous page" }));

      expect(scrollIntoView).toHaveBeenCalledWith({ behavior: "smooth", block: "start" });
    });

    it("adds bottom padding to pagination when miners are selected", async () => {
      const user = userEvent.setup();

      renderMinerList({
        title: "Miners",
        minerIds: ["m1", "m2"],
        totalMiners: 10,
        currentPage: 0,
        onAddMiners: vi.fn(),
        loading: false,
      });

      const rowCheckboxes = screen.getAllByTestId("checkbox");
      await user.click(rowCheckboxes[0].querySelector("input[type='checkbox']") as HTMLInputElement);

      expect(screen.getByTestId("miners-pagination")).toHaveClass("pb-24");
      expect(screen.getByTestId("mock-miner-list-selection-mode")).toHaveTextContent("subset");
      expect(screen.getByTestId("mock-miner-list-selection-count")).toHaveTextContent("1");
    });

    it("keeps header checkbox selection scoped to the current page", async () => {
      const user = userEvent.setup();

      renderMinerList({
        title: "Miners",
        minerIds: ["m1", "m2"],
        totalMiners: 10,
        currentPage: 0,
        onAddMiners: vi.fn(),
        loading: false,
      });

      const selectAllCheckbox = screen
        .getByTestId("list-header")
        .querySelector("input[type='checkbox']") as HTMLInputElement;

      await user.click(selectAllCheckbox);

      expect(screen.getByTestId("mock-miner-list-selection-mode")).toHaveTextContent("subset");
      expect(screen.getByTestId("mock-miner-list-selected-miners")).toHaveTextContent("m1,m2");
      expect(screen.getByTestId("mock-miner-list-selection-count")).toHaveTextContent("2");
    });

    it("exposes action-bar select controls when filters are active", async () => {
      const user = userEvent.setup();

      renderMinerList(
        {
          title: "Miners",
          minerIds: ["m1", "m2"],
          totalMiners: 10,
          currentPage: 0,
          onAddMiners: vi.fn(),
          loading: false,
        },
        ["/?status=hashing"],
      );

      const rowCheckboxes = screen.getAllByTestId("checkbox");
      await user.click(rowCheckboxes[0].querySelector("input[type='checkbox']") as HTMLInputElement);

      expect(screen.getByTestId("mock-miner-list-action-bar")).toBeInTheDocument();
      expect(screen.getByTestId("mock-action-bar-select-all")).toBeInTheDocument();
      expect(screen.getByTestId("mock-action-bar-select-none")).toBeInTheDocument();
      expect(screen.getByTestId("mock-miner-list-filters-active")).toHaveTextContent("true");
      expect(screen.getByTestId("mock-miner-list-selection-mode")).toHaveTextContent("subset");
      expect(screen.getByTestId("mock-miner-list-selection-count")).toHaveTextContent("1");
    });

    it("selects the full filtered set (all mode, filtered totalCount) when Select all is clicked with filters active", async () => {
      const user = userEvent.setup();

      renderMinerList(
        {
          title: "Miners",
          minerIds: ["m1", "m2"],
          // Filtered total spans more than the visible page.
          totalMiners: 37,
          currentPage: 0,
          onAddMiners: vi.fn(),
          loading: false,
        },
        ["/?status=hashing"],
      );

      const rowCheckboxes = screen.getAllByTestId("checkbox");
      await user.click(rowCheckboxes[0].querySelector("input[type='checkbox']") as HTMLInputElement);
      await user.click(screen.getByTestId("mock-action-bar-select-all"));

      expect(screen.getByTestId("mock-miner-list-selection-mode")).toHaveTextContent("all");
      // "all" mode reports the filtered total, not just the visible rows.
      expect(screen.getByTestId("mock-miner-list-selection-count")).toHaveTextContent("37");
      expect(screen.getByTestId("mock-miner-list-filters-active")).toHaveTextContent("true");

      // Select none clears the selection, tearing the action bar back down.
      await user.click(screen.getByTestId("mock-action-bar-select-none"));
      expect(screen.queryByTestId("mock-miner-list-action-bar")).not.toBeInTheDocument();
    });

    it("resets full-result selection when a container is added through Buildings", async () => {
      const user = userEvent.setup();
      renderMinerList(
        {
          minerIds: ["m1", "m2"],
          totalMiners: 37,
          onAddMiners: vi.fn(),
          availableContainers: [{ id: "9", label: "CT1 North" }],
        },
        ["/?building=7"],
      );
      await user.click(screen.getByTestId("list-header").querySelector('input[type="checkbox"]')!);
      await user.click(screen.getByTestId("mock-action-bar-select-all"));
      expect(screen.getByTestId("mock-miner-list-selection-mode")).toHaveTextContent("all");
      expect(screen.getByTestId("mock-miner-list-selection-count")).toHaveTextContent("37");

      await user.click(screen.getByRole("button", { name: "Add Filter" }));
      await user.click(screen.getByText("Buildings", { exact: true, selector: "button *" }));
      await user.click(screen.getByText("CT1 North (Container)", { exact: true }));
      await waitFor(() => expect(screen.getByTestId("path-display")).toHaveTextContent("container=9"));
      expect(screen.getByTestId("path-display")).toHaveTextContent("building=7");
      expect(screen.queryByTestId("mock-miner-list-action-bar")).not.toBeInTheDocument();

      await user.click(screen.getByTestId("list-header").querySelector('input[type="checkbox"]')!);
      expect(screen.getByTestId("mock-miner-list-selection-mode")).toHaveTextContent("subset");
      expect(screen.getByTestId("mock-miner-list-selection-count")).toHaveTextContent("2");
      expect(screen.queryByTestId("mock-action-bar-select-all")).not.toBeInTheDocument();
    });

    it("labels the building bucket by what it returns, keeping Unassigned for racks", async () => {
      const user = userEvent.setup();
      renderMinerList({ minerIds: ["m1"], totalMiners: 1, onAddMiners: vi.fn() });

      await user.click(screen.getByRole("button", { name: "Add Filter" }));
      await user.click(screen.getByText("Buildings", { exact: true, selector: "button *" }));
      expect(screen.queryByText("Unassigned", { exact: true })).not.toBeInTheDocument();
      await user.click(screen.getByText("Rack has no building", { exact: true }));
      await waitFor(() => expect(screen.getByTestId("path-display")).toHaveTextContent("building=null"));
    });

    it.each(["container=9", "tank=9", "pool-config=alpha"])(
      "keeps bulk selection limited to displayed miner IDs for a mixed %s scope",
      async (ct1Scope) => {
        const user = userEvent.setup();
        const visible = createMinerSnapshot("in-building");
        const unplaced = createMinerSnapshot("fully-unplaced");
        renderMinerList(
          {
            onAddMiners: vi.fn(),
            minerIds: ["in-building"],
            miners: { "in-building": visible, "fully-unplaced": unplaced },
            totalMiners: 1,
            inventoryMinerCount: 1,
            inventoryItems: [
              create(InventoryItemSchema, {
                ref: { kind: EntityKind.MINER, id: 1n },
                deviceIdentifier: "in-building",
                details: { case: "miner", value: visible },
              }),
            ],
            loading: false,
          },
          [`/?building=7&${ct1Scope}&rack=null`],
        );
        await user.click(screen.getByTestId("list-header").querySelector('input[type="checkbox"]')!);
        expect(screen.queryByTestId("mock-action-bar-select-all")).not.toBeInTheDocument();
        expect(screen.getByTestId("mock-action-bar-select-none")).toBeInTheDocument();
        expect(screen.getByTestId("mock-miner-list-selection-mode")).toHaveTextContent("subset");
        expect(screen.getByTestId("mock-miner-list-selected-miners")).toHaveTextContent(/^in-building$/);
        expect(screen.getByTestId("mock-miner-list-selection-count")).toHaveTextContent("1");
      },
    );

    it("disarms an all-mode selection on the first search keystroke, before the debounced filter applies", async () => {
      const user = userEvent.setup();

      renderMinerList(
        {
          title: "Miners",
          minerIds: ["m1", "m2"],
          totalMiners: 37,
          currentPage: 0,
          onAddMiners: vi.fn(),
          loading: false,
        },
        ["/?status=hashing"],
      );

      const rowCheckboxes = screen.getAllByTestId("checkbox");
      await user.click(rowCheckboxes[0].querySelector("input[type='checkbox']") as HTMLInputElement);
      await user.click(screen.getByTestId("mock-action-bar-select-all"));
      expect(screen.getByTestId("mock-miner-list-selection-mode")).toHaveTextContent("all");

      fireEvent.click(screen.getByRole("button", { name: "Search miners" }));
      fireEvent.change(screen.getByRole("textbox", { name: /search miners/i }), { target: { value: "r" } });

      // Synchronous: the URL (and with it the selection scope) has not changed yet.
      expect(screen.queryByTestId("mock-miner-list-action-bar")).not.toBeInTheDocument();
      expect(screen.getByTestId("path-display")).toHaveTextContent("/?status=hashing");
    });

    it("discards a query still waiting on the debounce when a saved view is applied", async () => {
      const ApplyView = () => {
        const navigate = useNavigate();
        return (
          <button type="button" onClick={() => navigate("/?view=saved-1")}>
            Apply view
          </button>
        );
      };
      render(
        <MemoryRouter initialEntries={["/"]}>
          <MinerList
            title="Miners"
            minerIds={["m1"]}
            miners={autoMiners(["m1"])}
            errorsByDevice={{}}
            errorsLoaded={true}
            getActiveBatches={mockGetActiveBatches}
            totalMiners={1}
            currentPage={0}
            onAddMiners={vi.fn()}
            loading={false}
          />
          <ApplyView />
          <PathDisplay />
        </MemoryRouter>,
      );

      fireEvent.click(screen.getByRole("button", { name: "Search miners" }));
      fireEvent.change(screen.getByRole("textbox", { name: /search miners/i }), { target: { value: "rack" } });
      fireEvent.click(screen.getByRole("button", { name: "Apply view" }));
      await act(() => new Promise((resolve) => setTimeout(resolve, 300)));

      expect(screen.getByTestId("path-display")).toHaveTextContent("/?view=saved-1");
      expect(screen.getByTestId("path-display")).not.toHaveTextContent("search=");
      expect(screen.getByRole("button", { name: "Search miners" })).toBeInTheDocument();
    });

    it("clears bulk selection when the page changes and does not restore it when returning", async () => {
      const user = userEvent.setup();

      const { rerender } = renderMinerList({
        title: "Miners",
        minerIds: ["m1", "m2"],
        totalMiners: 4,
        currentPage: 0,
        pageSize: 2,
        onAddMiners: vi.fn(),
        loading: false,
      });

      const rowCheckboxes = screen.getAllByTestId("checkbox");
      await user.click(rowCheckboxes[0].querySelector("input[type='checkbox']") as HTMLInputElement);
      await user.click(screen.getByTestId("mock-action-bar-select-all"));

      expect(screen.getByTestId("mock-miner-list-selection-mode")).toHaveTextContent("all");
      expect(screen.getByTestId("mock-miner-list-selection-count")).toHaveTextContent("4");

      rerender(
        <BrowserRouter>
          <MinerList
            title="Miners"
            minerIds={["m3", "m4"]}
            miners={autoMiners(["m3", "m4"])}
            errorsByDevice={{}}
            errorsLoaded={true}
            getActiveBatches={mockGetActiveBatches}
            totalMiners={4}
            currentPage={1}
            pageSize={2}
            onAddMiners={vi.fn()}
            loading={false}
          />
        </BrowserRouter>,
      );

      expect(screen.queryByTestId("mock-miner-list-action-bar")).not.toBeInTheDocument();

      rerender(
        <BrowserRouter>
          <MinerList
            title="Miners"
            minerIds={["m1", "m2"]}
            miners={autoMiners(["m1", "m2"])}
            errorsByDevice={{}}
            errorsLoaded={true}
            getActiveBatches={mockGetActiveBatches}
            totalMiners={4}
            currentPage={0}
            pageSize={2}
            onAddMiners={vi.fn()}
            loading={false}
          />
        </BrowserRouter>,
      );

      expect(screen.queryByTestId("mock-miner-list-action-bar")).not.toBeInTheDocument();
    });

    it.each(["/?status=hashing&subnet=192.168.2.0/24", "/?status=hashing&power_min=3.5"])(
      "clears bulk selection when filters change to %s",
      async (nextSearch) => {
        const user = userEvent.setup();

        render(
          <BrowserRouter>
            <MinerList
              title="Miners"
              minerIds={["m1", "m2"]}
              miners={autoMiners(["m1", "m2"])}
              errorsByDevice={{}}
              errorsLoaded={true}
              getActiveBatches={mockGetActiveBatches}
              totalMiners={2}
              currentPage={0}
              onAddMiners={vi.fn()}
              loading={false}
            />
            <LocationDisplay />
          </BrowserRouter>,
        );

        const rowCheckboxes = screen.getAllByTestId("checkbox");
        await user.click(rowCheckboxes[0].querySelector("input[type='checkbox']") as HTMLInputElement);

        expect(screen.getByTestId("mock-miner-list-selection-mode")).toHaveTextContent("subset");
        expect(screen.getByTestId("mock-miner-list-selection-count")).toHaveTextContent("1");

        await act(async () => {
          window.history.pushState({}, "", nextSearch);
          window.dispatchEvent(new PopStateEvent("popstate"));
        });

        await waitFor(() => {
          expect(screen.getByTestId("location-display")).toHaveTextContent(nextSearch.slice(1));
          expect(screen.queryByTestId("mock-miner-list-action-bar")).not.toBeInTheDocument();
        });
      },
    );

    it("keeps authentication-needed miners selectable and flags the selection to the action bar", async () => {
      const user = userEvent.setup();

      renderMinerList({
        title: "Miners",
        minerIds: ["m1", "m2"],
        miners: {
          m1: createMinerSnapshot("m1", PairingStatus.AUTHENTICATION_NEEDED),
          m2: createMinerSnapshot("m2"),
        },
        totalMiners: 2,
        totalDisabledMiners: 1,
        currentPage: 0,
        onAddMiners: vi.fn(),
        loading: false,
      });

      const rowCheckboxes = screen.getAllByTestId("checkbox");
      await user.click(rowCheckboxes[0].querySelector("input[type='checkbox']") as HTMLInputElement);

      expect(screen.getByTestId("mock-miner-list-selected-miners")).toHaveTextContent("m1");
      expect(screen.getByTestId("mock-miner-list-selection-includes-unauth")).toHaveTextContent("true");

      await user.click(screen.getByTestId("mock-action-bar-select-all"));

      expect(screen.getByTestId("mock-miner-list-selected-miners")).toHaveTextContent("m1,m2");
      expect(screen.getByTestId("mock-miner-list-selection-includes-unauth")).toHaveTextContent("true");
    });

    it("does not flag the selection as auth-needed when no selected miner needs authentication", async () => {
      const user = userEvent.setup();

      renderMinerList({
        title: "Miners",
        minerIds: ["m1", "m2"],
        miners: {
          m1: createMinerSnapshot("m1"),
          m2: createMinerSnapshot("m2", PairingStatus.AUTHENTICATION_NEEDED),
        },
        totalMiners: 2,
        totalDisabledMiners: 1,
        currentPage: 0,
        onAddMiners: vi.fn(),
        loading: false,
      });

      const rowCheckboxes = screen.getAllByTestId("checkbox");
      await user.click(rowCheckboxes[0].querySelector("input[type='checkbox']") as HTMLInputElement);

      expect(screen.getByTestId("mock-miner-list-selected-miners")).toHaveTextContent("m1");
      expect(screen.getByTestId("mock-miner-list-selection-includes-unauth")).toHaveTextContent("false");
    });

    it("flags all-mode selections as auth-needed while the fleet-wide count is unsettled (loading or refetching)", async () => {
      const user = userEvent.setup();

      renderMinerList({
        title: "Miners",
        minerIds: ["m1", "m2"],
        miners: {
          m1: createMinerSnapshot("m1"),
          m2: createMinerSnapshot("m2"),
        },
        totalMiners: 2,
        totalDisabledMiners: 0,
        totalDisabledMinersFresh: false,
        currentPage: 0,
        onAddMiners: vi.fn(),
        loading: false,
      });

      const rowCheckboxes = screen.getAllByTestId("checkbox");
      await user.click(rowCheckboxes[0].querySelector("input[type='checkbox']") as HTMLInputElement);
      await user.click(screen.getByTestId("mock-action-bar-select-all"));

      expect(screen.getByTestId("mock-miner-list-selection-mode")).toHaveTextContent("all");
      expect(screen.getByTestId("mock-miner-list-selection-includes-unauth")).toHaveTextContent("true");
    });
  });

  describe("row click navigation", () => {
    it("navigates to the embedded single miner route when the embedded web view is available", async () => {
      const user = userEvent.setup();

      const snapshot = createMinerSnapshot("m1");
      snapshot.url = "https://192.168.1.100";
      snapshot.name = "Rig Alpha";
      snapshot.model = "Antminer S21";
      snapshot.ipAddress = "10.0.0.42";
      snapshot.macAddress = "AA:BB:CC:DD:EE:FF";
      snapshot.firmwareVersion = "2026.1";
      snapshot.embeddedWebViewAvailable = true;

      renderMinerList(
        {
          title: "Miners",
          minerIds: ["m1"],
          miners: { m1: snapshot },
          totalMiners: 1,
          onAddMiners: vi.fn(),
          loading: false,
        },
        ["/fleet/miners"],
      );

      const row = screen.getByTestId("list-row");
      await user.click(row);

      expect(screen.getByTestId("path-display")).toHaveTextContent("/miners/m1/hashrate");
      // Matches the list name column (miner.name), not the model.
      expect(screen.getByTestId("route-state-miner-name")).toHaveTextContent("Rig Alpha");
      expect(screen.getByTestId("route-state-ip-address")).toHaveTextContent("10.0.0.42");
      expect(screen.getByTestId("route-state-mac-address")).toHaveTextContent("AA:BB:CC:DD:EE:FF");
      expect(screen.getByTestId("route-state-firmware-version")).toHaveTextContent("2026.1");
    });

    it("opens the miner URL when the embedded web view is unavailable", async () => {
      const user = userEvent.setup();
      const openSpy = vi.spyOn(window, "open").mockImplementation(() => null);

      const snapshot = createMinerSnapshot("m1");
      snapshot.url = "https://192.168.1.100";

      renderMinerList(
        {
          title: "Miners",
          minerIds: ["m1"],
          miners: { m1: snapshot },
          totalMiners: 1,
          onAddMiners: vi.fn(),
          loading: false,
        },
        ["/fleet/miners"],
      );

      const row = screen.getByTestId("list-row");
      await user.click(row);

      expect(screen.getByTestId("path-display")).toHaveTextContent("/fleet/miners");
      expect(openSpy).toHaveBeenCalledWith("https://192.168.1.100", "_blank", "noopener,noreferrer");
      openSpy.mockRestore();
    });

    it("does nothing when the embedded web view is unavailable and the row has no URL", async () => {
      const user = userEvent.setup();
      const openSpy = vi.spyOn(window, "open").mockImplementation(() => null);

      renderMinerList(
        {
          title: "Miners",
          minerIds: ["m1"],
          miners: { m1: createMinerSnapshot("m1") },
          totalMiners: 1,
          onAddMiners: vi.fn(),
          loading: false,
        },
        ["/fleet/miners"],
      );

      const row = screen.getByTestId("list-row");
      await user.click(row);

      expect(screen.getByTestId("path-display")).toHaveTextContent("/fleet/miners");
      expect(openSpy).not.toHaveBeenCalled();
      openSpy.mockRestore();
    });
  });

  describe("null state", () => {
    it("does not offer pairing for empty read-only inventory", () => {
      renderMinerList({ minerIds: [], totalMiners: 0, totalUnfilteredMiners: 0, inventoryItems: [] });
      expect(screen.queryByRole("button", { name: /^(Add miners|Get started)$/ })).not.toBeInTheDocument();
    });

    it("shows telemetry and marks unavailable diagnostics for a site-only reader", () => {
      const miner = createMinerSnapshot("miner-a");
      const item = create(InventoryItemSchema, {
        ref: { kind: EntityKind.MINER, id: 2n },
        deviceIdentifier: miner.deviceIdentifier,
        details: { case: "miner", value: miner },
      });
      renderMinerList({
        minerIds: [miner.deviceIdentifier],
        inventoryItems: [item],
        totalMiners: 1,
        errorsLoaded: "unavailable",
      });
      expect(screen.getByText("Hashing")).toBeInTheDocument();
      expect(screen.getByLabelText("Diagnostics unavailable")).toBeInTheDocument();
    });

    it("should show null state when no miners are paired", () => {
      const onAddMiners = vi.fn();

      renderMinerList({
        title: "Miners",
        minerIds: [],
        totalMiners: 0,
        totalUnfilteredMiners: 0,
        onAddMiners,
      });

      expect(screen.getByText("You haven't paired any miners")).toHaveClass(
        "text-heading-300",
        "tablet:text-display-200",
      );
      expect(screen.getByText("Add miners to your fleet to get started.")).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Get started" })).toBeInTheDocument();
      // List header and "Add miners" button should not be visible when showing null state
      expect(screen.queryByText("Miners")).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Add miners" })).not.toBeInTheDocument();
    });

    it("should call onAddMiners when Get started button is clicked", async () => {
      const user = userEvent.setup();
      const onAddMiners = vi.fn();

      renderMinerList({
        title: "Miners",
        minerIds: [],
        totalMiners: 0,
        totalUnfilteredMiners: 0,
        onAddMiners,
      });

      await user.click(screen.getByRole("button", { name: "Get started" }));

      expect(onAddMiners).toHaveBeenCalledTimes(1);
    });

    it("falls back to totalMiners=0 when totalUnfilteredMiners is omitted", () => {
      // Callers that don't plumb totalUnfilteredMiners still get the null state
      // when totalMiners is 0 — preserves the prior contract on a shared component.
      renderMinerList({
        title: "Miners",
        minerIds: [],
        totalMiners: 0,
        onAddMiners: vi.fn(),
      });

      expect(screen.getByText("You haven't paired any miners")).toBeInTheDocument();
    });

    it("should not show null state when loading", () => {
      const onAddMiners = vi.fn();

      renderMinerList({
        title: "Miners",
        minerIds: [],
        totalMiners: 0,
        onAddMiners,
        loading: true,
      });

      expect(screen.queryByText("You haven't paired any miners")).not.toBeInTheDocument();
    });

    it("should not show null state when filters are active and no items match", () => {
      const onAddMiners = vi.fn();

      renderMinerList(
        {
          title: "Miners",
          minerIds: [],
          totalMiners: 0,
          onAddMiners,
        },
        ["/?status=hashing"],
      );

      // Null state should not appear when filters are active
      expect(screen.queryByText("You haven't paired any miners")).not.toBeInTheDocument();
      // Regular list view should be shown instead
      expect(screen.getByText("Miners")).toBeInTheDocument();
      expect(screen.getAllByRole("button", { name: "Add miners" }).length).toBeGreaterThan(0);
    });

    it("shows the filtered empty state and clears filters when requested", async () => {
      const user = userEvent.setup();

      render(
        <MemoryRouter
          initialEntries={[
            "/?status=hashing&issues=control-board&subnet=192.168.2.0%2F24&power_min=3.5&sort=name&dir=desc",
          ]}
        >
          <MinerList
            title="Miners"
            minerIds={[]}
            miners={{}}
            errorsByDevice={{}}
            errorsLoaded={true}
            getActiveBatches={mockGetActiveBatches}
            totalMiners={0}
            totalUnfilteredMiners={14}
            onAddMiners={vi.fn()}
          />
          <LocationDisplay />
        </MemoryRouter>,
      );

      expect(screen.getByText("No results")).toBeInTheDocument();
      expect(screen.getByText("Try adjusting or clearing your filters.")).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Clear all filters" })).toBeInTheDocument();

      await user.click(screen.getByRole("button", { name: "Clear all filters" }));

      expect(screen.getByTestId("location-display")).toHaveTextContent("?sort=name&dir=desc");
    });

    it("should not show null state when group filter is active", () => {
      renderMinerList(
        {
          title: "Miners",
          minerIds: [],
          totalMiners: 0,
          onAddMiners: vi.fn(),
        },
        ["/?group=1"],
      );

      expect(screen.queryByText("You haven't paired any miners")).not.toBeInTheDocument();
      expect(screen.getByText("Miners")).toBeInTheDocument();
    });

    it("shows filtered empty state when items are empty but totalMiners is non-zero", () => {
      render(
        <MemoryRouter initialEntries={["/?group=1"]}>
          <MinerList
            title="Miners"
            minerIds={[]}
            miners={{}}
            errorsByDevice={{}}
            errorsLoaded={true}
            getActiveBatches={mockGetActiveBatches}
            totalMiners={8}
            totalUnfilteredMiners={8}
            onAddMiners={vi.fn()}
          />
        </MemoryRouter>,
      );

      expect(screen.getByText("No results")).toBeInTheDocument();
      expect(screen.getByText("Try adjusting or clearing your filters.")).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Clear all filters" })).toBeInTheDocument();
      expect(screen.queryByText(/Showing/)).not.toBeInTheDocument();
    });

    it("clears group param along with other filters while preserving sort params", async () => {
      const user = userEvent.setup();

      render(
        <MemoryRouter initialEntries={["/?status=hashing&group=1,2&sort=name&dir=desc"]}>
          <MinerList
            title="Miners"
            minerIds={[]}
            miners={{}}
            errorsByDevice={{}}
            errorsLoaded={true}
            getActiveBatches={mockGetActiveBatches}
            totalMiners={0}
            totalUnfilteredMiners={14}
            onAddMiners={vi.fn()}
          />
          <LocationDisplay />
        </MemoryRouter>,
      );

      await user.click(screen.getByRole("button", { name: "Clear all filters" }));

      expect(screen.getByTestId("location-display")).toHaveTextContent("?sort=name&dir=desc");
    });
  });
});
