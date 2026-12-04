import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import MiningActionsMenu from "./MiningActionsMenu";
import { EntityKind, InventoryItemSchema } from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";

const mocks = vi.hoisted(() => ({
  permissions: [] as string[],
  options: vi.fn(),
  rename: vi.fn(),
  toast: vi.fn(),
  updateToast: vi.fn(),
}));
vi.mock(import("@/protoFleet/store"), async (importOriginal) => ({
  ...(await importOriginal()),
  usePermissions: () => mocks.permissions,
}));
vi.mock("@/protoFleet/api/clients", () => ({
  containersClient: { getModuleMiningOptions: mocks.options, renameModule: mocks.rename },
}));
vi.mock("@/shared/features/toaster", () => ({
  pushToast: mocks.toast,
  updateToast: mocks.updateToast,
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
  return screen.getByTestId("rename-miner-input");
};

beforeEach(() => {
  vi.clearAllMocks();
  mocks.permissions = ["miner:rename"];
  mocks.toast.mockReturnValue(1);
  mocks.options.mockResolvedValue({ canStart: false, canStop: false, unavailableReason: "" });
  mocks.rename.mockResolvedValue({});
});

it("renames one module and refreshes the list", async () => {
  const refresh = vi.fn();
  render(<MiningActionsMenu kind="module" items={[modules[0]]} onRefresh={refresh} />);
  const input = await openRename();
  expect(screen.getByText("Rename module")).toBeInTheDocument();
  expect(input).toHaveValue("North T1 M2");
  fireEvent.change(input, { target: { value: "  Spare PSU bay " } });
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(refresh).toHaveBeenCalledOnce());
  expect(mocks.rename).toHaveBeenCalledExactlyOnceWith({ moduleId: 11n, name: "Spare PSU bay" });
  expect(mocks.updateToast).toHaveBeenLastCalledWith(1, { message: "Module renamed", status: "success" });
});

it("clears the name with an empty value", async () => {
  render(<MiningActionsMenu kind="module" items={[modules[0]]} />);
  const input = await openRename();
  expect(screen.getByText("Leave the name empty to use the default name.")).toBeInTheDocument();
  fireEvent.change(input, { target: { value: "" } });
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(mocks.rename).toHaveBeenCalledExactlyOnceWith({ moduleId: 11n, name: "" }));
});

it("reports a rejected rename without a refresh", async () => {
  mocks.rename.mockRejectedValue(new Error("permission denied"));
  const refresh = vi.fn();
  render(<MiningActionsMenu kind="module" items={[modules[0]]} onRefresh={refresh} />);
  fireEvent.change(await openRename(), { target: { value: "Spare PSU bay" } });
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() =>
    expect(mocks.updateToast).toHaveBeenLastCalledWith(
      1,
      expect.objectContaining({ status: "error", message: expect.stringContaining("Failed to rename module") }),
    ),
  );
  expect(refresh).not.toHaveBeenCalled();
});

it("offers Rename only for one module and with the rename permission", async () => {
  const { unmount } = render(<MiningActionsMenu kind="module" items={modules} />);
  fireEvent.click(screen.getByRole("button", { name: "Actions for 2 selected modules" }));
  await waitFor(() => expect(mocks.options).toHaveBeenCalled());
  expect(screen.queryByRole("button", { name: "Rename" })).not.toBeInTheDocument();
  unmount();

  mocks.permissions = [];
  render(<MiningActionsMenu kind="module" items={[modules[0]]} />);
  fireEvent.click(screen.getByRole("button", { name: "Actions for North T1 M2" }));
  await waitFor(() => expect(mocks.options).toHaveBeenCalledTimes(2));
  expect(screen.queryByRole("button", { name: "Rename" })).not.toBeInTheDocument();
});
