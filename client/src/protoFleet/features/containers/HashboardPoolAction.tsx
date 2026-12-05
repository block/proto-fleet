import { useState } from "react";
import BoardAsicReadingsDialog from "./BoardAsicReadingsDialog";
import BoardIdentifyDialog from "./BoardIdentifyDialog";
import EditHashboardPoolDialog from "./EditHashboardPoolDialog";
import { hasMiningGroupPermissions } from "./miningGroupPermissions";
import { isCurrentObservation } from "./moduleDetail";
import { canEditHashboardPools, poolDisabledReason, useMiningGroupState } from "./useMiningGroupState";
import type { HashboardSlot } from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";
import { WorkerNameDialog } from "@/protoFleet/features/poolConfigurations/WorkerNameDialog";
import { usePermissions } from "@/protoFleet/store";
import { Asic, LEDIndicator, MiningPools } from "@/shared/assets/icons";
import ProgressCircular from "@/shared/components/ProgressCircular";
import RowActionsMenu from "@/shared/components/RowActionsMenu";
import { useNow } from "@/shared/hooks/useNow";

export default function HashboardPoolAction({
  deviceIdentifier,
  slot,
}: {
  deviceIdentifier: string;
  slot: HashboardSlot;
}) {
  const permissions = usePermissions();
  const now = useNow(4000);
  const [selectedBoardID, setSelectedBoardID] = useState<bigint>();
  const [identify, setIdentify] = useState<{ hashboardId: bigint; blink: boolean }>();
  const [workerBoardID, setWorkerBoardID] = useState<bigint>();
  // Captured at open so a board swapped into this slot is never shown as this one.
  const [readingsBoard, setReadingsBoard] = useState<{ hashboardId: bigint; installationId: bigint }>();
  const [menuOpen, setMenuOpen] = useState(false);
  const canRename =
    hasMiningGroupPermissions(permissions, "pools") &&
    permissions.includes("miner:update_worker_names") &&
    permissions.includes("miner:read") &&
    permissions.includes("pool:read");
  const canEdit = hasMiningGroupPermissions(permissions, "pools") && permissions.includes("pool:read");
  const canIdentify = permissions.includes("miner:blink_led");
  const canViewReadings = ["site:read", "fleet:read", "miner:read"].every((p) => permissions.includes(p));
  const { state: groups, isLoading } = useMiningGroupState(deviceIdentifier, menuOpen && (canEdit || canRename));
  if (!canEdit && !canRename && !canIdentify && !canViewReadings) return null;
  const board = slot.occupancy === "occupied" ? slot.board : undefined;
  const available = !!board?.hashboardId && !slot.unavailableReason && isCurrentObservation(slot.observedAt, now);
  return (
    <div onClick={(e) => e.stopPropagation()}>
      <RowActionsMenu
        ariaLabel={`Actions for hashboard ${slot.position}`}
        onOpenChange={setMenuOpen}
        actions={[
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
            label: "Edit pool",
            icon:
              available && isLoading && !canEditHashboardPools(groups) ? (
                <ProgressCircular indeterminate size={18} dataTestId="pool-readiness-spinner" />
              ) : (
                <MiningPools />
              ),
            disabledReason: !available
              ? "Current hashboard status is unavailable."
              : isLoading
                ? undefined
                : poolDisabledReason(groups),
            hidden: !canEdit || groups?.supported === false,
            disabled: !available || !canEditHashboardPools(groups),
            onClick: () => setSelectedBoardID(board?.hashboardId),
          },
          {
            label: "Update worker name",
            icon: <MiningPools />,
            hidden: !canRename || groups?.supported === false,
            disabled: !available || !canEditHashboardPools(groups),
            onClick: () => setWorkerBoardID(board?.hashboardId),
          },
        ]}
      />
      {workerBoardID !== undefined ? (
        <WorkerNameDialog
          key={`${deviceIdentifier}:${workerBoardID}`}
          hashboardIds={[workerBoardID]}
          hashboards={board ? [board] : []}
          onDismiss={() => setWorkerBoardID(undefined)}
        />
      ) : null}
      {selectedBoardID !== undefined ? (
        <EditHashboardPoolDialog
          key={`${deviceIdentifier}:${selectedBoardID}`}
          deviceIdentifier={deviceIdentifier}
          hashboardIds={[selectedBoardID]}
          onClose={() => setSelectedBoardID(undefined)}
        />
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
