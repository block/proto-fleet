import { poolStatusIsProblem } from "./status";
import ProgressCircular from "@/shared/components/ProgressCircular";

export const PoolStatus = ({
  status,
  name,
  primaryPool,
  showAssignmentName,
  onDetails,
}: {
  status: string;
  name?: string;
  showAssignmentName?: boolean;
  primaryPool?: { url: string; username: string };
  onDetails: () => void;
}) => {
  const reported = status === "Device configuration" || status === "Container configuration" ? primaryPool : undefined;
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
        {reported?.url ? (
          <span className="block max-w-48" data-dd-privacy="mask">
            <span className="block truncate" title={reported.url}>
              {reported.url.replace(/^stratum2?\+(tcp|ssl|ws):\/\//i, "").split("/")[0]}
            </span>{" "}
            {reported.username ? (
              <span className="block truncate text-200 text-text-primary-70" title={reported.username}>
                {reported.username}
              </span>
            ) : null}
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
