import type { AdapterRequestOptions } from "./types";
import type { PoolInfo } from "@/protoOS/store/contract";

export const isActivePool = (pool?: Pick<PoolInfo, "status">) => {
  const status = pool?.status?.toLowerCase();
  // TODO: Remove "alive" when cgminer support ends.
  return status === "active" || status === "alive";
};

export interface PoolConfigurationSummary {
  id: string;
  name: string;
  revision: string;
  assignedCount: number;
}
export interface PoolConfigurationReadings extends PoolConfigurationSummary {
  pools: PoolInfo[];
  stale?: true;
  error?: string;
  recordedSharesUnavailable?: true;
  observedBoards?: number;
}
export interface PoolConfigurationStatisticsService {
  getMiningGroupsEnabled(params?: AdapterRequestOptions): Promise<boolean>;
  list(params?: AdapterRequestOptions): Promise<{ enabled: boolean; configurations: PoolConfigurationSummary[] }>;
  read(
    configurations: PoolConfigurationSummary[],
    params?: AdapterRequestOptions & { includeLastRecordedShares?: boolean },
  ): Promise<PoolConfigurationReadings[]>;
}
