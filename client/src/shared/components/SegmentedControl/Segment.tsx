import { Ref } from "react";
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
  return (
    <button
      ref={segmentRef}
      type="button"
      aria-pressed={selected}
      className={clsx("relative rounded-3xl", {
        "text-emphasis-200": selected,
        "text-200 text-text-primary-30": !selected,
        "bg-surface-elevated-base shadow-100": selected && variant === "wrapping",
      })}
      onClick={onSelect}
    >
      <div className={clsx("relative z-10 px-3 py-1", className)}>{segment.title}</div>
    </button>
  );
};

export default Segment;
