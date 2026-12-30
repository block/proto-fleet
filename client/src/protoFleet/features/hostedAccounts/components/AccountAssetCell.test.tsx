import { render, screen } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import userEvent from "@testing-library/user-event";
import { AccountAssetCell } from "./AccountAssetCell";
import { AccountAssetSchema, MiningAssetKind } from "@/protoFleet/api/generated/hosted/v1/hosted_pb";
import { EquipmentAssignmentSchema } from "@/protoFleet/api/generated/poolconfigurations/v1/poolconfigurations_pb";
import { PoolAssignmentsContext } from "@/protoFleet/features/poolConfigurations/assignmentContext";
import { usePoolAssignmentProgress } from "@/protoFleet/features/poolConfigurations/assignmentProgress";

vi.mock("@/protoFleet/features/hostedAccounts/AccountScope", () => ({
  useAccountScope: () => ({ account: { accountId: "client" } }),
}));
beforeEach(() => usePoolAssignmentProgress.setState({ jobs: [], detailsSelection: undefined }));

it("shows the current position when a module name ends in a previous position", () => {
  const asset = create(AccountAssetSchema, {
    kind: MiningAssetKind.MODULE,
    name: "North T1 M2",
    available: true,
    tankPosition: 2,
    position: 1,
  });
  render(<AccountAssetCell asset={asset} column="name" />);
  expect(screen.getByText("North T1 M2")).toBeVisible();
  expect(screen.getByText("T2 M1")).toBeVisible();
});

it.each([MiningAssetKind.MINER, MiningAssetKind.HASHBOARD])(
  "shows recovery independently of verified pools for account asset %s",
  async (kind) => {
    const asset = create(AccountAssetSchema, { kind, id: 11n, state: "active", available: true });
    const assignment = create(EquipmentAssignmentSchema, {
      deviceId: 11n,
      hashboardId: 11n,
      installationId: kind === MiningAssetKind.HASHBOARD ? 101n : 0n,
      configurationId: "config",
      name: "Production",
      state: "verified",
      resultCode: "write_uncertain",
    });
    render(
      <PoolAssignmentsContext.Provider
        value={{
          boards: [assignment],
          byId: new Map([["11", assignment]]),
          byIdentifier: new Map(),
          readable: true,
          loading: false,
          error: null,
          refresh: vi.fn(),
        }}
      >
        <AccountAssetCell asset={asset} column="status" />
        <AccountAssetCell asset={asset} column="poolConfiguration" />
      </PoolAssignmentsContext.Provider>,
    );
    expect(screen.getByText("Production")).toBeVisible();
    await userEvent.click(screen.getByRole("button", { name: "Needs attention" }));
    expect(usePoolAssignmentProgress.getState().detailsSelection).toEqual({
      accountId: "client",
      deviceIdentifiers: undefined,
      deviceIds: kind === MiningAssetKind.MINER ? [11n] : undefined,
      moduleIds: undefined,
      hashboardIds: kind === MiningAssetKind.HASHBOARD ? [11n] : undefined,
    });
  },
);
