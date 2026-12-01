import { KeyboardEvent, Ref } from "react";
import clsx from "clsx";
import type { SegmentedControlVariant, Segment as SegmentType } from "@/shared/components/SegmentedControl/types";

interface SegmentProps {
  segmentRef: Ref<HTMLButtonElement>;
  className?: string;
  segment: SegmentType;
  selected?: boolean;
  variant: SegmentedControlVariant;
  onSelect: () => void;
}

const Segment = ({ segmentRef, className, segment, selected = false, variant, onSelect }: SegmentProps) => {
  const onKeyDown = (key: string) => {
    if (key === "Enter") {
      onSelect();
    }
  };

  return (
    <button
      ref={segmentRef}
      aria-pressed={selected}
      className={clsx("relative rounded-3xl", {
        "text-emphasis-200": selected,
        "text-200 text-text-primary-30": !selected,
        "bg-surface-elevated-base shadow-100": selected && variant === "wrapping",
      })}
      onMouseDown={onSelect}
      onKeyDown={(e: KeyboardEvent<HTMLButtonElement>) => onKeyDown(e.key)}
    >
      <div className={clsx("relative z-10 px-3 py-1", className)}>{segment.title}</div>
    </button>
  );
};

export default Segment;
