import type { ReactElement } from "react";
import clsx from "clsx";

import type { CurtailmentFailureDetails, CurtailmentFailureReason } from "@/protoFleet/api/curtailmentTypes";

interface CurtailmentFailureListProps {
  details: CurtailmentFailureDetails;
  className?: string;
}

function formatFailedDevices({ deviceNames, count }: CurtailmentFailureReason): string {
  const unnamedCount = count - deviceNames.length;
  const names = deviceNames.join(", ");
  return unnamedCount > 0 ? `${names} and ${unnamedCount.toLocaleString()} more` : names;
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
          <span className="text-text-primary">{`Failed to ${failure.phase} ${formatFailedDevices(failure)}`}</span>
          {`: ${failure.reason}`}
        </li>
      ))}
    </ul>
  );
}
