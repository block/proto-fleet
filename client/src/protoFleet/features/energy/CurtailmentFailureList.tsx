import type { ReactElement } from "react";
import clsx from "clsx";

import { formatCurtailmentDeviceNames, formatCurtailmentMinerCount } from "@/protoFleet/api/curtailmentDisplayUtils";
import type { CurtailmentFailures } from "@/protoFleet/api/curtailmentTypes";

interface CurtailmentFailureListProps {
  failures: CurtailmentFailures;
  className?: string;
}

export default function CurtailmentFailureList({ failures, className }: CurtailmentFailureListProps): ReactElement {
  const explainedCount = failures.reasons.reduce((total, { count }) => total + count, 0);
  const otherCount = failures.count - explainedCount;

  return (
    <ul className={clsx("grid gap-1 text-200 text-text-primary-70", className)} data-testid="curtailment-failures">
      {failures.reasons.map((failure) => (
        <li key={`${failure.phase}:${failure.reason}`}>
          <span className="text-text-primary">{`Failed to ${failure.phase} ${formatCurtailmentDeviceNames(failure.deviceNames, failure.count)}`}</span>
          {`: ${failure.reason}`}
        </li>
      ))}
      {otherCount > 0 ? <li>{`${formatCurtailmentMinerCount(otherCount)} failed for other reasons`}</li> : null}
    </ul>
  );
}
