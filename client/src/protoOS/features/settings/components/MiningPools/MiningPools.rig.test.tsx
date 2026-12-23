import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import MiningPools from "./MiningPools";
import { MdkV1Adapter } from "@/protoOS/api/adapters/mdkV1/MdkV1Adapter";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { MinerHostingStub } from "@/protoOS/tests/MinerHostingStub";
import { Toaster } from "@/shared/features/toaster";

// The rig API, so that each test covers a pool from the reply of the rig to the next write.
const client = { listPools: vi.fn(), createPools: vi.fn(), editPool: vi.fn() };
const adapter = new MdkV1Adapter(client as never);
const threePools = [
  { name: "Primary", url: "stratum+tcp://primary.example:3333", v2_authority_pubkey: "" },
  { name: "Backup", url: "stratum2+tcp://backup.example:3336", v2_authority_pubkey: "authority-key" },
  { name: "Reserve", url: "stratum+tcp://reserve.example:3333", v2_authority_pubkey: "" },
].map((pool, id) => ({ ...pool, id, priority: id, user: "account.rig1", status: "Active" }));
/** The pools that the rig returns. */
let rigPools: typeof threePools;
/** The full configuration that the rig needs for a pool. */
const configOf = ({ name, url, user, v2_authority_pubkey }: (typeof threePools)[number], priority: number) => ({
  name,
  url,
  username: user,
  password: "",
  priority,
  v2_authority_pubkey,
});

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
const renamePool = (index: number) => {
  fireEvent.click(poolRows()[index]);
  fireEvent.change(screen.getByTestId(`pool-name-${index}-input`), { target: { value: "Renamed" } });
  fireEvent.click(screen.getByTestId("pool-save-button"));
};
// The page sends the pools 500 ms after the last change.
const sendChanges = () => act(() => vi.advanceTimersByTimeAsync(500));

beforeEach(() => {
  vi.resetAllMocks();
  vi.useFakeTimers({ shouldAdvanceTime: true });
  useMinerStore.setState(useMinerStore.getInitialState(), true);
  rigPools = threePools;
  client.listPools.mockImplementation(async () => ({ data: { pools: [...rigPools] } }));
});
afterEach(() => {
  vi.useRealTimers();
});

test.each([0, 1, 2])("deleting pool %i of three keeps only the other two on the rig", async (index) => {
  const remaining = threePools.filter((_, position) => position !== index);
  client.createPools.mockImplementation(async () => {
    rigPools = remaining;
  });
  await renderPools();

  deletePool(index);
  await sendChanges();

  expect(client.createPools).toHaveBeenCalledExactlyOnceWith(remaining.map(configOf), expect.anything());
  expect(client.editPool).not.toHaveBeenCalled();
  expect(poolRows()).toHaveLength(2);
  expect(screen.getByText("Pool removed")).toBeInTheDocument();
  expect(screen.queryByText("Saved")).not.toBeInTheDocument();
});

test("a failed delete restores the list, and the next save shows its result", async () => {
  client.createPools.mockRejectedValue({ status: 500, error: { message: "Pool update failed." } });
  await renderPools();

  deletePool(0);
  expect(poolRows()).toHaveLength(2);
  await sendChanges();
  expect(screen.getByText("Your changes were not saved")).toBeInTheDocument();
  expect(screen.getByText("Pool update failed.")).toBeInTheDocument();
  expect(poolRows()).toHaveLength(3);

  renamePool(0);
  await sendChanges();
  expect(client.editPool).toHaveBeenCalledOnce();
  expect(screen.getByText("Saved")).toBeInTheDocument();
});

test("renames a Stratum V2 pool with its saved authority key", async () => {
  await renderPools();

  renamePool(1);
  await sendChanges();

  expect(client.editPool).toHaveBeenCalledExactlyOnceWith(
    { id: 1 },
    { ...configOf(threePools[1], 1), name: "Renamed" },
    expect.anything(),
  );
  expect(client.createPools).not.toHaveBeenCalled();
});
