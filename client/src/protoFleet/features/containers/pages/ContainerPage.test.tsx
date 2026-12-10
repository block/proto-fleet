import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampNow } from "@bufbuild/protobuf/wkt";
import type { useContainerOverview } from "../hooks/useContainerOverview";
import type { useEquipmentCommand } from "../hooks/useEquipmentCommand";
import ContainerPage from "./ContainerPage";
import { ContainerSchema } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import {
  EntityKind,
  EntityRefSchema,
  InventoryItemSchema,
} from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";
import {
  FrigateRolloutPhase,
  FrigateUpdateState,
  UpdateJobSchema,
} from "@/protoFleet/api/generated/frigateupdate/v1/frigateupdate_pb";
import { SiteWithCountsSchema } from "@/protoFleet/api/generated/sites/v1/sites_pb";

const mocks = vi.hoisted(() => ({
  load: vi.fn<typeof useContainerOverview>(),
  sync: vi.fn(),
  command: vi.fn<typeof useEquipmentCommand>(),
  permissions: [] as string[],
  updates: vi.fn(),
}));
vi.mock("@/protoFleet/api/useFrigateUpdates", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/protoFleet/api/useFrigateUpdates")>()),
  useFrigateUpdates: mocks.updates,
}));
vi.mock("../hooks/useEquipmentCommand", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  useEquipmentCommand: mocks.command,
}));
vi.mock("../hooks/usePlantAlarmErrors", () => ({
  usePlantAlarmErrors: () => ({ alarms: [], failed: false, loaded: true }),
}));
vi.mock("../hooks/useContainerOverview", () => ({ useContainerOverview: mocks.load }));
vi.mock("../components/ContainerPerformance", () => ({ default: () => <section aria-label="Performance" /> }));
vi.mock("@/protoFleet/hooks/useSyncScopeToEntity", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  useSyncScopeToEntity: mocks.sync,
}));
vi.mock("@/protoFleet/api/SitesContext", () => ({
  useSitesContext: () => ({
    sites: [create(SiteWithCountsSchema, { site: { id: 2n, name: "North", slug: "north" } })],
  }),
}));
vi.mock("@/protoFleet/store", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/protoFleet/store")>()),
  useTemperatureUnit: () => "C",
  usePermissions: () => mocks.permissions,
}));

function Location() {
  const location = useLocation();
  return (
    <output data-testid="location">
      {location.pathname}
      {location.search}
    </output>
  );
}
function renderPage() {
  return render(
    <MemoryRouter initialEntries={["/containers/ct1"]}>
      <Routes>
        <Route path="/containers/:identifier" element={<ContainerPage />} />
        <Route path="*" element={<Location />} />
      </Routes>
    </MemoryRouter>,
  );
}
beforeEach(() => {
  vi.clearAllMocks();
  mocks.permissions = [];
  mocks.updates.mockReturnValue({ jobs: [], loading: false, error: undefined, latest: undefined, refresh: vi.fn() });
  mocks.command.mockReturnValue({
    submit: vi.fn(),
    busy: false,
    pendingName: undefined,
    message: undefined,
    failed: false,
  });
  mocks.load.mockReturnValue({
    loading: false,
    retry: vi.fn(),
    data: {
      container: create(ContainerSchema, {
        id: 1n,
        deviceIdentifier: "ct1",
        name: "CT1 North",
        site: { id: 2n, label: "North" },
      }),
      tanks: [create(InventoryItemSchema, { ref: { kind: EntityKind.TANK, id: 81n }, position: 1, assetCount: 1n })],
      modules: [
        create(InventoryItemSchema, {
          ref: { kind: EntityKind.MODULE, id: 91n },
          ancestors: [{ kind: EntityKind.TANK, id: 81n }],
          name: "Tank 1 module 1",
          position: 1,
          state: "hashing",
        }),
      ],
    },
  });
});

describe("native container detail", () => {
  it("keeps unavailable placements outside the grid and shows reported position numbers", () => {
    const data = mocks.load("ct1").data!;
    const current = data.modules[0];
    data.modules.unshift(
      create(InventoryItemSchema, {
        ...current,
        ref: create(EntityRefSchema, { kind: EntityKind.MODULE, id: 90n }),
        name: "Retired module",
        state: "retired",
      }),
    );
    data.modules.push(
      create(InventoryItemSchema, {
        ...current,
        ref: create(EntityRefSchema, { kind: EntityKind.MODULE, id: 92n }),
        name: "Second current module",
      }),
      create(InventoryItemSchema, {
        ...current,
        ref: create(EntityRefSchema, { kind: EntityKind.MODULE, id: 93n }),
        name: "Module outside the tank grid",
        position: 17,
      }),
      create(InventoryItemSchema, {
        ...current,
        ref: create(EntityRefSchema, { kind: EntityKind.MODULE, id: 94n }),
        name: "Module without a position",
        position: 0,
      }),
    );
    data.tanks[0].assetCount = 4n;
    renderPage();
    const grid = within(screen.getByRole("group", { name: "Tank 1 module positions" }));
    expect(grid.getAllByTestId("tank-module")).toHaveLength(1);
    expect(grid.getByRole("button", { name: /Tank 1 module 1.*View module/ })).toBeInTheDocument();
    const unplaced = within(screen.getByRole("group", { name: "Modules without a known position" }));
    const duplicate = unplaced.getByRole("button", { name: /Second current module.*View module/ });
    const outOfRange = unplaced.getByRole("button", { name: /Module outside the tank grid.*View module/ });
    const missing = unplaced.getByRole("button", { name: /Module without a position.*View module/ });
    expect(within(duplicate).getByText("01")).toBeVisible();
    expect(within(outOfRange).getByText("17")).toBeVisible();
    expect(within(missing).getByText("—")).toBeVisible();
    expect(screen.queryByRole("button", { name: /Retired module.*View module/ })).not.toBeInTheDocument();
    fireEvent.click(outOfRange);
    expect(screen.getByTestId("location")).toHaveTextContent("/containers/ct1/tanks/81/modules/93");
  });

  it.each([
    ["status", "Loading hashboard readings…", {}, "unknown"],
    [
      "alert",
      "Some hashboard readings are unavailable. Module health counts may be incomplete.",
      { "91": { error: "Offline" } },
      "unknown",
    ],
  ] as const)("shows a board-read %s while keeping its independent hashing total", (role, text, hashboards, state) => {
    const data = mocks.load("ct1").data!;
    data.modules[0].state = "active";
    data.hashboards = hashboards;
    renderPage();
    expect(screen.getByText(text)).toHaveAttribute("role", role);
    expect(screen.getByTestId("tank-module")).toHaveAttribute("data-module-state", state);
    expect(screen.getByText("1 module hashing")).toBeInTheDocument();
  });

  it("shows the plant alarms panel only when the controller reports alarm state", () => {
    const container = mocks.load("ct1").data!.container;
    const { unmount } = renderPage();
    expect(screen.queryByRole("region", { name: "Container alarms" })).not.toBeInTheDocument();
    unmount();
    Object.assign(
      container,
      create(ContainerSchema, {
        name: "CT1 North",
        canControlEquipment: true,
        controls: { supported: true, observedAt: timestampNow(), alarmMuteSupported: true, alarmResetSupported: false },
        plant: { observedAt: timestampNow(), alarmActive: true, buzzerActive: true },
      }),
    );
    renderPage();
    const panel = within(screen.getByRole("region", { name: "Container alarms" }));
    expect(panel.getByText("Sounding")).toBeInTheDocument();
    expect(panel.getByRole("button", { name: "Mute buzzer" })).toBeEnabled();
    expect(panel.queryByRole("button", { name: "Reset alarms" })).not.toBeInTheDocument();
  });
  it("shows activity beside the affected control until readback, then clears it or reports failure", () => {
    const container = mocks.load("ct1").data!.container;
    Object.assign(
      container,
      create(ContainerSchema, {
        name: "CT1 North",
        canControlEquipment: true,
        controls: {
          supported: true,
          observedAt: timestampNow(),
          controls: [
            { name: "dry_cooler", enabled: true },
            { name: "coolant_pump", enabled: true },
          ],
        },
      }),
    );
    const command = {
      submit: vi.fn(),
      busy: true,
      pendingName: "dry_cooler",
      message: "Equipment command pending…",
      failed: false,
    };
    mocks.command.mockReturnValue(command);
    const { rerender } = renderPage();
    const update = () =>
      rerender(
        <MemoryRouter>
          <ContainerPage />
        </MemoryRouter>,
      );
    const cooler = () => within(screen.getByTestId("container-control-dry_cooler"));
    expect(cooler().getByRole("status", { name: "Updating Dry cooler" })).toBeInTheDocument();
    expect(within(screen.getByTestId("container-control-coolant_pump")).queryByRole("status")).not.toBeInTheDocument();
    expect(cooler().getByRole("checkbox")).toBeDisabled();
    expect(screen.queryByText(command.message)).not.toBeInTheDocument();
    command.message = "Waiting for the controller to report the result…";
    update();
    expect(cooler().getByRole("status", { name: "Updating Dry cooler" })).toBeInTheDocument();
    expect(screen.queryByText(command.message)).not.toBeInTheDocument();
    mocks.command.mockReturnValue({
      ...command,
      busy: false,
      pendingName: undefined,
      message: "Equipment state confirmed by the controller.",
    });
    update();
    expect(cooler().queryByRole("status")).not.toBeInTheDocument();
    expect(cooler().getByRole("checkbox")).toBeEnabled();
    expect(screen.queryByText("Equipment state confirmed by the controller.")).not.toBeInTheDocument();
    mocks.command.mockReturnValue({
      ...command,
      busy: false,
      pendingName: undefined,
      failed: true,
      message: "Controller rejected the command.",
    });
    update();
    expect(screen.getByRole("alert")).toHaveTextContent("Controller rejected the command.");
    expect(cooler().queryByRole("status")).not.toBeInTheDocument();
  });

  it("uses site breadcrumbs, Fleet scope and the native module destination", () => {
    renderPage();
    const breadcrumb = within(screen.getByTestId("container-overview-breadcrumb"));
    expect(breadcrumb.getByRole("link", { name: "North" })).toHaveAttribute("href", "/sites/2");
    expect(breadcrumb.queryByText("Buildings")).not.toBeInTheDocument();
    expect(mocks.sync).toHaveBeenCalledWith({ kind: "site", id: "2", slug: "north" });
    expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
    expect(screen.getByText("No fan readings available.")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /Tank 1 module 1.*View module/ }));
    expect(screen.getByTestId("location")).toHaveTextContent("/containers/ct1/tanks/81/modules/91");
  });

  it("does not read or show Frigate updates without the software update permission", () => {
    renderPage();
    expect(mocks.updates).toHaveBeenCalledWith("ct1", false);
    expect(screen.queryByTestId("frigate-update-panel")).not.toBeInTheDocument();
  });

  it("shows the Frigate update panel for a user with the software update permission", () => {
    mocks.permissions = ["controller:software_update"];
    mocks.updates.mockReturnValue({
      jobs: [
        create(UpdateJobSchema, {
          jobId: "11111111-1111-4111-8111-111111111111",
          state: FrigateUpdateState.RUNNING,
          rolloutPhase: FrigateRolloutPhase.INSTALLING,
          targetVersion: "1.4.0",
          servedByMaintenance: true,
        }),
      ],
      loading: false,
      error: undefined,
      refresh: vi.fn(),
    });
    renderPage();
    expect(mocks.updates).toHaveBeenCalledWith("ct1", true);
    expect(screen.getByTestId("frigate-update-state")).toHaveTextContent("Update in progress: Installing");
    expect(screen.getByTestId("frigate-update-maintenance")).toBeInTheDocument();
  });

  it("opens the native tank detail using the stable tank ID", () => {
    renderPage();
    fireEvent.click(screen.getByRole("button", { name: "View Tank 1" }));
    expect(screen.getByTestId("location")).toHaveTextContent("/containers/ct1/tanks/81");
  });

  it("uses building-style breadcrumbs and unassigned scope without a site", () => {
    const value = mocks.load("ct1");
    value.data!.container.site = undefined;
    renderPage();
    expect(screen.getByRole("link", { name: "Buildings" })).toHaveAttribute("href", "/fleet/buildings");
    fireEvent.click(screen.getByRole("button", { name: "View Tank 1" }));
    expect(screen.getByTestId("location")).toHaveTextContent("/containers/ct1/tanks/81");
  });

  it("keeps the overview visible with a retry on a transient refresh failure", () => {
    const value = mocks.load("ct1");
    mocks.load.mockReturnValue({ ...value, error: "Network unavailable" });
    renderPage();
    expect(screen.getByRole("heading", { name: "CT1 North" })).toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent("Could not refresh container");
    expect(screen.getByTestId("tank-module")).toHaveAttribute("data-module-state", "unknown");
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(value.retry).toHaveBeenCalled();
  });

  it("offers a retry when the container cannot be loaded at all", () => {
    const retry = vi.fn();
    mocks.load.mockReturnValue({ loading: false, error: "Network unavailable", retry });
    renderPage();
    expect(screen.getByText("Couldn't load container")).toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent("Network unavailable");
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(retry).toHaveBeenCalled();
  });

  it("shows loading, missing and empty inventory states", () => {
    const value = mocks.load("ct1");
    mocks.load.mockReturnValue({ loading: true, retry: value.retry });
    const { rerender } = renderPage();
    expect(screen.getByRole("status")).toHaveTextContent("Loading container");
    mocks.load.mockReturnValue({ loading: false, notFound: true, retry: value.retry });
    rerender(
      <MemoryRouter>
        <ContainerPage />
      </MemoryRouter>,
    );
    expect(screen.getByText("Container not found")).toBeInTheDocument();
    mocks.load.mockReturnValue({ ...value, data: { ...value.data!, tanks: [], modules: [] } });
    rerender(
      <MemoryRouter>
        <ContainerPage />
      </MemoryRouter>,
    );
    expect(screen.getByText("No tanks reported.")).toBeInTheDocument();
  });
});

it.each([1, 6, 288])("shows %i unlocated hashboards below the container title", (count) => {
  const container = mocks.load("ct1").data!.container;
  container.unlocatedHashboards = count;
  renderPage();
  expect(screen.getByText(`Unlocated hashboards (${count})`)).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "View hashboards" }));
  expect(screen.getByRole("dialog", { name: "Unlocated hashboards" })).toBeInTheDocument();
});

it.each(["zero", "unknown"])("hides the unlocated notice for %s evidence", (state) => {
  const current = mocks.load("ct1");
  current.data!.container.unlocatedHashboards = state === "unknown" ? undefined : 0;
  renderPage();
  expect(screen.queryByText(/Unlocated hashboards/)).not.toBeInTheDocument();
});

it.each(["stale", "refresh error"])("keeps retained unlocated inventory accessible after %s", (state) => {
  const current = mocks.load("ct1");
  current.data!.container.unlocatedHashboards = 6;
  current.data!.container.stale = state === "stale";
  if (state === "refresh error") current.error = "Connection unavailable";
  renderPage();
  expect(screen.getByText("Location information may be out of date.")).toBeInTheDocument();
});

it("removes headline hashrate coverage without treating nonreporting boards as unlocated", () => {
  const container = mocks.load("ct1").data!.container;
  Object.assign(
    container,
    create(ContainerSchema, {
      name: "CT1 North",
      hashrateHs: 50e15,
      coverage: { hashrate: { reporting: 272, expected: 288, topologyComplete: true } },
    }),
  );
  renderPage();
  expect(screen.getByText("Hashrate")).toBeInTheDocument();
  expect(screen.queryByText("272/288 boards reporting")).not.toBeInTheDocument();
  expect(screen.queryByText(/unknown location/)).not.toBeInTheDocument();
});
