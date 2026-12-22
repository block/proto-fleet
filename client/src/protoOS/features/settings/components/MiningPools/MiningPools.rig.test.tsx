import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import MiningPools from "./MiningPools";
import { MdkV1Adapter } from "@/protoOS/api/adapters/mdkV1/MdkV1Adapter";
import { asPoolId, type PoolInfo } from "@/protoOS/store/contract";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { MinerHostingStub } from "@/protoOS/tests/MinerHostingStub";
import { Toaster } from "@/shared/features/toaster";

const adapter = MdkV1Adapter.fromConfig({ baseUrl: "" });
const threePools: PoolInfo[] = ["Primary", "Backup", "Reserve"].map((name, priority) => ({
  id: asPoolId(`pool:${priority}`),
  name,
  url: `stratum+tcp://${name.toLowerCase()}.example:3333`,
  username: "account.rig1",
  priority,
  status: "Active",
}));
/** The pools that the rig returns. */
let rigPools: PoolInfo[];

const renderPools = async () => {
  render(
    <MinerHostingStub adapter={adapter} adapterId="mdk-v1">
      <MiningPools />
      <Toaster />
    </MinerHostingStub>,
  );
  await screen.findByTestId("pool-0-edit-button");
};
const poolRows = () => screen.getAllByTestId(/^pool-\d-edit-button$/);
const deletePool = (index: number) => {
  fireEvent.click(screen.getByTestId(`pool-${index}-actions-menu-button`));
  fireEvent.click(screen.getByTestId(`pool-${index}-delete-action`));
};
// The page sends the pools 500 ms after the last change.
const sendChanges = () => act(() => vi.advanceTimersByTimeAsync(500));

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  useMinerStore.setState(useMinerStore.getInitialState(), true);
  rigPools = threePools;
  vi.spyOn(adapter, "getPools").mockImplementation(async () => [...rigPools]);
});
afterEach(() => {
  vi.restoreAllMocks();
  vi.useRealTimers();
});

test.each([0, 1, 2])("deleting pool %i of three keeps only the other two on the rig", async (index) => {
  const remaining = threePools.filter((_, position) => position !== index);
  const createPools = vi.spyOn(adapter, "createPools").mockImplementation(async () => {
    rigPools = remaining;
  });
  const editPool = vi.spyOn(adapter, "editPool").mockResolvedValue(undefined);
  await renderPools();

  deletePool(index);
  await sendChanges();

  expect(createPools).toHaveBeenCalledOnce();
  expect(createPools.mock.calls[0][0]).toMatchObject(
    remaining.map(({ name, url, username }, priority) => ({ name, url, username, priority })),
  );
  expect(editPool).not.toHaveBeenCalled();
  expect(poolRows()).toHaveLength(2);
  expect(screen.getByText("Pool removed")).toBeInTheDocument();
  expect(screen.queryByText("Saved")).not.toBeInTheDocument();
});

test("a failed delete restores the list, and the next save shows its result", async () => {
  vi.spyOn(adapter, "createPools").mockRejectedValue({ status: 500, error: { message: "Pool update failed." } });
  const editPool = vi.spyOn(adapter, "editPool").mockResolvedValue(undefined);
  await renderPools();

  deletePool(0);
  expect(poolRows()).toHaveLength(2);
  await sendChanges();
  expect(screen.getByText("Your changes were not saved")).toBeInTheDocument();
  expect(screen.getByText("Pool update failed.")).toBeInTheDocument();
  expect(poolRows()).toHaveLength(3);

  fireEvent.click(poolRows()[0]);
  fireEvent.change(screen.getByTestId("pool-name-0-input"), { target: { value: "Renamed" } });
  fireEvent.click(screen.getByTestId("pool-save-button"));
  await sendChanges();
  expect(editPool).toHaveBeenCalledExactlyOnceWith(0, expect.objectContaining({ name: "Renamed" }), expect.anything());
  expect(screen.getByText("Saved")).toBeInTheDocument();
});
