import type { ReactElement } from "react";
import clsx from "clsx";

import { formatCurtailmentDeviceNames } from "@/protoFleet/api/curtailmentDisplayUtils";
import type { CurtailmentFailureDetails } from "@/protoFleet/api/curtailmentTypes";

interface CurtailmentFailureListProps {
  details: CurtailmentFailureDetails;
  className?: string;
}

export default function CurtailmentFailureList({
  details: { failures, loadFailed },
  className,
}: CurtailmentFailureListProps): ReactElement | null {
  if (!failures) {
    return loadFailed ? (
      <div className={clsx("text-200 text-text-primary-70", className)}>Failure details are unavailable.</div>
    ) : null;
  }

  return (
    <ul className={clsx("grid gap-1 text-200 text-text-primary-70", className)} data-testid="curtailment-failures">
      {failures.reasons.map((failure) => (
        <li key={`${failure.phase}:${failure.reason}`}>
          <span className="text-text-primary">{`Failed to ${failure.phase} ${formatCurtailmentDeviceNames(failure.deviceNames, failure.count)}`}</span>
          {`: ${failure.reason}`}
        </li>
      ))}
    </ul>
  );
}
