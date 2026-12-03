import { MemoryRouter } from "react-router-dom";
import { render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import userEvent from "@testing-library/user-event";

import { type AccountScope, AccountScopeContext } from "../AccountScope";
import AccountAssetDiscrepancies from "./AccountAssetDiscrepancies";
import {
  type AccountMiningBucket,
  AccountSchema,
  AssetAssignmentIntent,
  type AssetDiscrepancy,
  AssetDiscrepancyCondition,
  AssetDiscrepancySchema,
  ListAccountAssetDiscrepanciesResponseSchema,
  ListAccountAssetsResponseSchema,
  MiningAssetKind,
} from "@/protoFleet/api/generated/hosted/v1/hosted_pb";
import { useFleetStore } from "@/protoFleet/store";
import { pushToast, STATUSES } from "@/shared/features/toaster";

vi.mock("@/shared/features/toaster", () => ({
  pushToast: vi.fn(),
  STATUSES: { success: "success" },
}));

const root = "11111111-1111-4111-8111-111111111111";
const clientAccount = "22222222-2222-4222-8222-222222222222";

const suggestedRow = create(AssetDiscrepancySchema, {
  condition: AssetDiscrepancyCondition.REPLACEMENT_SUGGESTED,
  oldBoard: { id: 11n, expectedRevision: 4n },
  oldBoardLabel: "Old board A",
  ownerAccountName: "Acme",
  lastContainerName: "Container 1",
  lastModuleId: 5n,
  lastPosition: 2,
  suggestedBoard: { id: 22n, expectedRevision: 7n },
  suggestedBoardLabel: "Spare board A",
  suggestedContainerName: "Container 1",
});

const suggestedRowB = create(AssetDiscrepancySchema, {
  condition: AssetDiscrepancyCondition.REPLACEMENT_SUGGESTED,
  oldBoard: { id: 33n, expectedRevision: 2n },
  oldBoardLabel: "Old board B",
  ownerAccountName: "Acme",
  suggestedBoard: { id: 44n, expectedRevision: 9n },
  suggestedBoardLabel: "Spare board B",
});

const uncertainRow = create(AssetDiscrepancySchema, {
  condition: AssetDiscrepancyCondition.NEEDS_REVIEW,
  oldBoard: { id: 55n, expectedRevision: 1n },
  oldBoardLabel: "Ambiguous board",
  ownerAccountName: "Acme",
  reason: "Two candidate boards share the last known slot.",
});

beforeEach(() => {
  useFleetStore.getState().auth.setPermissions([]);
  vi.mocked(pushToast).mockClear();
});
afterEach(() => {
  vi.restoreAllMocks();
});

function mount({
  discrepancies = [suggestedRow],
  inventoryAvailable = true,
  canManage = true,
  readOnly = false,
  suspended = false,
  replaceAccountHashboard = vi.fn().mockResolvedValue({}),
  assignAccountAssets = vi.fn().mockResolvedValue({}),
  listAccountAssets = vi.fn().mockResolvedValue(create(ListAccountAssetsResponseSchema, {})),
}: {
  discrepancies?: AssetDiscrepancy[];
  inventoryAvailable?: boolean;
  canManage?: boolean;
  readOnly?: boolean;
  suspended?: boolean;
  replaceAccountHashboard?: ReturnType<typeof vi.fn>;
  assignAccountAssets?: ReturnType<typeof vi.fn>;
  listAccountAssets?: ReturnType<typeof vi.fn>;
} = {}) {
  const client = {
    listAccountAssetDiscrepancies: vi
      .fn()
      .mockResolvedValue(
        create(ListAccountAssetDiscrepanciesResponseSchema, { discrepancies, inventoryAvailable, canManage }),
      ),
    replaceAccountHashboard,
    assignAccountAssets,
    listAccountAssets,
  };
  const onChanged = vi.fn();
  const scope: AccountScope = {
    account: create(AccountSchema, { accountId: root, depth: 0, effectiveCapabilities: 31n }),
    client: client as unknown as AccountScope["client"],
    signal: new AbortController().signal,
    readOnly,
    refreshAccount: vi.fn(),
    invalidateAccount: vi.fn(),
  };
  const child = { accountId: clientAccount, name: "Acme", suspended } as Pick<
    AccountMiningBucket,
    "accountId" | "name" | "suspended"
  >;
  render(
    <MemoryRouter>
      <AccountScopeContext.Provider value={scope}>
        <AccountAssetDiscrepancies child={child} onChanged={onChanged} />
      </AccountScopeContext.Provider>
    </MemoryRouter>,
  );
  return { client, onChanged };
}

describe("AccountAssetDiscrepancies", () => {
  it("shows an empty state when allocations match inventory", async () => {
    mount({ discrepancies: [] });
    expect(await screen.findByText("No discrepancies")).toBeInTheDocument();
    expect(screen.getByText("Acme's allocations match current inventory.")).toBeInTheDocument();
  });

  it("warns that the review is incomplete when inventory cannot be read", async () => {
    mount({ discrepancies: [], inventoryAvailable: false });
    expect(await screen.findByText(/Current inventory for one or more boards cannot be read/)).toBeInTheDocument();
  });

  it("transfers a reviewed suggestion with its exact board identities", async () => {
    const { client, onChanged } = mount();
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Review replacement" }));
    await user.click(screen.getByRole("button", { name: "Transfer allocation" }));
    await waitFor(() => expect(client.replaceAccountHashboard).toHaveBeenCalledOnce());
    expect(client.replaceAccountHashboard).toHaveBeenCalledWith({
      accountId: root,
      pairs: [{ oldBoard: suggestedRow.oldBoard, replacementBoard: suggestedRow.suggestedBoard }],
    });
    expect(pushToast).toHaveBeenCalledExactlyOnceWith({
      message: "Hashboard allocation transferred.",
      status: STATUSES.success,
    });
    expect(onChanged).toHaveBeenCalled();
  });

  it("confirms several selected replacements at once", async () => {
    const { client } = mount({ discrepancies: [suggestedRow, suggestedRowB] });
    const user = userEvent.setup();
    await user.click(await screen.findByRole("checkbox", { name: "Select Old board A for batch confirmation" }));
    await user.click(screen.getByRole("checkbox", { name: "Select Old board B for batch confirmation" }));
    await user.click(screen.getByRole("button", { name: "Confirm selected replacements" }));
    await user.click(screen.getByRole("button", { name: "Transfer 2 allocations" }));
    await waitFor(() => expect(client.replaceAccountHashboard).toHaveBeenCalledOnce());
    expect(client.replaceAccountHashboard).toHaveBeenCalledWith({
      accountId: root,
      pairs: [
        { oldBoard: suggestedRow.oldBoard, replacementBoard: suggestedRow.suggestedBoard },
        { oldBoard: suggestedRowB.oldBoard, replacementBoard: suggestedRowB.suggestedBoard },
      ],
    });
    expect(pushToast).toHaveBeenCalledExactlyOnceWith({
      message: "Transferred 2 hashboard allocations.",
      status: STATUSES.success,
    });
  });

  it("revokes an allocation back to host inventory", async () => {
    const { client } = mount();
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Revoke allocation" }));
    // The row button and the dialog confirm share the label; submit the dialog's.
    await screen.findByText("Revoke allocation?");
    const confirms = screen.getAllByRole("button", { name: "Revoke allocation" });
    await user.click(confirms[confirms.length - 1]);
    await waitFor(() => expect(client.assignAccountAssets).toHaveBeenCalledOnce());
    expect(client.assignAccountAssets).toHaveBeenCalledWith({
      accountId: root,
      childAccountId: clientAccount,
      intent: AssetAssignmentIntent.RECALL,
      assets: [{ kind: MiningAssetKind.HASHBOARD, id: 11n, expectedRevision: 4n }],
    });
    expect(pushToast).toHaveBeenCalledExactlyOnceWith({
      message: "Allocation revoked to host inventory.",
      status: STATUSES.success,
    });
  });

  it("shows an uncertain row's reason without a replacement shortcut", async () => {
    mount({ discrepancies: [uncertainRow] });
    expect(await screen.findByText("Two candidate boards share the last known slot.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Review replacement" })).not.toBeInTheDocument();
    expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
    // A manual choice and revoke are still available for an uncertain board.
    expect(screen.getByRole("button", { name: "Choose replacement" })).toBeInTheDocument();
  });

  it("surfaces a conflict notice when a reviewed proposal is rejected as stale", async () => {
    const { client, onChanged } = mount({
      replaceAccountHashboard: vi
        .fn()
        .mockRejectedValue(new ConnectError("Allocation changed", Code.FailedPrecondition)),
    });
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Review replacement" }));
    await user.click(screen.getByRole("button", { name: "Transfer allocation" }));
    expect(
      await screen.findByText("Allocations or inventory changed. Review the refreshed rows and confirm again."),
    ).toBeInTheDocument();
    expect(pushToast).not.toHaveBeenCalled();
    expect(onChanged).toHaveBeenCalled();
    expect(client.listAccountAssetDiscrepancies).toHaveBeenCalledTimes(2);
  });

  it("hides management actions when the host lacks delegate authority", async () => {
    mount({ canManage: false });
    await screen.findByText("Old board A");
    expect(screen.queryByRole("button", { name: "Review replacement" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Revoke allocation" })).not.toBeInTheDocument();
    expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
  });

  it("hides management actions for a suspended client", async () => {
    mount({ suspended: true });
    await screen.findByText("Old board A");
    expect(screen.queryByRole("button", { name: "Review replacement" })).not.toBeInTheDocument();
  });
});
