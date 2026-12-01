import { type ComponentProps, type ReactNode, useLayoutEffect, useRef, useState } from "react";
import clsx from "clsx";
import type { SelectedMetric } from "./AsicMetricContext";
import type { ButtonProps } from "@/shared/components/ButtonGroup";
import Header from "@/shared/components/Header";

type FitBoardViewProps = {
  serial: string;
  selectedMetric: SelectedMetric;
  readingsStale: boolean;
  headerProps: ComponentProps<typeof Header> & { buttons: [ButtonProps] };
  paddingClassName: string;
  location: ReactNode;
  staleAlert: ReactNode;
  metrics: ReactNode;
  topRail: ReactNode;
  bottomRail: ReactNode;
  table: ReactNode;
  children: ReactNode;
  onChipSizeChange: () => void;
};

const FitBoardView = ({
  serial,
  selectedMetric,
  readingsStale,
  headerProps,
  paddingClassName,
  location,
  staleAlert,
  metrics,
  topRail,
  bottomRail,
  table,
  children,
  onChipSizeChange,
}: FitBoardViewProps) => {
  const boardView = useRef<HTMLDivElement>(null);
  const headerRef = useRef<HTMLDivElement>(null);
  const chipGrid = useRef<HTMLDivElement>(null);
  const [chipsEnlarged, setChipsEnlarged] = useState(false);
  const [doneButton] = headerProps.buttons;

  useLayoutEffect(() => {
    const view = boardView.current;
    const header = headerRef.current;
    if (!view || !header) return;

    // Keep keyboard focus below the header when the buttons wrap.
    const observer = new ResizeObserver(() => {
      view.style.scrollPaddingBlockStart = `${header.offsetHeight}px`;
    });
    observer.observe(header);
    return () => observer.disconnect();
  }, []);

  useLayoutEffect(() => {
    const view = boardView.current;
    if (!view) return;

    view.scrollTop = 0;
    const focused = view.ownerDocument.activeElement;
    if (
      focused &&
      view.contains(focused) &&
      focused.matches(":focus-visible") &&
      focused.getBoundingClientRect().top >= view.getBoundingClientRect().bottom
    ) {
      // Move focus so the same Enter press cannot activate a chip.
      chipGrid.current?.focus({ preventScroll: true });
    }
  }, [chipsEnlarged, selectedMetric, serial]);

  const toggleChipSize = () => {
    onChipSizeChange();
    setChipsEnlarged((enlarged) => !enlarged);
  };

  return (
    <div ref={boardView} className="asic-board-view w-full bg-surface-base">
      <div className="asic-board-layout">
        <div className="asic-board-tools">
          <Header
            {...headerProps}
            ref={headerRef}
            className={clsx(headerProps.className, "asic-board-header sticky min-h-16")}
            headingWrapperClassName="asic-board-header-heading"
            stackButtonsOnPhone={false}
            buttonsWrapperClassName="ml-auto! max-w-full shrink-0"
            buttonGroupClassName="flex-wrap"
            iconButtonClassName={clsx(headerProps.iconButtonClassName, "asic-board-header-button")}
            buttons={[
              {
                text: chipsEnlarged ? "Fit board" : "Enlarge chips",
                variant: "secondary",
                onClick: toggleChipSize,
                className: "asic-board-header-button",
              },
              { ...doneButton, className: clsx(doneButton.className, "asic-board-header-button") },
            ]}
          />
          <div className={clsx("asic-board-location flex items-center gap-2 pt-2 pb-1", paddingClassName)}>
            {location}
          </div>
          {staleAlert}
          <div className={clsx("asic-board-metrics my-1.5", paddingClassName)}>{metrics}</div>
        </div>
        <div className="asic-board-content min-w-0">
          <div className={clsx("asic-board-readings", readingsStale && "opacity-50")} data-testid="hashboard-readings">
            {serial ? (
              <div
                role="region"
                aria-label="ASIC grid"
                ref={chipGrid}
                tabIndex={0}
                className={clsx("overflow-x-auto", !chipsEnlarged && "scrollbar-hide")}
              >
                <div
                  className={clsx(paddingClassName, "asic-board-canvas", chipsEnlarged && "asic-board-canvas-enlarged")}
                >
                  {topRail}
                  {table}
                  {bottomRail}
                </div>
              </div>
            ) : null}
          </div>
          {children}
        </div>
      </div>
    </div>
  );
};

export default FitBoardView;
