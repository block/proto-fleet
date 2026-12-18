import { useState } from "react";
import BoardAsicReadingsDialog from "./BoardAsicReadingsDialog";
import BoardIdentifyDialog from "./BoardIdentifyDialog";
import EditHashboardPoolDialog from "./EditHashboardPoolDialog";
import GroupMiningDialog from "./GroupMiningDialog";
import { hasMiningGroupPermissions } from "./miningGroupPermissions";
import PoolActionReadiness from "./PoolActionReadiness";
import { isPermanentMenuError, useMenuRefresh } from "./useMenuRefresh";
import { containersClient } from "@/protoFleet/api/clients";
import type { MiningGroupObservation } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import type { HashboardSlot } from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";
import { WorkerNameDialog } from "@/protoFleet/features/poolConfigurations/WorkerNameDialog";
import { useFleetStore, usePermissions } from "@/protoFleet/store";
import { Asic, LEDIndicator, MiningPools, Play, Power } from "@/shared/assets/icons";
import RowActionsMenu from "@/shared/components/RowActionsMenu";

export default function HashboardPoolAction({
  deviceIdentifier,
  slot,
  groups,
}: {
  deviceIdentifier: string;
  slot: HashboardSlot;
  groups?: MiningGroupObservation;
}) {
  const permissions = usePermissions();
  const sessionGeneration = useFleetStore((state) => state.auth.sessionGeneration);
  const board = slot.occupancy === "occupied" ? slot.board : undefined;
  const available = !!board?.hashboardId;
  const [open, setOpen] = useState(false);
  const [miningOptions, setMiningOptions] = useState<{ key: string; canStart: boolean; canStop: boolean }>();
  const miningKey = `${sessionGeneration}:${deviceIdentifier}:${board?.moduleId}:${board?.hashboardId}:${board?.installationId}`;
  const canReadMiningOptions = !!groups?.enabled && available && !!board?.moduleId;
  const currentOptions = canReadMiningOptions && miningOptions?.key === miningKey ? miningOptions : undefined;
  const [miningTarget, setMiningTarget] = useState<{ hashboardId: bigint; mining: boolean }>();
  const canStart = currentOptions?.canStart ?? false;
  const canStop = currentOptions?.canStop ?? false;
  useMenuRefresh(`${miningKey}:${open}`, canReadMiningOptions, async (signal) => {
    try {
      // The server includes site grants and site-level restrictions on org grants.
      const options = await containersClient.getModuleMiningOptions(
        { moduleIds: [board!.moduleId] },
        { signal, timeoutMs: 10_000 },
      );
      if (!signal.aborted) setMiningOptions({ key: miningKey, canStart: options.canStart, canStop: options.canStop });
      if (!options.canStart && !options.canStop) return "retry";
    } catch (error) {
      if (isPermanentMenuError(error)) {
        if (!signal.aborted) setMiningOptions(undefined);
      } else return "retry";
    }
  });
  const [selectedBoardID, setSelectedBoardID] = useState<bigint>();
  const [identify, setIdentify] = useState<{ hashboardId: bigint; blink: boolean }>();
  const [workerBoardID, setWorkerBoardID] = useState<bigint>();
  // Captured at open so a board swapped into this slot is never shown as this one.
  const [readingsBoard, setReadingsBoard] = useState<{ hashboardId: bigint; installationId: bigint }>();
  const canRename =
    hasMiningGroupPermissions(permissions, "pools") &&
    permissions.includes("miner:update_worker_names") &&
    permissions.includes("miner:read") &&
    permissions.includes("pool:read");
  const canEdit = hasMiningGroupPermissions(permissions, "pools") && permissions.includes("pool:read");
  const canIdentify = permissions.includes("miner:blink_led");
  const canViewReadings = ["site:read", "fleet:read", "miner:read"].every((p) => permissions.includes(p));
  if (!canStart && !canStop && !canEdit && !canRename && !canIdentify && !canViewReadings) return null;
  return (
    <div onClick={(e) => e.stopPropagation()}>
      <RowActionsMenu
        hideDisabledActions
        onOpenChange={setOpen}
        ariaLabel={`Actions for hashboard ${slot.position}`}
        actions={[
          ...[false, true].map((mining) => ({
            label: mining ? "Start mining group" : "Stop mining group",
            icon: mining ? <Play /> : <Power />,
            hidden: mining ? !canStart : !canStop,
            disabled: !available,
            onClick: () => {
              if (board?.hashboardId) setMiningTarget({ hashboardId: board.hashboardId, mining });
            },
          })),
          {
            label: "View ASIC readings",
            showGroupDivider: true,
            icon: <Asic />,
            hidden: !canViewReadings,
            disabled: !available,
            onClick: () => {
              if (board?.hashboardId)
                setReadingsBoard({ hashboardId: board.hashboardId, installationId: board.installationId });
            },
          },

          ...[true, false].map((blink) => ({
            label: blink ? "Blink LEDs" : "Stop blinking LEDs",
            icon: <LEDIndicator />,
            hidden: !canIdentify,
            disabled: !available,
            showGroupDivider: !blink,
            onClick: () => {
              if (board?.hashboardId) setIdentify({ hashboardId: board.hashboardId, blink });
            },
          })),
          {
            label: "Edit pool configuration",
            icon: <MiningPools />,
            hidden: !canEdit || groups?.supported === false,
            disabled: !available || !(groups?.supported && groups.enabled),
            onClick: () => setSelectedBoardID(board?.hashboardId),
          },
          {
            label: "Update worker name",
            icon: <MiningPools />,
            hidden: !canRename || groups?.supported === false,
            disabled: !available || !(groups?.supported && groups.enabled),
            onClick: () => setWorkerBoardID(board?.hashboardId),
          },
        ]}
      />
      {miningTarget ? (
        <GroupMiningDialog
          key={`${miningTarget.hashboardId}:${miningTarget.mining}`}
          hashboardIds={[miningTarget.hashboardId]}
          mining={miningTarget.mining}
          onClose={() => setMiningTarget(undefined)}
        />
      ) : null}
      {workerBoardID !== undefined ? (
        <PoolActionReadiness deviceIdentifiers={[deviceIdentifier]} enabled onClose={() => setWorkerBoardID(undefined)}>
          {(beforeReview) => (
            <WorkerNameDialog
              beforeReview={beforeReview}
              key={`${deviceIdentifier}:${workerBoardID}`}
              hashboardIds={[workerBoardID]}
              hashboards={board ? [board] : []}
              onDismiss={() => setWorkerBoardID(undefined)}
            />
          )}
        </PoolActionReadiness>
      ) : null}
      {selectedBoardID !== undefined ? (
        <PoolActionReadiness
          deviceIdentifiers={[deviceIdentifier]}
          enabled
          onClose={() => setSelectedBoardID(undefined)}
        >
          {(beforeReview) => (
            <EditHashboardPoolDialog
              beforeReview={beforeReview}
              key={`${deviceIdentifier}:${selectedBoardID}`}
              deviceIdentifier={deviceIdentifier}
              hashboardIds={[selectedBoardID]}
              onClose={() => setSelectedBoardID(undefined)}
            />
          )}
        </PoolActionReadiness>
      ) : null}
      {readingsBoard ? (
        <BoardAsicReadingsDialog
          key={`${readingsBoard.hashboardId}:${readingsBoard.installationId}`}
          board={readingsBoard}
          position={slot.position}
          onClose={() => setReadingsBoard(undefined)}
        />
      ) : null}
      {identify ? (
        <BoardIdentifyDialog
          key={`${identify.hashboardId}:${identify.blink}`}
          hashboardIds={[identify.hashboardId]}
          blink={identify.blink}
          onClose={() => setIdentify(undefined)}
        />
      ) : null}
    </div>
  );
}
