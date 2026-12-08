import { MemoryRouter } from "react-router-dom";
import { render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import userEvent from "@testing-library/user-event";

import { type AccountScope, AccountScopeContext } from "../AccountScope";
import AccountChildren from "./AccountChildren";
import {
  type Account,
  AccountSchema,
  ClientManagementSummarySchema,
  ListChildrenResponseSchema,
} from "@/protoFleet/api/generated/hosted/v1/hosted_pb";
import { useFleetStore } from "@/protoFleet/store";

const root = "11111111-1111-4111-8111-111111111111";

const child = (
  accountId: string,
  name: string,
  summary?: Partial<{ assetDiscrepancyCount: bigint; inventoryAvailable: boolean }>,
): Account =>
  create(AccountSchema, {
    accountId,
    name,
    depth: 1,
    capabilityCeiling: 1n,
    managementSummary: summary
      ? create(ClientManagementSummarySchema, {
          assetDiscrepancyCount: summary.assetDiscrepancyCount ?? 0n,
          inventoryAvailable: summary.inventoryAvailable ?? true,
        })
      : create(ClientManagementSummarySchema, { inventoryAvailable: true }),
  });

const clean = child("c-clean", "Clean Co", { assetDiscrepancyCount: 0n, inventoryAvailable: true });
const needsReview = child("c-review", "Review Co", { assetDiscrepancyCount: 3n, inventoryAvailable: true });
const unavailable = child("c-unavail", "Unavailable Co", { inventoryAvailable: false });

beforeEach(() => {
  useFleetStore.getState().auth.setPermissions([]);
});
afterEach(() => {
  vi.restoreAllMocks();
});

function mount(accounts: Account[]) {
  const client = {
    listChildren: vi.fn().mockResolvedValue(create(ListChildrenResponseSchema, { accounts })),
  };
  const scope: AccountScope = {
    account: create(AccountSchema, {
      accountId: root,
      depth: 0,
      capabilityCeiling: 31n,
      effectiveCapabilities: 31n,
    }),
    client: client as unknown as AccountScope["client"],
    signal: new AbortController().signal,
    readOnly: false,
    refreshAccount: vi.fn(),
    invalidateAccount: vi.fn(),
  };
  render(
    <MemoryRouter>
      <AccountScopeContext.Provider value={scope}>
        <AccountChildren />
      </AccountScopeContext.Provider>
    </MemoryRouter>,
  );
  return { client };
}

const row = async (name: string) => ((await screen.findByText(name)).closest("tr") as HTMLElement) ?? document.body;

describe("AccountChildren asset discrepancy column", () => {
  it("links to the review surface and flags the client when boards need review", async () => {
    mount([needsReview]);
    const label = await screen.findByText("3 need review");
    const link = label.closest("a") as HTMLAnchorElement;
    expect(link).not.toBeNull();
    expect(link).toHaveAttribute("href", expect.stringContaining("/assets"));
    const flag = within(await row("Review Co")).getByLabelText("Needs asset review");
    expect(flag).toBeInTheDocument();
    // An actionable discrepancy flags critical (red).
    expect(flag.querySelector("[data-testid='alert-icon']")).toHaveClass("text-intent-critical-fill");
  });

  it("shows inventory unavailable as its own reviewable state", async () => {
    mount([unavailable]);
    expect(await screen.findByText("Inventory unavailable")).toBeInTheDocument();
    const flag = within(await row("Unavailable Co")).getByLabelText("Needs asset review");
    expect(flag).toBeInTheDocument();
    // The inventory-unavailable caution flags warning (amber), not critical.
    expect(flag.querySelector("[data-testid='alert-icon']")).toHaveClass("text-intent-warning-fill");
  });

  it("shows an em dash and no flag for a clean client", async () => {
    mount([clean]);
    const cleanRow = within(await row("Clean Co"));
    expect(cleanRow.getByText("—")).toBeInTheDocument();
    expect(cleanRow.queryByLabelText("Needs asset review")).not.toBeInTheDocument();
  });

  it("filters to only clients needing review", async () => {
    mount([clean, needsReview, unavailable]);
    await screen.findByText("Clean Co");
    const user = userEvent.setup();
    const reviewTab = screen.getByRole("button", { name: "Needs review (2)" });
    await user.click(reviewTab);
    await waitFor(() => expect(screen.queryByText("Clean Co")).not.toBeInTheDocument());
    expect(screen.getByText("Review Co")).toBeInTheDocument();
    expect(screen.getByText("Unavailable Co")).toBeInTheDocument();
  });
});
