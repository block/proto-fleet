import { render, screen } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import userEvent from "@testing-library/user-event";
import { PoolAssignmentsContext } from "./assignmentContext";
import { usePoolAssignmentProgress } from "./assignmentProgress";
import { BoardPoolConfigurationCell } from "./BoardPoolConfigurationCell";
import { PoolRecoveryStatus } from "./PoolRecoveryStatus";
import { EquipmentAssignmentSchema } from "@/protoFleet/api/generated/poolconfigurations/v1/poolconfigurations_pb";

vi.mock("@/protoFleet/features/hostedAccounts/AccountScope", () => ({ useAccountScope: () => undefined }));
beforeEach(() => usePoolAssignmentProgress.setState({ jobs: [], detailsSelection: undefined }));

it.each([
  ["verified", "write_uncertain", "Needs attention", "Production"],
  ["different", "write_uncertain", "Needs attention", "Settings differ"],
  ["failed", "interrupted", "Hashing", "Not verified"],
  ["applying", "", "Hashing", "Updating…"],
  ["verified", "update_in_progress", "Hashing", "Updating…"],
])("separates %s / %s from the pool comparison", async (state, resultCode, health, poolStatus) => {
  const board = create(EquipmentAssignmentSchema, {
    moduleId: 1n,
    hashboardId: 11n,
    installationId: 101n,
    configurationId: "config",
    name: "Production",
    state,
    resultCode,
  });
  render(
    <PoolAssignmentsContext.Provider
      value={{
        boards: [board],
        byId: new Map(),
        byIdentifier: new Map(),
        readable: true,
        loading: false,
        error: null,
        refresh: vi.fn(),
      }}
    >
      <PoolRecoveryStatus hashboardId={11n}>
        <span>Hashing</span>
      </PoolRecoveryStatus>
      <BoardPoolConfigurationCell hashboardId={11n} />
    </PoolAssignmentsContext.Provider>,
  );
  expect(screen.getByText(health)).toBeVisible();
  expect(screen.getByText(poolStatus)).toBeVisible();
  if (health === "Needs attention") {
    await userEvent.click(screen.getByRole("button", { name: health }));
    expect(usePoolAssignmentProgress.getState().detailsSelection?.hashboardIds).toEqual([11n]);
  }
});

it("selects only the miner when opening recovery details", async () => {
  const miner = create(EquipmentAssignmentSchema, {
    deviceIdentifier: "miner-a",
    state: "verified",
    resultCode: "write_uncertain",
  });
  render(
    <PoolAssignmentsContext.Provider
      value={{
        boards: [],
        byId: new Map(),
        byIdentifier: new Map([["miner-a", miner]]),
        readable: true,
        loading: false,
        error: null,
        refresh: vi.fn(),
      }}
    >
      <PoolRecoveryStatus deviceIdentifier="miner-a">Hashing</PoolRecoveryStatus>
    </PoolAssignmentsContext.Provider>,
  );
  await userEvent.click(screen.getByRole("button", { name: "Needs attention" }));
  expect(usePoolAssignmentProgress.getState().detailsSelection).toEqual({
    accountId: "",
    deviceIdentifiers: ["miner-a"],
    moduleIds: undefined,
    hashboardIds: undefined,
  });
});
