import { useSavedPoolAssignments } from "./assignmentContext";
import { usePoolAssignmentProgress } from "./assignmentProgress";
import { PoolStatus } from "./PoolStatus";
import { poolConfigurationStatus } from "./status";
import { useAccountScope } from "@/protoFleet/features/hostedAccounts/AccountScope";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";

export const BoardPoolConfigurationCell = ({ moduleId, hashboardId }: { moduleId?: bigint; hashboardId?: bigint }) => {
  const saved = useSavedPoolAssignments();
  const accountId = useAccountScope()?.account.accountId ?? "";
  const job = usePoolAssignmentProgress((state) =>
    [...state.jobs]
      .reverse()
      .find(
        (job) =>
          job.accountId === accountId &&
          saved?.boards?.some(
            (board) =>
              job.installationIds.includes(String(board.installationId)) &&
              (moduleId !== undefined ? board.moduleId === moduleId : board.hashboardId === hashboardId),
          ),
      ),
  );
  const rows =
    saved?.boards?.filter((board) =>
      moduleId !== undefined ? board.moduleId === moduleId : board.hashboardId === hashboardId,
    ) ?? [];
  const local = saved?.readable && job && (saved.loadedAt ?? 0) <= job.acceptedAt;
  const assigned = rows.filter((row) => row.configurationId);
  const statuses = rows.map(poolConfigurationStatus);
  const same = statuses.every((status) => status === statuses[0]);
  const verified = rows.length > 0 && statuses.every((status) => status === "Verified");
  const primaryPool = rows[0]?.primaryPool;
  const mixed = rows.some(
    (row) =>
      row.configurationId !== rows[0]?.configurationId ||
      row.primaryPool?.url !== primaryPool?.url ||
      row.primaryPool?.username !== primaryPool?.username,
  );
  const settled = statuses.every((status) =>
    ["Verified", INACTIVE_PLACEHOLDER, "Device configuration", "Container configuration"].includes(status),
  );
  const status = local
    ? job.phase === "unknown"
      ? "Unavailable"
      : "Updating…"
    : !saved?.readable || saved.error
      ? "Unavailable"
      : !rows.length
        ? saved.loading
          ? "Loading…"
          : "Unavailable"
        : mixed && settled
          ? "Mixed configurations"
          : verified
            ? "Verified"
            : same
              ? statuses[0]
              : statuses.includes("Updating…")
                ? "Updating…"
                : statuses.includes("Settings differ")
                  ? "Settings differ"
                  : "Not verified";
  const showAssignmentName = !!accountId && !local && !mixed;
  return (
    <PoolStatus
      status={status}
      name={assigned[0]?.name}
      showAssignmentName={showAssignmentName}
      primaryPoolUrl={primaryPool?.url}
      onDetails={() =>
        usePoolAssignmentProgress.setState({
          detailsJobId: undefined,
          detailsSelection: {
            accountId,
            moduleIds: moduleId !== undefined ? [moduleId] : [],
            hashboardIds: hashboardId !== undefined ? [hashboardId] : [],
            jobId: local ? job.id : undefined,
          },
        })
      }
    />
  );
};
