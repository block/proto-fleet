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
  if (
    poolStatusIsProblem(status) ||
    ["Verified", "Device configuration", "Container configuration", "Mixed configurations"].includes(status)
  )
    return (
      <button
        type="button"
        className="max-w-full cursor-pointer rounded-sm text-left text-text-primary underline-offset-2 hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-core-primary-fill"
        aria-haspopup="dialog"
        onClick={onDetails}
      >
        {reportedUrl ? (
          <span className="block max-w-48 truncate" data-dd-privacy="mask" title={reportedUrl}>
            {reportedUrl.replace(/^stratum2?\+(tcp|ssl|ws):\/\//i, "").split("/")[0]}
          </span>
        ) : showAssignmentName && name && (status === "Not verified" || status === "Settings differ") ? (
          <span className="block max-w-48">
            <span className="block truncate" title={name}>
              {name}
            </span>{" "}
            <span className="block text-200 text-text-primary-70">{status}</span>
          </span>
        ) : status === "Verified" ? (
          name || status
        ) : (
          status
        )}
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
