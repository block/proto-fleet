import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import HashboardPoolAction from "./HashboardPoolAction";
import { MiningGroupObservationSchema } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import {
  HashboardReadingSchema,
  HashboardSlotSchema,
} from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";

const mocks = vi.hoisted(() => ({ options: vi.fn(), permissions: [] as string[], dialog: vi.fn() }));
vi.mock("@/protoFleet/api/clients", () => ({
  containersClient: { getModuleMiningOptions: mocks.options },
}));
vi.mock("@/protoFleet/store", async (original) => ({
  ...(await original<typeof import("@/protoFleet/store")>()),
  usePermissions: () => mocks.permissions,
}));
vi.mock("./GroupMiningDialog", () => ({
  default: (props: unknown) => {
    mocks.dialog(props);
    return <div>Group confirmation</div>;
  },
}));
vi.mock("@/shared/components/Popover/usePopoverPosition", () => ({
  default: () => ({ popoverRef: { current: null }, popoverStyle: {}, popoverAnimation: "" }),
}));
const groups = create(MiningGroupObservationSchema, { supported: true, enabled: true });
const slot = create(HashboardSlotSchema, {
  position: 1,
  occupancy: "occupied",
  board: { hashboardId: 101n, installationId: 21n, moduleId: 11n },
});
beforeEach(() => {
  vi.clearAllMocks();
  mocks.permissions = [];
  mocks.options.mockReset().mockResolvedValue({ canStart: false, canStop: false });
});
it.each([true, false])("shows site-only %s mining authority and opens group review", async (mining) => {
  mocks.options.mockResolvedValue({ canStart: mining, canStop: !mining });
  render(<HashboardPoolAction deviceIdentifier="north" groups={groups} slot={slot} />);
  fireEvent.click(await screen.findByRole("button", { name: "Actions for hashboard 1" }));
  const action = mining ? "Start mining group" : "Stop mining group";
  expect(screen.queryByRole("button", { name: mining ? "Stop mining group" : "Start mining group" })).toBeNull();
  expect(mocks.dialog).not.toHaveBeenCalled();
  fireEvent.click(await screen.findByRole("button", { name: action }));
  await screen.findByText("Group confirmation");
  expect(mocks.options).toHaveBeenCalledWith({ moduleIds: [11n] }, expect.anything());
  expect(mocks.dialog).toHaveBeenCalledWith(expect.objectContaining({ hashboardIds: [101n], mining }));
});
it("honors a site denial even with organization-wide grants", async () => {
  mocks.permissions = ["miner:start_mining", "miner:stop_mining"];
  render(<HashboardPoolAction deviceIdentifier="north" groups={groups} slot={slot} />);
  await waitFor(() => expect(mocks.options).toHaveBeenCalled());
  expect(screen.queryByRole("button", { name: "Actions for hashboard 1" })).toBeNull();
});
it("discards a late capability response when the board changes", async () => {
  let resolve!: (value: { canStart: boolean; canStop: boolean }) => void;
  mocks.options.mockReturnValueOnce(new Promise((done) => (resolve = done)));
  const view = render(<HashboardPoolAction deviceIdentifier="north" groups={groups} slot={slot} />);
  await waitFor(() => expect(mocks.options).toHaveBeenCalledOnce());
  const swapped = create(HashboardSlotSchema, {
    ...slot,
    board: create(HashboardReadingSchema, { hashboardId: 102n, installationId: 22n, moduleId: 12n }),
  });
  view.rerender(<HashboardPoolAction deviceIdentifier="north" groups={groups} slot={swapped} />);
  await waitFor(() => expect(mocks.options).toHaveBeenCalledTimes(2));
  await act(async () => resolve({ canStart: true, canStop: true }));
  expect(screen.queryByRole("button", { name: "Actions for hashboard 1" })).toBeNull();
});
it("clears known capabilities if a menu refresh is denied", async () => {
  mocks.options.mockResolvedValueOnce({ canStart: true, canStop: true });
  mocks.options.mockRejectedValueOnce(new ConnectError("Permission removed", Code.PermissionDenied));
  render(<HashboardPoolAction deviceIdentifier="north" groups={groups} slot={slot} />);
  fireEvent.click(await screen.findByRole("button", { name: "Actions for hashboard 1" }));
  await waitFor(() => expect(screen.queryByRole("button", { name: "Start mining group" })).toBeNull());
  expect(mocks.dialog).not.toHaveBeenCalled();
});
it("does not read mining options when group mode is disabled", async () => {
  render(<HashboardPoolAction deviceIdentifier="north" slot={slot} />);
  await act(async () => {});
  expect(mocks.options).not.toHaveBeenCalled();
});
