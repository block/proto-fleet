import { useCallback, useMemo } from "react";
import { usePoolConfigurationClient, usePoolConfigurationPermissions } from "./api";
import type { FilterLabelSource } from "@/protoFleet/api/filterLabelSource";
import { POLL_INTERVAL_MS } from "@/protoFleet/constants/polling";
import { ACCOUNT_READ_TIMEOUT_MS } from "@/protoFleet/features/hostedAccounts/api";
import { useAccountQuery } from "@/protoFleet/features/hostedAccounts/useAccountQuery";

export function usePoolConfigurationFilterOptions(enabled: boolean) {
  const { client, accountId } = usePoolConfigurationClient();
  const { read } = usePoolConfigurationPermissions();
  const load = useCallback(
    async (signal: AbortSignal) => {
      const options: FilterLabelSource[] = [];
      let pageToken = "";
      do {
        const page = await client.listConfigurations(
          { accountId, pageToken, pageSize: 100 },
          { signal, timeoutMs: ACCOUNT_READ_TIMEOUT_MS },
        );
        options.push(...page.configurations.map((c) => ({ id: c.configurationId, label: c.name })));
        pageToken = page.nextPageToken;
      } while (pageToken);
      return options.sort((a, b) => a.label.localeCompare(b.label));
    },
    [client, accountId],
  );
  const query = useAccountQuery(load, enabled && read, true, POLL_INTERVAL_MS);
  return useMemo(() => (enabled && read ? (query.data ?? []) : undefined), [enabled, read, query.data]);
}
