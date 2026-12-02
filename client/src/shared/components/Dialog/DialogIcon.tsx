import { ReactNode } from "react";
import clsx from "clsx";
import { type Intent, INTENT_TEXT_COLORS } from "@/shared/constants/intentColors";

interface DialogIconProps {
  children: ReactNode;
  intent?: Intent;
}

const DialogIcon = ({ children, intent }: DialogIconProps) => (
  <div
    className={clsx(
      "flex size-10 items-center justify-center rounded-lg bg-surface-5",
      intent && INTENT_TEXT_COLORS[intent],
    )}
  >
    {children}
  </div>
);

export default DialogIcon;
