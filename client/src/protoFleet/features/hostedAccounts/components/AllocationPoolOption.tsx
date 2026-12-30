import { useId } from "react";

import { AssetAssignmentIntent } from "@/protoFleet/api/generated/hosted/v1/hosted_pb";
import Checkbox from "@/shared/components/Checkbox";

const label = "Keep current pools if the client has no default";

export const AllocationPoolOption = ({
  intent,
  onChange,
}: {
  intent: AssetAssignmentIntent;
  onChange: (intent: AssetAssignmentIntent) => void;
}) => {
  const descriptionId = useId();
  const checked = intent === AssetAssignmentIntent.ASSIGN_KEEP_POOLS_IF_NO_DEFAULT;
  return (
    <label className="flex items-start gap-3 text-300 text-text-primary">
      <Checkbox
        ariaLabel={label}
        ariaDescribedBy={descriptionId}
        className="shrink-0"
        checked={checked}
        onChange={(event) =>
          onChange(
            event.target.checked ? AssetAssignmentIntent.ASSIGN_KEEP_POOLS_IF_NO_DEFAULT : AssetAssignmentIntent.ASSIGN,
          )
        }
      />
      <span>
        {label}
        <span id={descriptionId} className="mt-1 block text-200 text-text-primary-50">
          {checked
            ? "The client’s default takes priority. Without one, each device keeps its payout account. Fleet copies assigned configurations to the client’s library. The client can reuse saved passwords on other equipment. The first copy becomes the default for future allocations."
            : "Fleet applies the client’s default pool configuration. Without one, Fleet clears the current pools."}
        </span>
      </span>
    </label>
  );
};
