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
const renderDialog = (target = container) => {
  const close = vi.fn();
  const renamed = vi.fn();
  const dialog = (current: typeof container) => (
    <ContainerRenameDialog container={current} onClose={close} onRenamed={renamed} />
  );
  const { rerender } = render(dialog(target));
  return { close, renamed, refresh: (current: typeof container) => rerender(dialog(current)) };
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

  it("does not store the generated name of a container with no serial", () => {
    const { close } = renderDialog(create(ContainerSchema, { deviceIdentifier: "controller-1", name: "Container " }));
    save();
    expect(close).toHaveBeenCalledOnce();
    expect(mocks.rename).not.toHaveBeenCalled();
  });

  it("keeps the draft when a refresh changes the container name", async () => {
    const { close, refresh } = renderDialog();
    type("North yard");
    refresh(create(ContainerSchema, { deviceIdentifier: "controller-1", name: "South yard" }));
    expect(screen.getByRole("textbox")).toHaveValue("North yard");
    save();
    await waitFor(() => expect(close).toHaveBeenCalledOnce());
    expect(mocks.rename).toHaveBeenCalledWith({ deviceIdentifier: "controller-1", name: "North yard" });
  });

  it("is a named dialog that keeps keyboard focus", () => {
    renderDialog();
    const dialog = screen.getByRole("dialog", { name: "Rename container" });
    expect(dialog).toHaveAttribute("aria-modal", "true");
    expect(dialog).toContainElement(document.activeElement as HTMLElement);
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
