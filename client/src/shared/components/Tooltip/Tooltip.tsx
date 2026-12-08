import clsx from "clsx";

import { Info, Question } from "@/shared/assets/icons";
import { type Position } from "@/shared/constants";

interface TooltipProps {
  header?: string;
  body: string;
  position: Position;
  icon?: "info" | "question";
  /** Extra classes for the icon only; the popup is unaffected. */
  iconClassName?: string;
  widthClassName?: string;
}

const Tooltip = ({
  header,
  body,
  position,
  icon = "question",
  iconClassName,
  widthClassName = "w-80",
}: TooltipProps) => {
  const isBottom = /^bottom/.test(position);
  const isLeft = /left$/.test(position);
  const yPosition = isBottom ? "top-[16px]" : "bottom-[16px]";
  const xPosition = isLeft ? "right-[16px]" : "left-[16px]";
  const peerHover = isBottom ? "peer-hover:translate-y-[11px]" : "peer-hover:translate-y-[-11px]";

  const IconComponent = icon === "info" ? Info : Question;

  return (
    <div className="relative">
      <IconComponent className={clsx("peer cursor-help", iconClassName)} />
      <div
        className={clsx(
          "invisible opacity-0 peer-hover:visible peer-hover:opacity-100",
          "peer-hover:transform peer-hover:transition peer-hover:duration-200",
          "absolute z-50 rounded-lg bg-surface-base p-4 text-text-primary shadow-200",
          widthClassName,
          yPosition,
          xPosition,
          peerHover,
        )}
      >
        {header ? <div className="mb-1 text-heading-100 text-text-primary">{header}</div> : null}
        <div className="text-300 text-text-primary-70">{body}</div>
      </div>
    </div>
  );
};

export default Tooltip;
