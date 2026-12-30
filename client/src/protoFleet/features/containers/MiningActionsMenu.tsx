import { useRef, useState } from "react";
import BoardIdentifyDialog from "./BoardIdentifyDialog";
import EditHashboardPoolDialog from "./EditHashboardPoolDialog";
import GroupMiningDialog from "./GroupMiningDialog";
import MiningDialog from "./MiningDialog";
import { hasMiningGroupPermissions } from "./miningGroupPermissions";
import PoolActionReadiness from "./PoolActionReadiness";
import RenameDialog from "./RenameDialog";
import { isPermanentMenuError, useMenuRefresh } from "./useMenuRefresh";
import { containersClient } from "@/protoFleet/api/clients";
import type { GetModuleMiningOptionsResponse } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import type { InventoryItem } from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";
import { WorkerNameDialog } from "@/protoFleet/features/poolConfigurations/WorkerNameDialog";
import { useModulePermissions } from "@/protoFleet/hooks/useInventoryPermissions";
import { usePermissions } from "@/protoFleet/store";
import { ChevronDown, Edit, LEDIndicator, MiningPools, Play, Power } from "@/shared/assets/icons";
import { iconSizes } from "@/shared/assets/icons/constants";
import { variants } from "@/shared/components/Button";
import RowActionsMenu from "@/shared/components/RowActionsMenu";
import { useMountedCallback } from "@/shared/hooks/useMountedCallback";

export default function MiningActionsMenu({
  items,
  kind,
  onRefresh,
  presentation = "row",
  onActionStart,
  onActionComplete,
  unavailable = false,
}: {
  items: InventoryItem[];
  kind: "tank" | "module";
  onRefresh?: () => void;
  presentation?: "row" | "bulk" | "header";
  onActionStart?: () => void;
  onActionComplete?: () => void;
  unavailable?: boolean;
}) {
  const permissions = usePermissions();
  const [workersOpen, setWorkersOpen] = useState(false);
  const canUpdateWorkerNames =
    kind === "module" &&
    hasMiningGroupPermissions(permissions, "pools") &&
    permissions.includes("miner:update_worker_names") &&
    permissions.includes("miner:read") &&
    permissions.includes("pool:read");
  const [poolsOpen, setPoolsOpen] = useState(false);
  const [identify, setIdentify] = useState<boolean>();
  const containerRef = useRef<HTMLDivElement>(null);
  const [open, setOpen] = useState(false);
  const canEditPools =
    kind === "module" && hasMiningGroupPermissions(permissions, "pools") && permissions.includes("pool:read");
  const canIdentify = kind === "module" && permissions.includes("miner:blink_led");
  const { canRename, canStartGroup, canStopGroup, checkMiningOptions } = useModulePermissions(items);
  const canRenameModule = kind === "module" && canRename;
  const [renameTarget, setRenameTarget] = useState<string>();
  const [result, setResult] = useState<{
    key: string;
    options?: Pick<GetModuleMiningOptionsResponse, "canStart" | "canStop" | "unavailableReason">;
  }>();
  const [mining, setMining] = useState<boolean>();
  const completeAction = useMountedCallback(onActionComplete);
  const key = items
    .map((item) => String(item.ref!.id))
    .sort()
    .join(",");
  // A poll can move the same module to a site with different grants.
  const selection = items
    .map((item) => `${item.ref!.id}:${item.siteId ?? "unassigned"}`)
    .sort()
    .join(",");
  if (renameTarget && (!canRenameModule || renameTarget !== selection)) setRenameTarget(undefined);
  const currentResult = checkMiningOptions && result?.key === selection ? result : undefined;
  const options = currentResult?.options;
  const groupMining = kind === "module" && items.some((item) => item.miningGroups?.enabled);
  const allGroupsEnabled = items.every((item) => item.miningGroups?.enabled);
  const start = groupMining
    ? allGroupsEnabled && (canStartGroup || (options?.canStart ?? false))
    : (options?.canStart ?? false);
  const stop = groupMining
    ? allGroupsEnabled && (canStopGroup || (options?.canStop ?? false))
    : (options?.canStop ?? false);
  const poolsApplicable = items.every((item) => item.miningGroups?.supported && item.miningGroups.enabled);
  const hasIndependentAction =
    canIdentify || canRenameModule || ((canEditPools || canUpdateWorkerNames) && poolsApplicable);
  useMenuRefresh(
    `${kind}:${selection}:${open}:${unavailable}:${hasIndependentAction}`,
    !!key && checkMiningOptions,
    async (signal) => {
      const ids = key.split(",").map(BigInt);
      try {
        const next = await (kind === "tank"
          ? containersClient.getTankMiningOptions({ tankIds: ids }, { signal, timeoutMs: 10_000 })
          : containersClient.getModuleMiningOptions({ moduleIds: ids }, { signal, timeoutMs: 10_000 }));
        if (!signal.aborted) setResult({ key: selection, options: next });
        if (!next.canStart && !next.canStop && !hasIndependentAction) return "retry";
      } catch (error) {
        // Keep known options for this selection. Confirmation checks readiness.
        if (!isPermanentMenuError(error) && !start && !stop && !hasIndependentAction) return "retry";
      }
    },
  );
  if (!items.length) return null;
  const label = items.length === 1 ? items[0].name : `${items.length} selected ${kind}s`;
  const actionLabel = `${kind === "tank" ? "Tank" : "Module"} actions`;
  const beginMiningAction = (nextMining: boolean) => {
    setMining(nextMining);
    onActionStart?.();
  };
  return (
    <div
      ref={containerRef}
      onClick={(event) => event.stopPropagation()}
      onKeyDown={(event) => {
        if (event.key === "Enter" || event.key === " ") event.stopPropagation();
      }}
    >
      <RowActionsMenu
        hideDisabledActions
        ariaLabel={`Actions for ${label}`}
        triggerLabel={presentation === "bulk" || items.length > 1 ? actionLabel : undefined}
        triggerClassName={
          presentation === "bulk"
            ? "bg-grayscale-white-10! text-grayscale-white-90!"
            : presentation === "header"
              ? "h-8! w-8! rounded-full p-0! text-text-primary [&_svg]:text-text-primary"
              : undefined
        }
        triggerVariant={presentation !== "row" ? variants.secondary : undefined}
        triggerSuffixIcon={presentation === "bulk" ? <ChevronDown width={iconSizes.xSmall} /> : undefined}
        testIdPrefix={`${kind}-${key}-actions`}
        onOpenChange={setOpen}
        actions={[
          {
            label: groupMining ? "Stop mining group" : "Stop mining",
            icon: <Power />,
            hidden: !stop,
            onClick: () => beginMiningAction(false),
          },
          {
            label: groupMining ? "Start mining group" : "Start mining",
            icon: <Play />,
            hidden: !start,
            showGroupDivider: true,
            onClick: () => beginMiningAction(true),
          },
          {
            label: "Blink LEDs",
            icon: <LEDIndicator />,
            hidden: !canIdentify,
            onClick: () => setIdentify(true),
          },
          {
            label: "Stop blinking LEDs",
            icon: <LEDIndicator />,
            hidden: !canIdentify,
            showGroupDivider: true,
            onClick: () => setIdentify(false),
          },
          {
            label: "Edit pool configuration",
            testId: `${kind}-${key}-edit-pool`,
            icon: <MiningPools />,
            hidden: !canEditPools || !poolsApplicable,
            onClick: () => setPoolsOpen(true),
          },
          {
            label: "Update worker names",
            testId: `${kind}-${key}-update-workers`,
            icon: <MiningPools />,
            hidden: !canUpdateWorkerNames || !poolsApplicable,
            showGroupDivider: canRenameModule,
            onClick: () => setWorkersOpen(true),
          },
          {
            label: "Rename",
            icon: <Edit />,
            hidden: !canRenameModule,
            onClick: () => setRenameTarget(selection),
          },
        ]}
      />
      {renameTarget === selection && canRenameModule ? (
        <RenameDialog
          key={key}
          subject="module"
          currentName={items[0].name}
          hint={
            items[0].reportedId
              ? "The name stays with the module when it moves. Leave the field empty to use the default name."
              : "This module has no reported identity. It keeps the name until it moves or reports an identity. Leave the field empty to use the default name."
          }
          rename={(name) => containersClient.renameModule({ moduleId: items[0].ref!.id, name })}
          onRenamed={onRefresh}
          onClose={() => {
            setRenameTarget(undefined);
            containerRef.current?.querySelector<HTMLButtonElement>("button")?.focus();
          }}
        />
      ) : null}
      {workersOpen ? (
        <PoolActionReadiness
          deviceIdentifiers={items.map((item) => item.deviceIdentifier)}
          enabled
          onClose={() => setWorkersOpen(false)}
        >
          {(beforeReview) => (
            <WorkerNameDialog
              beforeReview={beforeReview}
              key={key}
              moduleIds={items.map((item) => item.ref!.id)}
              onDismiss={() => setWorkersOpen(false)}
            />
          )}
        </PoolActionReadiness>
      ) : null}
      {poolsOpen ? (
        <PoolActionReadiness
          deviceIdentifiers={items.map((item) => item.deviceIdentifier)}
          enabled
          onClose={() => setPoolsOpen(false)}
        >
          {(beforeReview) => (
            <EditHashboardPoolDialog
              beforeReview={beforeReview}
              key={`${items[0].deviceIdentifier}:${key}`}
              deviceIdentifier={items[0].deviceIdentifier}
              moduleIds={items.map((i) => i.ref!.id)}
              onClose={() => setPoolsOpen(false)}
            />
          )}
        </PoolActionReadiness>
      ) : null}
      {identify !== undefined ? (
        <BoardIdentifyDialog
          key={`${key}:${identify}`}
          moduleIds={items.map((item) => item.ref!.id)}
          blink={identify}
          onClose={() => {
            setIdentify(undefined);
            containerRef.current?.querySelector<HTMLButtonElement>("button")?.focus();
          }}
        />
      ) : null}
      {mining !== undefined && groupMining ? (
        <GroupMiningDialog
          key={`${key}:${mining}`}
          moduleIds={items.map((item) => item.ref!.id)}
          mining={mining}
          onComplete={() => onRefresh?.()}
          onClose={() => {
            setMining(undefined);
            completeAction();
            containerRef.current?.querySelector<HTMLButtonElement>("button")?.focus();
          }}
        />
      ) : mining !== undefined ? (
        <MiningDialog
          key={`${key}:${mining}`}
          items={items}
          kind={kind}
          mining={mining}
          unavailable={unavailable}
          onRefresh={() => onRefresh?.()}
          onClose={() => {
            setMining(undefined);
            containerRef.current?.querySelector<HTMLButtonElement>("button")?.focus();
          }}
          onActionComplete={completeAction}
        />
      ) : null}
    </div>
  );
}
