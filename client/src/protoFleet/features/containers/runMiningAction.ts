import { awaitEquipmentCommand } from "./awaitEquipmentCommand";
import { containersClient, miningGroupsClient } from "@/protoFleet/api/clients";
import { getErrorMessage } from "@/protoFleet/api/getErrorMessage";
import { pushToast, STATUSES, updateToast } from "@/shared/features/toaster";
import { pluralize } from "@/shared/utils/countLabel";

export async function runMiningAction(
  ids: bigint[],
  kind: "tank" | "module",
  mining: boolean,
  onRefresh: () => void,
  onActionComplete?: () => void,
  deviceIdentifiers: string[] = [],
) {
  const noun = pluralize(ids.length, kind);
  const toastId = pushToast({
    message: `${mining ? "Starting" : "Stopping"} mining on ${ids.length} ${noun}`,
    status: STATUSES.loading,
    longRunning: true,
  });
  try {
    if (kind === "module") {
      if (!deviceIdentifiers.length || deviceIdentifiers.some((id) => !id)) {
        throw new Error("Container mode is unavailable. Refresh the selection before trying again.");
      }
      const states = await Promise.all(
        [...new Set(deviceIdentifiers)].map((deviceIdentifier) =>
          miningGroupsClient.getState({ deviceIdentifier }, { timeoutMs: 10_000 }),
        ),
      );
      if (states.some((state) => state.enabled)) {
        throw new Error(
          "Mining groups are enabled. Refresh the selection and review the affected group before trying again.",
        );
      }
      if (states.some((state) => state.suspended || ["pending", "applying", "blocked"].includes(state.status))) {
        throw new Error("Container mode is changing. Refresh the selection before trying again.");
      }
    }
    const { commands } =
      kind === "tank"
        ? await containersClient.setTankMining({ tankIds: ids, mining }, { timeoutMs: 10_000 })
        : await containersClient.setModuleMining({ moduleIds: ids, mining }, { timeoutMs: 10_000 });
    if (!commands.length) throw new Error("Couldn't confirm whether the request was sent.");
    onActionComplete?.();

    let successCount = 0;
    let unconfirmed = false;
    const successMessage = () =>
      `${mining ? "Started" : "Stopped"} mining on ${successCount} out of ${ids.length} ${noun}`;

    await Promise.all(
      commands.map(async (command) => {
        try {
          await awaitEquipmentCommand(command.deviceIdentifier, command.batchIdentifier);
          successCount += "tankIds" in command ? command.tankIds.length : command.moduleIds.length;
          updateToast(toastId, { message: successMessage(), status: STATUSES.loading });
        } catch {
          unconfirmed = true;
        }
      }),
    );

    if (unconfirmed) {
      updateToast(toastId, {
        message:
          successCount > 0
            ? `${successMessage()}. Unable to confirm the remaining ${kind}s. Check ${kind} status before trying again.`
            : `Unable to confirm bulk action completion. Check ${kind} status before trying again.`,
        status: STATUSES.error,
      });
      return;
    }
    updateToast(toastId, { message: successMessage(), status: STATUSES.success });
  } catch (cause) {
    updateToast(toastId, { message: getErrorMessage(cause), status: STATUSES.error });
    onActionComplete?.();
  } finally {
    onRefresh();
  }
}
