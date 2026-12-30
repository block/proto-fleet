import { useId } from "react";

import { AssetAssignmentIntent } from "@/protoFleet/api/generated/hosted/v1/hosted_pb";
import Checkbox from "@/shared/components/Checkbox";

const PoolOption = ({
  label,
  description,
  checked,
  onChange,
}: {
  label: string;
  description: string;
  checked: boolean;
  onChange: (checked: boolean) => void;
}) => {
  const descriptionId = useId();
  return (
    <label className="flex items-start gap-3 text-300 text-text-primary">
      <Checkbox
        ariaLabel={label}
        ariaDescribedBy={descriptionId}
        className="shrink-0"
        checked={checked}
        onChange={(event) => onChange(event.target.checked)}
      />
      <span>
        {label}
        <span id={descriptionId} className="mt-1 block text-200 text-text-primary-50">
          {description}
        </span>
      </span>
    </label>
  );
};

export const AllocationPoolOption = ({
  intent,
  canCopy,
  onChange,
}: {
  intent: AssetAssignmentIntent;
  canCopy: boolean;
  onChange: (intent: AssetAssignmentIntent) => void;
}) => {
  const copy = intent === AssetAssignmentIntent.ASSIGN_KEEP_AND_COPY_POOLS_IF_NO_DEFAULT;
  const keep = copy || intent === AssetAssignmentIntent.ASSIGN_KEEP_POOLS_IF_NO_DEFAULT;
  return (
    <>
      <PoolOption
        label="Keep current pools if the client has no default"
        checked={keep}
        onChange={(checked) =>
          onChange(checked ? AssetAssignmentIntent.ASSIGN_KEEP_POOLS_IF_NO_DEFAULT : AssetAssignmentIntent.ASSIGN)
        }
        description={
          keep
            ? "The client’s default takes priority. Without one, each device keeps its payout account."
            : "Fleet applies the client’s default pool configuration. Without one, Fleet clears the current pools."
        }
      />
      {keep ? (
        canCopy ? (
          <PoolOption
            label="Copy saved configurations and passwords to the client’s library"
            description="This requires Manage pool configurations. If the client has no default, the first copy becomes the default for future allocations. The client can reuse saved passwords on other equipment."
            checked={copy}
            onChange={(checked) =>
              onChange(
                checked
                  ? AssetAssignmentIntent.ASSIGN_KEEP_AND_COPY_POOLS_IF_NO_DEFAULT
                  : AssetAssignmentIntent.ASSIGN_KEEP_POOLS_IF_NO_DEFAULT,
              )
            }
          />
        ) : (
          <p className="text-200 text-text-primary-50">
            You can keep device settings. You need Manage pool configurations to copy saved configurations and
            passwords.
          </p>
        )
      ) : null}
    </>
  );
};
