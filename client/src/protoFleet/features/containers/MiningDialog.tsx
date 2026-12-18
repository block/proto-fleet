import { useRef } from "react";
import { runMiningAction } from "./runMiningAction";
import type { InventoryItem } from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";
import BulkActionConfirmDialog from "@/protoFleet/features/fleetManagement/components/BulkActions/BulkActionConfirmDialog";
import { variants } from "@/shared/components/Button";
import { pluralize } from "@/shared/utils/countLabel";

export default function MiningDialog({
  items,
  kind,
  mining,
  onClose,
  onRefresh,
  onActionComplete,
  unavailable = false,
}: {
  items: InventoryItem[];
  kind: "tank" | "module";
  mining: boolean;
  onClose: () => void;
  onRefresh: () => void;
  onActionComplete?: () => void;
  unavailable?: boolean;
}) {
  const submitted = useRef(false);
  const action = mining ? "Start mining" : "Stop mining";
  const noun = pluralize(items.length, kind);
  let affectedItems = items.map((item) => item.name).join(", ");
  if (kind === "tank") {
    const tankSelection = items.length === 1 ? "this tank" : "these tanks";
    affectedItems = `All modules in ${tankSelection}`;
  }
  const submit = () => {
    if (submitted.current || unavailable) return;
    submitted.current = true;
    const ids = items.map((item) => item.ref!.id);
    onClose();
    void runMiningAction(
      ids,
      kind,
      mining,
      onRefresh,
      onActionComplete,
      items.map((item) => item.deviceIdentifier),
    );
  };
  return (
    <BulkActionConfirmDialog
      open
      confirmationDisabled={unavailable}
      testId={`${kind}-mining-dialog`}
      actionConfirmation={{
        title: `${action} on ${items.length} ${noun}?`,
        subtitle: unavailable
          ? "Controls unavailable until module status refreshes."
          : `${affectedItems} will ${mining ? "start" : "stop"} hashing.`,
        confirmAction: { title: action, variant: variants.primary },
        testId: `${kind}-mining-confirm-button`,
      }}
      onConfirmation={submit}
      onCancel={() => {
        onClose();
        onActionComplete?.();
      }}
    />
  );
}
