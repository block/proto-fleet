import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import ContainerRenameDialog from "./ContainerRenameDialog";
import { ContainerSchema } from "@/protoFleet/api/generated/containers/v1/containers_pb";

const mocks = vi.hoisted(() => ({ rename: vi.fn(), bump: vi.fn(), auth: vi.fn(), toast: vi.fn() }));
vi.mock("@/protoFleet/api/clients", () => ({ containersClient: { renameContainer: mocks.rename } }));
vi.mock("@/protoFleet/store", () => ({ useAuthErrors: () => ({ handleAuthErrors: mocks.auth }) }));
vi.mock("@/protoFleet/store/useFleetStore", () => ({
  useFleetStore: (selector: (state: unknown) => unknown) => selector({ ui: { bumpSitesRevision: mocks.bump } }),
}));
vi.mock("@/shared/features/toaster", () => ({ pushToast: mocks.toast, STATUSES: { success: "success" } }));

const container = create(ContainerSchema, { deviceIdentifier: "controller-1", name: "Container SN-1" });
const renderDialog = () => {
  const close = vi.fn();
  const renamed = vi.fn();
  render(<ContainerRenameDialog container={container} onClose={close} onRenamed={renamed} />);
  return { close, renamed };
};
const type = (value: string) => fireEvent.change(screen.getByRole("textbox"), { target: { value } });
const save = () => fireEvent.click(screen.getByRole("button", { name: "Save" }));

beforeEach(() => {
  vi.clearAllMocks();
  mocks.rename.mockResolvedValue({ name: "North yard" });
});

describe("Container rename", () => {
  it("saves the trimmed name, refreshes container data, and closes", async () => {
    const { close, renamed } = renderDialog();
    type("  North yard ");
    save();
    await waitFor(() => expect(close).toHaveBeenCalledOnce());
    expect(mocks.rename).toHaveBeenCalledWith({ deviceIdentifier: "controller-1", name: "North yard" });
    expect(mocks.bump).toHaveBeenCalledOnce();
    expect(renamed).toHaveBeenCalledOnce();
    expect(mocks.toast).toHaveBeenCalledWith({ message: "Container renamed", status: "success" });
  });

  it("closes without a request when the name is unchanged", () => {
    const { close } = renderDialog();
    save();
    expect(close).toHaveBeenCalledOnce();
    expect(mocks.rename).not.toHaveBeenCalled();
  });

  it("clears the custom name when the field is empty", async () => {
    const { close } = renderDialog();
    type("");
    save();
    await waitFor(() => expect(close).toHaveBeenCalledOnce());
    expect(mocks.rename).toHaveBeenCalledWith({ deviceIdentifier: "controller-1", name: "" });
    expect(mocks.toast).toHaveBeenCalledWith({ message: "Container name reset", status: "success" });
  });

  it("stays open and shows the error when the rename is rejected", async () => {
    mocks.rename.mockRejectedValueOnce(new Error("Permission denied at this site"));
    const { close, renamed } = renderDialog();
    type("North yard");
    save();
    expect(await screen.findByRole("alert")).toHaveTextContent("Permission denied at this site");
    expect(close).not.toHaveBeenCalled();
    expect(renamed).not.toHaveBeenCalled();
    expect(mocks.bump).not.toHaveBeenCalled();
    expect(mocks.toast).not.toHaveBeenCalled();
  });
});
