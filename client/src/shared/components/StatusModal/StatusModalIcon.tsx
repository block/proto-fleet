import type { ReactNode } from "react";
import { type Intent, INTENT_TEXT_COLORS } from "@/shared/constants/intentColors";

// The icon of the "info" intent is gray here. It does not use the info color.
const colors: Record<Intent, string> = { ...INTENT_TEXT_COLORS, info: "text-text-primary-30" };

export default function StatusModalIcon({ children, intent = "info" }: { children: ReactNode; intent?: Intent }) {
  return <div className={`flex size-8 items-center justify-center ${colors[intent]}`}>{children}</div>;
}
