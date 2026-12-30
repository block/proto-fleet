import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import MiningActionsMenu from "./MiningActionsMenu";
import { EntityKind, InventoryItemSchema } from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";
import { useFleetStore } from "@/protoFleet/store/useFleetStore";

const mocks = vi.hoisted(() => ({
  permissions: [] as string[],
  options: vi.fn(),
  rename: vi.fn(),
  toast: vi.fn(),
}));
vi.mock(import("@/protoFleet/store"), async (importOriginal) => ({
  ...(await importOriginal()),
  usePermissions: () => mocks.permissions,
}));
vi.mock("@/protoFleet/api/clients", () => ({
  containersClient: {
    getModuleMiningOptions: mocks.options,
    getTankMiningOptions: mocks.options,
    renameModule: mocks.rename,
  },
}));
vi.mock("@/shared/features/toaster", () => ({
  pushToast: mocks.toast,
  STATUSES: { loading: "loading", success: "success", error: "error" },
}));
vi.mock("@/shared/components/Popover/usePopoverPosition", () => ({
  default: () => ({ popoverRef: { current: null }, popoverStyle: {}, popoverAnimation: "" }),
}));

const modules = [
  create(InventoryItemSchema, {
    ref: { kind: EntityKind.MODULE, id: 11n },
    name: "North T1 M2",
    deviceIdentifier: "north",
  }),
  create(InventoryItemSchema, {
    ref: { kind: EntityKind.MODULE, id: 12n },
    name: "North T1 M3",
    deviceIdentifier: "north",
  }),
];
const openRename = async () => {
  fireEvent.click(screen.getByRole("button", { name: "Actions for North T1 M2" }));
  fireEvent.click(await screen.findByRole("button", { name: "Rename" }));
  return screen.getByRole("textbox");
};
const save = () => fireEvent.click(screen.getByRole("button", { name: "Save" }));

const grants = ["site:read", "fleet:read", "miner:read", "miner:rename"];

beforeEach(() => {
  vi.clearAllMocks();
  useFleetStore.getState().auth.setPermissions([], {});
  mocks.permissions = grants;
  mocks.options.mockResolvedValue({ canStart: false, canStop: false, unavailableReason: "" });
  mocks.rename.mockResolvedValue({});
});

it("offers Rename only at the module's own site and sends its ID", async () => {
  mocks.permissions = [];
  useFleetStore.getState().auth.setPermissions([], { "7": { permissions: grants } });
  const { rerender } = render(<MiningActionsMenu kind="module" items={[{ ...modules[0], siteId: 7n }]} />);
  fireEvent.change(await openRename(), { target: { value: "Spare" } });
  save();
  await waitFor(() => expect(mocks.rename).toHaveBeenCalledExactlyOnceWith({ moduleId: 11n, name: "Spare" }));
  expect(mocks.options).not.toHaveBeenCalled();

  for (const siteId of [8n, undefined]) {
    rerender(<MiningActionsMenu kind="module" items={[{ ...modules[0], siteId }]} />);
    expect(screen.queryByRole("button", { name: "Actions for North T1 M2" })).not.toBeInTheDocument();
  }
});

it.each(grants)("does not use organization defaults to fill a missing %s at the module site", (missing) => {
  useFleetStore.getState().auth.setPermissions(grants, {
    "7": { permissions: grants.filter((key) => key !== missing) },
  });
  render(<MiningActionsMenu kind="module" items={[{ ...modules[0], siteId: 7n }]} />);
  expect(screen.queryByRole("button", { name: "Actions for North T1 M2" })).not.toBeInTheDocument();
});

it("does not reopen Rename when polling restores the module to its original site", async () => {
  mocks.permissions = [];
  useFleetStore.getState().auth.setPermissions([], {
    "7": { permissions: grants },
    "8": { permissions: grants.filter((key) => key !== "miner:rename") },
  });
  const menu = (siteId: bigint) => <MiningActionsMenu kind="module" items={[{ ...modules[0], siteId }]} />;
  const { rerender } = render(menu(7n));
  await openRename();
  rerender(menu(8n));
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  rerender(menu(7n));
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  expect(mocks.rename).not.toHaveBeenCalled();
});

it("renames one module and refreshes the list", async () => {
  const refresh = vi.fn();
  render(<MiningActionsMenu kind="module" items={[modules[0]]} onRefresh={refresh} />);
  const input = await openRename();
  expect(screen.getByRole("dialog", { name: "Rename module" })).toBeInTheDocument();
  expect(input).toHaveValue("North T1 M2");
  expect(screen.getByText(/until it moves or reports an identity/)).toBeVisible();
  fireEvent.change(input, { target: { value: "  Spare PSU bay " } });
  save();
  await waitFor(() => expect(refresh).toHaveBeenCalledOnce());
  expect(mocks.rename).toHaveBeenCalledExactlyOnceWith({ moduleId: 11n, name: "Spare PSU bay" });
  expect(mocks.toast).toHaveBeenCalledWith({ message: "Module renamed", status: "success" });
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "Rename module" })).not.toBeInTheDocument());
});

it("keeps the actions menu closed when Enter dismisses an unchanged name", async () => {
  render(<MiningActionsMenu kind="module" items={[modules[0]]} />);
  const input = await openRename();
  expect(fireEvent.keyDown(input, { key: "Enter" })).toBe(false);
  await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  expect(screen.getByRole("button", { name: "Actions for North T1 M2" })).toHaveFocus();
  expect(screen.queryByRole("button", { name: "Rename" })).not.toBeInTheDocument();
  expect(mocks.rename).not.toHaveBeenCalled();
});

it("clears the name with an empty value", async () => {
  render(<MiningActionsMenu kind="module" items={[{ ...modules[0], reportedId: "psu-11" }]} />);
  const input = await openRename();
  expect(screen.getByText(/stays with the module when it moves/)).toBeVisible();
  fireEvent.change(input, { target: { value: "" } });
  fireEvent.keyDown(input, { key: "Enter" });
  await waitFor(() => expect(mocks.rename).toHaveBeenCalledExactlyOnceWith({ moduleId: 11n, name: "" }));
  expect(mocks.toast).toHaveBeenCalledWith({ message: "Module name reset", status: "success" });
});

it("does not save an unedited name after a refresh changes the module name", async () => {
  const { rerender } = render(<MiningActionsMenu kind="module" items={[modules[0]]} />);
  await openRename();
  rerender(<MiningActionsMenu kind="module" items={[{ ...modules[0], name: "Renamed elsewhere" }]} />);
  save();
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "Rename module" })).not.toBeInTheDocument());
  expect(mocks.rename).not.toHaveBeenCalled();
});

it("shows a rejected rename in the dialog without a refresh", async () => {
  mocks.rename.mockRejectedValue(new Error("permission denied"));
  const refresh = vi.fn();
  render(<MiningActionsMenu kind="module" items={[modules[0]]} onRefresh={refresh} />);
  fireEvent.change(await openRename(), { target: { value: "Spare PSU bay" } });
  save();
  expect(await screen.findByRole("alert")).toHaveTextContent("Couldn't rename module");
  expect(refresh).not.toHaveBeenCalled();
  expect(mocks.toast).not.toHaveBeenCalled();
});

it("offers Rename only for one module and with the rename permission", async () => {
  // Blink LEDs keeps the menu available when Rename is not offered.
  mocks.permissions = [...grants, "miner:blink_led"];
  const { unmount } = render(<MiningActionsMenu kind="module" items={modules} />);
  fireEvent.click(screen.getByRole("button", { name: "Actions for 2 selected modules" }));
  expect(await screen.findByRole("button", { name: "Blink LEDs" })).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Rename" })).not.toBeInTheDocument();
  unmount();

  mocks.permissions = [...grants.filter((key) => key !== "miner:rename"), "miner:blink_led"];
  render(<MiningActionsMenu kind="module" items={[modules[0]]} />);
  fireEvent.click(screen.getByRole("button", { name: "Actions for North T1 M2" }));
  expect(await screen.findByRole("button", { name: "Blink LEDs" })).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Rename" })).not.toBeInTheDocument();
});

it("does not offer Rename for a tank", async () => {
  mocks.options.mockResolvedValue({ canStart: false, canStop: true, unavailableReason: "" });
  const tank = create(InventoryItemSchema, { ref: { kind: EntityKind.TANK, id: 11n }, name: "North T1" });
  render(<MiningActionsMenu kind="tank" items={[tank]} />);
  fireEvent.click(await screen.findByRole("button", { name: "Actions for North T1" }));
  await waitFor(() => expect(mocks.options).toHaveBeenCalled());
  expect(screen.queryByRole("button", { name: "Rename" })).not.toBeInTheDocument();
});
