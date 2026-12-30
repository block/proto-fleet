import { poolStatusIsProblem } from "./status";
import ProgressCircular from "@/shared/components/ProgressCircular";

export const PoolStatus = ({
  status,
  name,
  primaryPoolUrl,
  showAssignmentName,
  onDetails,
}: {
  status: string;
  name?: string;
  showAssignmentName?: boolean;
  primaryPoolUrl?: string;
  onDetails: () => void;
}) => {
  const reportedUrl =
    status === "Device configuration" || status === "Container configuration" ? primaryPoolUrl : undefined;
  const assignmentName = status === "Verified" || (showAssignmentName && status === "Not verified") ? name : undefined;
  if (
    poolStatusIsProblem(status) ||
    ["Verified", "Device configuration", "Container configuration", "Mixed configurations"].includes(status)
  )
    return (
      <button
        type="button"
        className="block max-w-full cursor-pointer truncate rounded-sm text-left text-text-primary underline-offset-2 hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-core-primary-fill"
        data-dd-privacy={reportedUrl ? "mask" : undefined}
        title={reportedUrl || assignmentName || undefined}
        aria-haspopup="dialog"
        onClick={onDetails}
      >
        {reportedUrl
          ? reportedUrl.replace(/^stratum2?\+(tcp|ssl|ws):\/\//i, "").split("/")[0]
          : assignmentName || status}
      </button>
    );
  return (
    <span className="flex items-center gap-2 text-text-primary-70" role="status">
      {status === "Updating…" ? (
        <ProgressCircular indeterminate size={14} dataTestId="pool-configuration-progress" />
      ) : null}
      {status}
    </span>
  );
};
