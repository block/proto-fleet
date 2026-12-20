import { MemoryRouter } from "react-router-dom";
import { render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import userEvent from "@testing-library/user-event";

import { type AccountScope, AccountScopeContext } from "../AccountScope";
import AccountAssetReviewDialog from "./AccountAssetReviewDialog";
import {
  AccountSchema,
  AssetAssignmentIntent,
  type AssetDiscrepancy,
  AssetDiscrepancyCondition,
  AssetDiscrepancySchema,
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
  suggestedBoard: { id: 22n, expectedRevision: 7n },
  suggestedBoardLabel: "Spare board A",
});

const uncertainRow = create(AssetDiscrepancySchema, {
  condition: AssetDiscrepancyCondition.NEEDS_REVIEW,
  oldBoard: { id: 55n, expectedRevision: 1n },
  oldBoardLabel: "Ambiguous board",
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
  discrepancy = suggestedRow,
  canManage = true,
  replaceAccountHashboard = vi.fn().mockResolvedValue({}),
  assignAccountAssets = vi.fn().mockResolvedValue({}),
  listAccountAssets = vi.fn().mockResolvedValue(create(ListAccountAssetsResponseSchema, {})),
}: {
  discrepancy?: AssetDiscrepancy;
  canManage?: boolean;
  replaceAccountHashboard?: ReturnType<typeof vi.fn>;
  assignAccountAssets?: ReturnType<typeof vi.fn>;
  listAccountAssets?: ReturnType<typeof vi.fn>;
} = {}) {
  const client = { replaceAccountHashboard, assignAccountAssets, listAccountAssets };
  const onChanged = vi.fn();
  const onDismiss = vi.fn();
  const scope: AccountScope = {
    account: create(AccountSchema, { accountId: root, depth: 0, effectiveCapabilities: 31n }),
    client: client as unknown as AccountScope["client"],
    signal: new AbortController().signal,
    refreshAccount: vi.fn(),
    invalidateAccount: vi.fn(),
  };
  render(
    <MemoryRouter>
      <AccountScopeContext.Provider value={scope}>
        <AccountAssetReviewDialog
          discrepancy={discrepancy}
          child={{ accountId: clientAccount, name: "Acme" }}
          canManage={canManage}
          onChanged={onChanged}
          onDismiss={onDismiss}
        />
      </AccountScopeContext.Provider>
    </MemoryRouter>,
  );
  return { client, onChanged, onDismiss };
}

describe("AccountAssetReviewDialog", () => {
  it("explains a suggested replacement in plain language", () => {
    mount();
    expect(
      screen.getByText(
        "Old board A is no longer in current inventory, and the unallocated board Spare board A has appeared in its last known position.",
      ),
    ).toBeInTheDocument();
  });

  it("confirms a suggested replacement with its exact board identities", async () => {
    const { client, onChanged, onDismiss } = mount();
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Confirm replacement" }));
    await waitFor(() => expect(client.replaceAccountHashboard).toHaveBeenCalledOnce());
    expect(client.replaceAccountHashboard).toHaveBeenCalledWith({
      accountId: root,
      oldBoard: suggestedRow.oldBoard,
      replacementBoard: suggestedRow.suggestedBoard,
      fromDiscrepancy: true,
    });
    expect(pushToast).toHaveBeenCalledExactlyOnceWith({
      message: "Hashboard allocation transferred.",
      status: STATUSES.success,
    });
    expect(onChanged).toHaveBeenCalled();
    expect(onDismiss).toHaveBeenCalled();
  });

  it("revokes an allocation back to host inventory after confirmation", async () => {
    const { client } = mount();
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Revoke allocation" }));
    await screen.findByText("Revoke allocation?");
    const confirms = screen.getAllByRole("button", { name: "Revoke allocation" });
    await user.click(confirms[confirms.length - 1]);
    await waitFor(() => expect(client.assignAccountAssets).toHaveBeenCalledOnce());
    expect(client.assignAccountAssets).toHaveBeenCalledWith({
      accountId: root,
      childAccountId: clientAccount,
      intent: AssetAssignmentIntent.RECALL,
      fromDiscrepancy: true,
      assets: [{ kind: MiningAssetKind.HASHBOARD, id: 11n, expectedRevision: 4n }],
    });
    expect(pushToast).toHaveBeenCalledExactlyOnceWith({
      message: "Allocation revoked to host inventory.",
      status: STATUSES.success,
    });
  });

  it("offers manual choice and revoke for an uncertain board but no one-click confirm", () => {
    mount({ discrepancy: uncertainRow });
    expect(screen.getByText("Two candidate boards share the last known slot.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Confirm replacement" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Choose replacement" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Revoke allocation" })).toBeInTheDocument();
  });

  it("surfaces a conflict notice when a reviewed proposal is rejected as stale", async () => {
    const { client, onChanged, onDismiss } = mount({
      replaceAccountHashboard: vi
        .fn()
        .mockRejectedValue(new ConnectError("Allocation changed", Code.FailedPrecondition)),
    });
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Confirm replacement" }));
    expect(
      await screen.findByText("Allocations or inventory changed. Review the refreshed rows and try again."),
    ).toBeInTheDocument();
    expect(pushToast).not.toHaveBeenCalled();
    expect(onChanged).toHaveBeenCalled();
    expect(onDismiss).not.toHaveBeenCalled();
    void client;
  });

  it("opens the manual picker as an in-modal step and returns with the back arrow", async () => {
    mount();
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Choose replacement" }));
    expect(await screen.findByRole("button", { name: "Back" })).toBeInTheDocument();
    expect(screen.getByText("Replacement hashboard")).toBeInTheDocument();
    // No separate surface opened; the review title is gone while on this step.
    expect(screen.queryByText("Review discrepancy")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Back" }));
    expect(await screen.findByRole("button", { name: "Confirm replacement" })).toBeInTheDocument();
  });

  it("surfaces a server error in the dialog instead of silently failing", async () => {
    const { onDismiss } = mount({
      replaceAccountHashboard: vi
        .fn()
        .mockRejectedValue(new ConnectError("Enable mining groups before allocating hashboards.", Code.Internal)),
    });
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Confirm replacement" }));
    expect(await screen.findByText("Enable mining groups before allocating hashboards.")).toBeInTheDocument();
    expect(pushToast).not.toHaveBeenCalled();
    expect(onDismiss).not.toHaveBeenCalled();
  });

  it("hides every action when the host lacks delegate authority", () => {
    mount({ canManage: false });
    expect(screen.getByText(/Old board A is no longer in current inventory/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Confirm replacement" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Revoke allocation" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Choose replacement" })).not.toBeInTheDocument();
  });
});
