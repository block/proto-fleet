import { ReactNode, useMemo } from "react";

import { poolPriorityDescription } from "./messages";
import Pools from "./Pools";
import ContentHeader from "@/shared/components/ContentHeader";
import { isValidPool } from "@/shared/components/MiningPools/utility";
import ProgressCircular from "@/shared/components/ProgressCircular";
import { PoolInfo } from "@/shared/types/pool";

interface PoolChangeOptions {
  isDelete?: boolean;
}

interface MiningPoolsProps {
  title: string;
  children?: ReactNode;
  loading?: boolean;
  onChange: (pools: PoolInfo[], options?: PoolChangeOptions) => void;
  pools: PoolInfo[];
}

const MiningPools = ({ title, children, loading, onChange, pools }: MiningPoolsProps) => {
  const hasConfiguredPools = useMemo(() => pools.some((pool) => isValidPool(pool)), [pools]);

  return (
    <>
      {hasConfiguredPools ? (
        <ContentHeader title={title} subtitle={poolPriorityDescription("your miner")} testId="mining-pool-title" />
      ) : null}
      {children}
      {loading ? <ProgressCircular indeterminate /> : <Pools pools={pools} onChangePools={onChange} />}
    </>
  );
};

export default MiningPools;
