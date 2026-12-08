import type { PlantAlarm } from "@/protoOS/store/contract";
import StatusCircle, { type StatusCircleProps } from "@/shared/components/StatusCircle";

const SEVERITY: Record<
  PlantAlarm["severity"],
  { label: string; status: StatusCircleProps["status"]; className: string }
> = {
  critical: { label: "Critical", status: "error", className: "text-text-critical" },
  error: { label: "Error", status: "error", className: "text-text-critical" },
  warning: { label: "Warning", status: "warning", className: "text-intent-warning-fill" },
  info: { label: "Information", status: "pending", className: "text-text-primary" },
  unknown: { label: "Severity unknown", status: "inactive", className: "text-text-primary-70" },
};

export default function PlantAlarmSeverity({ severity }: { severity: PlantAlarm["severity"] }) {
  const { label, status, className } = SEVERITY[severity];
  return (
    <span className={`inline-flex items-center gap-2 ${className}`}>
      <StatusCircle status={status} variant="simple" width="w-2" removeMargin />
      {label}
    </span>
  );
}
