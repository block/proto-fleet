import { useState } from "react";
import PoolConfigurationStatisticsPage from "./PoolConfigurationStatisticsPage";
import PoolStatisticsView from "./PoolStatisticsView";
import PoolSwitchHistory from "./PoolSwitchHistory";
import { type PoolDuration, usePoolStatistics } from "./usePoolStatistics";
import { navigationItems } from "@/protoOS/components/NavigationMenu/constants";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import { useDeviceType } from "@/protoOS/store";

function LegacyPoolStatisticsPage({ showSwitchHistory = false }: { showSwitchHistory?: boolean }) {
  const isContainer = useDeviceType() === "container";
  const [duration, setDuration] = useState<PoolDuration>("24h");
  const { minerRoot } = useMinerHosting();
  const state = usePoolStatistics(duration);
  return (
    <PoolStatisticsView
      {...state}
      switchHistory={
        isContainer && showSwitchHistory ? <PoolSwitchHistory className="mx-4 mt-6 tablet:mx-10" /> : undefined
      }
      usernameLabel={isContainer ? "Username" : "Worker"}
      duration={duration}
      onDurationChange={setDuration}
      configureHref={`${minerRoot}/${navigationItems.miningPools}`}
    />
  );
}

export default function PoolStatisticsPage() {
  const { adapter, isFleetHosted } = useMinerHosting();
  return adapter?.poolStatistics && !isFleetHosted ? (
    <PoolConfigurationStatisticsPage service={adapter.poolStatistics} legacy={<LegacyPoolStatisticsPage />} />
  ) : (
    <LegacyPoolStatisticsPage showSwitchHistory />
  );
}
