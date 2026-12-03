/** The severity of a message or a state. */
export type Intent = "info" | "success" | "warning" | "critical";

/** The text and icon color class of each intent. */
export const INTENT_TEXT_COLORS: Record<Intent, string> = {
  info: "text-intent-info-fill",
  success: "text-intent-success-fill",
  warning: "text-intent-warning-fill",
  critical: "text-intent-critical-fill",
};

/** The background color class of each intent. */
export const INTENT_BACKGROUND_COLORS: Record<Intent, string> = {
  info: "bg-intent-info-fill",
  success: "bg-intent-success-fill",
  warning: "bg-intent-warning-fill",
  critical: "bg-intent-critical-fill",
};
