import { useCallback, useLayoutEffect, useMemo } from "react";

import { ACCOUNT_READ_TIMEOUT_MS, createAccountConnection } from "./api";
import { hasActionableAssetDiscrepancy } from "./assetReview";
import { can } from "./capabilities";
import { useHostedAccounts } from "./HostedAccountsContext";
import { useAccountQuery } from "./useAccountQuery";
import type { Account } from "@/protoFleet/api/generated/hosted/v1/hosted_pb";
import { POLL_INTERVAL_MS } from "@/protoFleet/constants/polling";

export type ClientAssetDiscrepancies = {
  /** Host-managed clients whose allocations no longer match current inventory. */
  clients: Account[];
  loading: boolean;
};

// Surfaces, at the host level, which client accounts have an actionable asset
// discrepancy for the Complete setup card. Scopes to the host root account the
// viewer can allocate from. Uses `hasActionableAssetDiscrepancy` rather than
// `needsAssetReview`: the card prompts a resolution, so it omits the
// inventory-unavailable caution, which has no action until the hardware returns.
export const useClientAssetDiscrepancies = (): ClientAssetDiscrepancies => {
  const directory = useHostedAccounts();
  const root = directory?.accounts.find((account) => account.depth === 0 && can(account, 16n));
  const rootId = root?.accountId;

  // Each host root gets its own scoped connection, recreated when the root (or
  // login) changes, and torn down on unmount — matching ClientDirectory.
  const connection = useMemo(() => (rootId ? createAccountConnection(rootId) : null), [rootId]);
  useLayoutEffect(() => {
    if (!connection) return;
    connection.activate();
    return () => connection.dispose();
  }, [connection]);

  const load = useCallback(
    (signal: AbortSignal) =>
      connection!.client.listChildren({ accountId: rootId! }, { timeoutMs: ACCOUNT_READ_TIMEOUT_MS, signal }),
    [connection, rootId],
  );
  const enabled = !!connection && !!rootId;
  const query = useAccountQuery(load, enabled, true, POLL_INTERVAL_MS);

  const clients = useMemo(() => (query.data?.accounts ?? []).filter(hasActionableAssetDiscrepancy), [query.data]);

  return { clients, loading: enabled && query.loading };
};
