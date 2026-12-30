import Checkbox from "@/shared/components/Checkbox";

const label = "Keep current pools if the client has no default";

export const AllocationPoolOption = ({
  checked,
  onChange,
}: {
  checked: boolean;
  onChange: (checked: boolean) => void;
}) => (
  <label className="flex items-start gap-3 text-300 text-text-primary">
    <Checkbox
      ariaLabel={label}
      className="shrink-0"
      checked={checked}
      onChange={(event) => onChange(event.target.checked)}
    />
    <span>
      {label}
      <span className="mt-1 block text-200 text-text-primary-50">
        {checked
          ? "The client’s default takes priority. Without one, each device keeps its current pools and payout account."
          : "Fleet applies the client’s default pool configuration. Without one, Fleet clears the current pools."}
      </span>
    </span>
  </label>
);
