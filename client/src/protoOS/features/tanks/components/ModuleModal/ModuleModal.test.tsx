import { useState } from "react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, expect, test, vi } from "vitest";

import ModuleModal from "./ModuleModal";
import { moduleFixture } from "@/protoOS/api/adapters/mdkV2/moduleFixtures";
import { toCanonicalContainer, toCanonicalSystemInfo } from "@/protoOS/api/adapters/mdkV2/normalize";
import type { ContainerTopology } from "@/protoOS/store/contract";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { seedHardware } from "@/protoOS/tests/seedMinerStore";

vi.mock("@/protoOS/api/hooks/useHashboardStatus", () => ({ useHashboardStatus: () => ({}) }));
const poolAssignment = vi.hoisted(() => ({ inspect: vi.fn(), inspectWorkerNames: vi.fn() }));
vi.mock("@/protoOS/contexts/MinerHostingContext", () => ({
  useMinerHosting: () => ({ minerRoot: "", adapter: { poolAssignment } }),
}));
vi.mock("./ModulePowerFeed", () => ({
  default: ({ module }: { module: { id: string } }) => <div data-testid="module-power-feed">{module.id}</div>,
}));
// Keeps local state so navigating into a board must preserve the voltage result.
vi.mock("./ModuleVoltageSection", () => ({
  default: function VoltageSection({ onWritingChange }: { onWritingChange: (writing: boolean) => void }) {
    const [outcome, setOutcome] = useState("");
    return (
      <>
        <button onClick={() => onWritingChange(true)}>start write</button>
        <button
          onClick={() => {
            onWritingChange(false);
            setOutcome("Partial voltage apply");
          }}
        >
          finish write
        </button>
        <p>{outcome}</p>
      </>
    );
  },
}));
vi.mock("@/protoOS/features/diagnostic/components/HashboardTemperature/HashboardTemperatureWrapper", () => ({
  default: ({ onClose }: { onClose: () => void }) => <button onClick={onClose}>Back to module</button>,
}));

beforeEach(() => {
  useMinerStore.getState().resetDeviceData();
});

const Path = () => <p data-testid="path">{useLocation().pathname}</p>;

test("keeps the module on screen until a voltage write settles", () => {
  const fixture = moduleFixture();
  const store = useMinerStore.getState();
  store.systemInfo.setSystemInfo(toCanonicalSystemInfo({ info: { id: "ct1-story", product: "CT1" } }));
  seedHardware(fixture.hardware);
  const topology = fixture.hardware.topology as ContainerTopology;
  const tank = [...topology.tanks.values()][0];
  const module = [...topology.modules.values()][0];
  render(
    <MemoryRouter initialEntries={["/modules/1/1"]}>
      <Routes>
        <Route path="*" element={<ModuleModal module={module} tank={tank} topology={topology} />} />
      </Routes>
      <Path />
    </MemoryRouter>,
  );
  const exits = () => [
    screen.getByRole("button", { name: "Module 1" }),
    screen.getAllByRole("button", { name: "Done" })[0],
    ...screen.getAllByRole("button", { name: "View" }),
  ];
  exits().forEach((button) => expect(button).toBeEnabled());

  fireEvent.click(screen.getByRole("button", { name: "start write" }));
  exits().forEach((button) => expect(button).toBeDisabled());
  expect(screen.getByText(/^Changing the module voltage\./)).toHaveAttribute("role", "status");
  fireEvent.keyDown(document, { key: "Escape" });
  fireEvent.click(screen.getByRole("button", { name: "Close dialog" }));
  expect(screen.getByTestId("path")).toHaveTextContent("/modules/1/1");

  fireEvent.click(screen.getByRole("button", { name: "finish write" }));
  exits().forEach((button) => expect(button).toBeEnabled());
  fireEvent.keyDown(document, { key: "Escape" });
  expect(screen.getByTestId("path")).toHaveTextContent(/^\/modules$/);
});

test("mounts the module's power feed", () => {
  const { hardware } = moduleFixture();
  seedHardware(hardware);
  const topology = hardware.topology as ContainerTopology;
  const tank = [...topology.tanks.values()][0];
  const module = [...topology.modules.values()][0];
  render(
    <MemoryRouter>
      <ModuleModal module={module} tank={tank} topology={topology} />
    </MemoryRouter>,
  );
  expect(screen.getByTestId("module-power-feed")).toHaveTextContent(module.id);
});

const poolFixture = () => {
  const boardOne = "aa:bb:cc:00:00:01";
  const boardThree = "aa:bb:cc:00:00:03";
  const installed = [boardOne, boardThree];
  const slot = (position: number, macAddress: string) => ({
    occupied: true,
    hashboard: { macAddress, location: { hashboardPosition: position } },
  });
  const { hardware } = toCanonicalContainer(
    {
      containerMap: {
        tanks: [
          {
            id: 1,
            modules: [
              { id: 1, slots: [slot(1, boardOne), { occupied: false }, slot(3, boardThree)] },
              { id: 2, slots: [slot(1, "aa:bb:cc:00:00:04")] },
            ],
          },
        ],
      },
    },
    {},
    {},
    "ct1-story",
    NaN,
  );
  const store = useMinerStore.getState();
  store.systemInfo.setSystemInfo(toCanonicalSystemInfo({ info: { id: "ct1-story", product: "CT1" } }));
  seedHardware(hardware);
  const topology = hardware.topology as ContainerTopology;
  const tank = [...topology.tanks.values()][0];
  const module = [...topology.modules.values()][0];
  poolAssignment.inspect.mockResolvedValue({
    savedPools: [],
    mixedConfigurations: false,
    capacity: { groupsUsed: 1, maxGroups: 5, maxBoards: 9, maxPools: 3 },
  });
  poolAssignment.inspectWorkerNames.mockResolvedValue([]);
  return { installed, module, tank, topology };
};

test("uses the action bar to select the installed boards and open either pool action", async () => {
  const { installed, module, tank, topology } = poolFixture();
  render(
    <MemoryRouter>
      <ModuleModal module={module} tank={tank} topology={topology} keepHashboardsInModal />
    </MemoryRouter>,
  );
  expect(screen.queryByTestId("action-bar")).not.toBeInTheDocument();
  const first = screen.getByRole("checkbox", { name: "Select Board 1" });
  const third = screen.getByRole("checkbox", { name: "Select Board 3" });
  fireEvent.click(first);
  const bar = within(await screen.findByTestId("action-bar"));
  expect(bar.getByText("1 hashboard selected")).toBeInTheDocument();

  // The module menu always targets the full module, even with one board selected below.
  fireEvent.click(screen.getByRole("button", { name: "Actions for T1-P1" }));
  const moduleMenu = within(await screen.findByTestId("module-detail-actions-popover"));
  fireEvent.click(moduleMenu.getByText("Edit pool configuration"));
  await waitFor(() =>
    expect(poolAssignment.inspect).toHaveBeenCalledWith({ macs: installed, modules: [installed] }, expect.anything()),
  );
  const modulePicker = await screen.findByRole("dialog", { name: "Edit pool configuration" });
  fireEvent.click(within(modulePicker).getByRole("button", { name: "Cancel" }));
  poolAssignment.inspect.mockClear();

  const selectAll = bar.getByRole("button", { name: "Select all" });
  fireEvent.click(selectAll);
  expect(selectAll).toBeInTheDocument();
  expect(bar.getByText("2 hashboards selected")).toBeInTheDocument();
  expect(first).toBeChecked();
  expect(third).toBeChecked();
  expect(screen.queryByRole("checkbox", { name: "Select Board 2" })).not.toBeInTheDocument();

  const menu = () => bar.getByRole("button", { name: "Actions for selected hashboards" });
  const target = { macs: installed, modules: [installed] };
  fireEvent.click(menu());
  const actions = within(await screen.findByTestId("selected-hashboard-actions-popover"));
  expect(actions.getByText("Update worker names")).toBeInTheDocument();
  fireEvent.click(actions.getByText("Edit pool configuration"));
  await waitFor(() => expect(poolAssignment.inspect).toHaveBeenCalledWith(target, expect.anything()));
  const picker = await screen.findByRole("dialog", { name: "Edit pool configuration" });
  fireEvent.click(within(picker).getByRole("button", { name: "Cancel" }));

  fireEvent.click(menu());
  fireEvent.click(
    within(await screen.findByTestId("selected-hashboard-actions-popover")).getByText("Update worker names"),
  );
  await waitFor(() => expect(poolAssignment.inspectWorkerNames).toHaveBeenCalledWith(target, expect.anything()));
  const editor = await screen.findByRole("dialog", { name: "Update worker names" });
  fireEvent.click(within(editor).getByRole("button", { name: "Close update worker names" }));

  const moduleDialog = screen.getByRole("dialog", { name: "Modules" });
  fireEvent.click(within(moduleDialog).getAllByRole("button", { name: "View" })[0]);
  const boardDialog = screen.getByRole("dialog", { name: "Hashboards" });
  expect(moduleDialog).toHaveAttribute("inert");
  expect(screen.queryByRole("button", { name: "Actions for selected hashboards" })).not.toBeInTheDocument();
  fireEvent.click(within(boardDialog).getByRole("button", { name: "Back to module" }));
  expect(bar.getByText("2 hashboards selected")).toBeInTheDocument();

  fireEvent.click(bar.getByRole("button", { name: "Select none" }));
  expect(screen.queryByTestId("action-bar")).not.toBeInTheDocument();
  expect(first).not.toBeChecked();
  expect(third).not.toBeChecked();
});

test("board pool actions require a complete module map and include the other boards in the check", async () => {
  const { installed, module, tank, topology } = poolFixture();
  const view = (incomplete: boolean) => {
    const current = { ...module, incompleteHashboardMap: incomplete };
    const modules = new Map(topology.modules).set(module.id, current);
    return (
      <MemoryRouter>
        <ModuleModal module={current} tank={tank} topology={{ ...topology, modules }} />
      </MemoryRouter>
    );
  };
  poolAssignment.inspect.mockClear();
  const { rerender } = render(view(false));
  fireEvent.click(screen.getByRole("button", { name: "Actions for Board 1" }));
  fireEvent.click(await screen.findByText("Edit pool configuration"));
  await waitFor(() =>
    expect(poolAssignment.inspect).toHaveBeenCalledWith(
      { macs: [installed[0]], modules: [installed] },
      expect.anything(),
    ),
  );
  const picker = await screen.findByRole("dialog", { name: "Edit pool configuration" });
  fireEvent.click(within(picker).getByRole("button", { name: "Cancel" }));
  fireEvent.click(screen.getByRole("checkbox", { name: "Select Board 1" }));
  expect(await screen.findByTestId("action-bar")).toBeVisible();
  rerender(view(true));
  expect(screen.queryByTestId("action-bar")).not.toBeInTheDocument();
  expect(screen.getByRole("checkbox", { name: "Select Board 1" })).toBeDisabled();
  fireEvent.click(screen.getByRole("button", { name: "Actions for Board 1" }));
  expect((await screen.findByText("Edit pool configuration")).closest("button")).toBeDisabled();
  expect(screen.getByText("Update worker name").closest("button")).toBeDisabled();
  expect(screen.getAllByText(/every hashboard in the module/)).toHaveLength(2);
});

test("preserves the voltage outcome while a board dialog covers the module", () => {
  const { hardware } = moduleFixture();
  seedHardware(hardware);
  const topology = hardware.topology as ContainerTopology;
  const tank = [...topology.tanks.values()][0];
  const module = [...topology.modules.values()][0];
  render(
    <MemoryRouter>
      <ModuleModal module={module} tank={tank} topology={topology} keepHashboardsInModal />
    </MemoryRouter>,
  );
  const dialog = screen.getByRole("dialog", { name: "Modules" });
  fireEvent.click(within(dialog).getByRole("button", { name: "finish write" }));
  fireEvent.click(within(dialog).getAllByRole("button", { name: "View" })[0]);
  expect(screen.getByRole("dialog", { name: "Hashboards" })).toBeInTheDocument();
  expect(dialog).toBeInTheDocument();
  expect(dialog).toHaveAttribute("inert");
  expect(dialog).toHaveAttribute("aria-hidden", "true");
  fireEvent.click(screen.getByRole("button", { name: "Back to module" }));
  expect(screen.getByRole("dialog", { name: "Modules" })).toBe(dialog);
  expect(dialog).not.toHaveAttribute("inert");
  expect(within(dialog).getByText("Partial voltage apply")).toBeInTheDocument();
});
