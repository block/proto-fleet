import { CSSProperties, useLayoutEffect, useRef, useState } from "react";
import clsx from "clsx";
import SegmentComponent from "@/shared/components/SegmentedControl/Segment";
import type { Segment, SegmentedControlVariant } from "@/shared/components/SegmentedControl/types";

interface SegmentedControlProps {
  ariaLabel?: string;
  variant?: SegmentedControlVariant;
  className?: string;
  segmentClassName?: string;
  segments: Segment[];
  initialSegmentKey?: string;
  onSelect: (selectedKey: string) => void;
}

const SegmentedControl = ({
  ariaLabel,
  variant = "sliding",
  className,
  segmentClassName,
  segments,
  initialSegmentKey,
  onSelect,
}: SegmentedControlProps) => {
  const segmentRefs = useRef(new Map<string, HTMLButtonElement>());
  const [sliderStyle, setSliderStyle] = useState<CSSProperties>({});

  const [selectedSegment, setSelectedSegment] = useState<string | null>(initialSegmentKey ?? segments[0]?.key);

  useLayoutEffect(() => {
    if (variant === "wrapping") return;
    const calculateSliderStyle = () => {
      if (!selectedSegment) {
        return;
      }
      const segmentElement = segmentRefs.current.get(selectedSegment);
      if (segmentElement === undefined) {
        return;
      }

      // subtract 2px to account for padding
      setSliderStyle({
        transform: `translateX(${segmentElement.offsetLeft - 2}px)`,
        width: `${segmentElement.offsetWidth}px`,
      });
    };

    const timeoutId = setTimeout(calculateSliderStyle, 100);
    return () => {
      clearTimeout(timeoutId);
    };
  }, [segments, selectedSegment, variant]);

  const handleSelect = (selectedKey: string) => {
    setSelectedSegment(selectedKey);
    onSelect(selectedKey);
  };

  if (segments.length === 0) return null;

  return (
    // isolate contains the segment labels' z-10 (Segment.tsx), which only needs
    // to beat the sliding pill below it. Without a stacking context here that
    // z-10 leaks into whatever ancestor has one, where it tied with a modal's
    // sticky header — same z-index, later in the DOM — and the labels painted
    // over the header as the body scrolled under it.
    <div
      className={clsx(
        "relative isolate flex h-full w-fit flex-row gap-2 rounded-3xl bg-core-primary-5 p-[2px]",
        variant === "wrapping" && "max-w-full flex-wrap",
        className,
      )}
      role={ariaLabel ? "group" : undefined}
      aria-label={ariaLabel}
      data-testid="segmented-control"
    >
      {variant === "sliding" ? (
        <div
          aria-hidden="true"
          className="absolute h-[calc(100%-theme(spacing.1))] rounded-3xl bg-surface-elevated-base shadow-100 transition-all duration-200"
          data-testid="segmented-control-indicator"
          style={sliderStyle}
        />
      ) : null}
      {segments.map((segment) => (
        <SegmentComponent
          key={segment.key}
          segmentRef={(node) => {
            if (node === null) {
              segmentRefs.current.delete(segment.key);
            } else {
              segmentRefs.current.set(segment.key, node);
            }
          }}
          className={segmentClassName}
          segment={segment}
          selected={selectedSegment === segment.key}
          variant={variant}
          onSelect={() => handleSelect(segment.key)}
        />
      ))}
    </div>
  );
};

export default SegmentedControl;
