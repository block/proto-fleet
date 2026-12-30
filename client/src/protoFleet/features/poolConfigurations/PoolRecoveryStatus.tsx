import type { ReactNode } from "react";
import { useSavedPoolAssignments } from "./assignmentContext";
import { usePoolAssignmentProgress } from "./assignmentProgress";
import { poolNeedsRecovery } from "./status";
import { useAccountScope } from "@/protoFleet/features/hostedAccounts/AccountScope";
import StatusCircle, { statuses } from "@/shared/components/StatusCircle";

// Recovery is an equipment issue. The pool column still shows the comparison.
export function PoolRecoveryStatus({
  deviceIdentifier,
  deviceId,
  moduleId,
  hashboardId,
  children,
}: {
  deviceIdentifier?: string;
  deviceId?: bigint;
  moduleId?: bigint;
  hashboardId?: bigint;
  children: ReactNode;
}) {
  const saved = useSavedPoolAssignments();
  const accountId = useAccountScope()?.account.accountId ?? "";
  const rows = deviceIdentifier
    ? [saved?.byIdentifier.get(deviceIdentifier)]
    : deviceId !== undefined
      ? [saved?.byId.get(String(deviceId))]
      : saved?.boards?.filter((board) =>
          moduleId !== undefined ? board.moduleId === moduleId : board.hashboardId === hashboardId,
        );
  if (!saved?.readable || !rows?.some((row) => row && poolNeedsRecovery(row))) return children;
  return (
    <button
      type="button"
      className="flex cursor-pointer items-center gap-2 hover:underline"
      aria-haspopup="dialog"
      onClick={() =>
        usePoolAssignmentProgress.setState({
          detailsJobId: undefined,
          detailsSelection: {
            accountId,
            deviceIdentifiers: deviceIdentifier ? [deviceIdentifier] : undefined,
            deviceIds: deviceId !== undefined ? [deviceId] : undefined,
            moduleIds: moduleId !== undefined ? [moduleId] : undefined,
            hashboardIds: hashboardId !== undefined ? [hashboardId] : undefined,
          },
        })
      }
    >
      <StatusCircle status={statuses.error} variant="simple" width="w-[6px]" />
      Needs attention
    </button>
  );
}
