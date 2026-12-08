import type { PickerOption } from "@/protoFleet/features/alerts/components/SinglePickerField";

export interface QuickWindowOption extends PickerOption {
  hours: number;
}

export const MAX_MAINTENANCE_WINDOW_DURATION_MS = 30 * 24 * 60 * 60 * 1000;

// The alerts pages calculate at this interval if each window is active, so the
// state changes at the start and the end of a window without a reload.
export const MAINTENANCE_WINDOW_CLOCK_INTERVAL_MS = 30_000;

export const MAINTENANCE_WINDOW_QUICK_OPTIONS: QuickWindowOption[] = [
  { id: "1h", label: "1 hour", hours: 1 },
  { id: "4h", label: "4 hours", hours: 4 },
  { id: "8h", label: "8 hours", hours: 8 },
  { id: "24h", label: "1 day", hours: 24 },
  { id: "72h", label: "3 days", hours: 72 },
];

export const toLocalDatetimeValue = (date: Date): string => {
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(
    date.getHours(),
  )}:${pad(date.getMinutes())}`;
};
