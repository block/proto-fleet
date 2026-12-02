import { RefObject, useCallback, useRef, useState } from "react";

import { type DropdownOption } from "./DropdownFilter";
import DropdownFilterPopover from "./DropdownFilterPopover";
import { DismissTiny } from "@/shared/assets/icons";
import { PopoverProvider, usePopover } from "@/shared/components/Popover";
import { positions } from "@/shared/constants";
import { useClickOutside } from "@/shared/hooks/useClickOutside";
import { useDropdownPlacement } from "@/shared/hooks/useDropdownPlacement";

// The height of the parts of the popover that do not scroll.
const POPOVER_CHROME_BASE = 56;

export type FilterChipProps = {
  filterValue: string;
  title: string;
  pluralTitle?: string;
  options: DropdownOption[];
  selectedIds: string[];
  onChange: (selectedIds: string[]) => void;
  onClear: () => void;
  onOpenChange?: (open: boolean) => void;
};

const FilterChipContent = ({
  filterValue,
  title,
  pluralTitle,
  options,
  selectedIds,
  onChange,
  onClear,
  onOpenChange,
}: FilterChipProps) => {
  const [showPopover, setShowPopoverState] = useState(false);
  const { triggerRef } = usePopover();
  const setShowPopover = useCallback(
    (next: boolean | ((prev: boolean) => boolean)) => {
      setShowPopoverState((prev) => {
        const value = typeof next === "function" ? next(prev) : next;
        if (value !== prev) onOpenChange?.(value);
        return value;
      });
    },
    [onOpenChange],
  );
  const popoverRef = useRef<HTMLDivElement>(null) as RefObject<HTMLDivElement>;
  const placement = useDropdownPlacement({ open: showPopover, triggerRef });
  const popoverPosition = placement?.position ?? positions["bottom right"];
  const optionsMaxHeight = placement ? Math.max(placement.availableHeight - POPOVER_CHROME_BASE, 0) : undefined;

  useClickOutside({
    ref: triggerRef,
    onClickOutside: () => setShowPopover(false),
    ignoreSelectors: [".popover-content"],
  });

  const handleToggleItem = useCallback(
    (itemId: string) => {
      const next = selectedIds.includes(itemId) ? selectedIds.filter((id) => id !== itemId) : [...selectedIds, itemId];
      onChange(next);
    },
    [selectedIds, onChange],
  );

  const handleSelectAll = useCallback(() => {
    onChange(selectedIds.length === options.length ? [] : options.map((option) => option.id));
  }, [selectedIds, options, onChange]);

  const allSelected = selectedIds.length > 0 && selectedIds.length === options.length;
  const partiallySelected = selectedIds.length > 0 && selectedIds.length < options.length;

  const plural = pluralTitle ?? `${title}s`;
  let summary: string;
  if (selectedIds.length === 1) {
    const match = options.find((option) => option.id === selectedIds[0]);
    summary = match?.label ?? "";
  } else {
    summary = `${selectedIds.length} ${plural}`;
  }

  return (
    <div
      ref={triggerRef}
      className="relative inline-flex max-w-[min(18rem,calc(100vw-3rem))] shrink-0"
      data-testid={`active-filter-${filterValue}`}
    >
      <div className="inline-flex min-w-0 items-stretch overflow-hidden rounded-3xl text-emphasis-300">
        <span className="flex shrink-0 items-center bg-intent-warning-fill px-3 py-1 whitespace-nowrap text-text-base-contrast-static">
          {title}
        </span>
        <button
          type="button"
          onClick={() => setShowPopover((prev) => !prev)}
          className="flex min-w-0 cursor-pointer items-center bg-core-primary-5 px-3 py-1 text-text-primary hover:opacity-80"
          data-testid={`active-filter-${filterValue}-edit`}
          aria-haspopup="dialog"
          aria-expanded={showPopover}
          title={summary}
        >
          <span className="min-w-0 truncate whitespace-nowrap">{summary}</span>
        </button>
        <button
          type="button"
          onClick={onClear}
          className="flex shrink-0 cursor-pointer items-center bg-core-primary-5 py-1 pr-3 pl-1 text-text-primary hover:opacity-80"
          data-testid={`active-filter-${filterValue}-clear`}
          aria-label={`Clear ${title} filter`}
        >
          <DismissTiny />
        </button>
      </div>

      {showPopover ? (
        <DropdownFilterPopover
          options={options}
          displaySelectedItems={selectedIds}
          allSelected={allSelected}
          partiallySelected={partiallySelected}
          handleSelectAll={handleSelectAll}
          handleToggleItem={handleToggleItem}
          withButtons={false}
          showSelectAll={false}
          handleReset={() => onChange([])}
          handleApply={() => setShowPopover(false)}
          popoverRef={popoverRef}
          optionsMaxHeight={optionsMaxHeight}
          position={popoverPosition}
          freezePosition
          closePopover={() => setShowPopover(false)}
        />
      ) : null}
    </div>
  );
};

const FilterChip = (props: FilterChipProps) => (
  <PopoverProvider>
    <FilterChipContent {...props} />
  </PopoverProvider>
);

export default FilterChip;
