import { useState } from "react";
import ContainerSystemControlsModal from "./ContainerSystemControlsModal";
import ContainerSystemSchematic, { type ContainerSystemSchematicProps } from "./ContainerSystemSchematic";
import FanReversalOutcomeNotice from "./FanReversalOutcomeNotice";
import PlantAlarmOutcomeNotice from "./PlantAlarmOutcomeNotice";
import { buildSystemSchematicProps } from "./systemSchematicProps";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import { useObservationTime } from "@/protoOS/hooks/usePsuObservationTime";
import type { FanHardware, PlantTelemetry } from "@/protoOS/store/contract";
import { useFlowUnit, useTemperatureUnit } from "@/protoOS/store/hooks/useUI";
import useMinerStore from "@/protoOS/store/useMinerStore";
import Button from "@/shared/components/Button";

export default function ContainerSystem({ plant, fans }: { plant?: PlantTelemetry; fans: FanHardware[] }) {
  const { adapter } = useMinerHosting();
  const topology = useMinerStore((state) => state.hardware.topology);
  const fanTelemetry = useMinerStore((state) => state.telemetry.fans);
  const generation = useMinerStore((state) => state.connectionGeneration);
  const temperatureUnit = useTemperatureUnit();
  const flowUnit = useFlowUnit();
  const nowMs = useObservationTime(fans.some((fan) => fanTelemetry.get(fan.ref.id)?.observedAtMs !== undefined));
  const [selectedGeneration, setSelectedGeneration] = useState<number>();
  const tanks = topology?.kind === "container" ? [...topology.tanks.values()] : [];
  const props: ContainerSystemSchematicProps = {
    ...buildSystemSchematicProps({ plant, fans, fanTelemetry, tanks, temperatureUnit, flowUnit, nowMs }),
    actions:
      adapter?.getContainerSettings &&
      (adapter.setContainerControl ||
        adapter.setContainerSetpoint ||
        adapter.setMainCircuitBreakerState ||
        adapter.muteContainerAlarm ||
        adapter.resetContainerAlarm ||
        adapter.runDryCoolerFanReversal) ? (
        <div className="flex flex-wrap items-center gap-3">
          <Button
            variant="secondary"
            size="compact"
            text="System controls"
            className="min-h-10"
            onClick={() => setSelectedGeneration(generation)}
          />
          {/* The open modal shows the outcome in its Container alarms section. */}
          {selectedGeneration === generation ? null : <PlantAlarmOutcomeNotice />}
          {selectedGeneration === generation ? null : <FanReversalOutcomeNotice />}
        </div>
      ) : undefined,
  };
  return (
    <>
      <ContainerSystemSchematic {...props} />
      {selectedGeneration === generation ? (
        <ContainerSystemControlsModal key={generation} onDismiss={() => setSelectedGeneration(undefined)} />
      ) : null}
    </>
  );
}
