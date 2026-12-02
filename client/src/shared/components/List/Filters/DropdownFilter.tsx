import { RefObject, useCallback, useRef, useState } from "react";
import clsx from "clsx";

import DropdownFilterPopover from "./DropdownFilterPopover";
import { ChevronDown } from "@/shared/assets/icons";
import Button, { sizes, variants } from "@/shared/components/Button";
import { PopoverProvider, usePopover } from "@/shared/components/Popover";
import { positions } from "@/shared/constants";
import { useClickOutside } from "@/shared/hooks/useClickOutside";
import { useDropdownPlacement } from "@/shared/hooks/useDropdownPlacement";

// The height of the parts of the popover that do not scroll.
const POPOVER_CHROME_WITH_BUTTONS = 120;
const POPOVER_CHROME_BASE = 56;

export type DropdownOption = {
  id: string;
  label: string;
  showGroupDivider?: boolean;
};

type DropdownFilterProps = {
  title: string;
  pluralTitle?: string;
  options: DropdownOption[];
  selectedOptions: string[];
  onSelect: (selectedItems: string[]) => void;
  withButtons?: boolean;
  showSelectAll?: boolean;
  closeOnSelect?: boolean;
  className?: string;
  testId?: string;
};

const FilterContent = ({
  title,
  options,
  selectedOptions: externalSelectedItems,
  onSelect,
  withButtons = false,
  showSelectAll = true,
  closeOnSelect = false,
  className,
}: DropdownFilterProps) => {
  const [showPopover, setShowPopover] = useState(false);
  const { triggerRef } = usePopover();
  const popoverRef = useRef<HTMLDivElement>(null) as RefObject<HTMLDivElement>;
  const placement = useDropdownPlacement({ open: showPopover, triggerRef });
  const popoverPosition = placement?.position ?? positions["bottom right"];
  const chromeHeight = withButtons ? POPOVER_CHROME_WITH_BUTTONS : POPOVER_CHROME_BASE;
  const optionsMaxHeight = placement ? Math.max(placement.availableHeight - chromeHeight, 0) : undefined;

  // Only use internal state when buttons are shown
  const [internalSelectedItems, setInternalSelectedItems] = useState<string[]>(externalSelectedItems);

  // Sync internal selection draft with external prop when parent updates.
  // Compare by content — call sites pass `selectedOptions || []` which produces a
  // fresh array on every render when the prop is undefined, so referential inequality
  // would cycle forever.
  const externalKey = externalSelectedItems.join("\u0000");
  const [prevExternalKey, setPrevExternalKey] = useState(externalKey);
  if (withButtons && prevExternalKey !== externalKey) {
    setPrevExternalKey(externalKey);
    setInternalSelectedItems(externalSelectedItems);
  }

  useClickOutside({
    ref: triggerRef,
    onClickOutside: () => setShowPopover(false),
    ignoreSelectors: [".popover-content"],
  });

  const handleToggleItem = useCallback(
    (itemId: string) => {
      if (withButtons) {
        // With buttons - update internal state
        setInternalSelectedItems((prev) => {
          if (prev.includes(itemId)) {
            return prev.filter((id) => id !== itemId);
          }
          return [...prev, itemId];
        });
      } else {
        // Without buttons - toggle and call callback immediately
        const newSelection = externalSelectedItems.includes(itemId)
          ? externalSelectedItems.filter((id) => id !== itemId)
          : [...externalSelectedItems, itemId];
        onSelect(newSelection);
        if (closeOnSelect) {
          setShowPopover(false);
        }
      }
    },
    [withButtons, onSelect, externalSelectedItems, closeOnSelect],
  );

  const handleSelectAll = useCallback(() => {
    if (withButtons) {
      // With buttons - update internal state
      if (internalSelectedItems.length === options.length) {
        setInternalSelectedItems([]);
      } else {
        setInternalSelectedItems(options.map((item) => item.id));
      }
    } else {
      // Without buttons - call callback immediately
      const shouldSelectAll = externalSelectedItems.length !== options.length;
      const newSelection = shouldSelectAll ? options.map((o) => o.id) : [];
      onSelect(newSelection);
    }
  }, [withButtons, externalSelectedItems, options, internalSelectedItems, onSelect]);

  const handleApply = useCallback(() => {
    onSelect(internalSelectedItems);
    setShowPopover(false);
  }, [internalSelectedItems, onSelect]);

  const handleReset = useCallback(() => {
    setInternalSelectedItems([]);
    onSelect([]);
  }, [onSelect]);

  // Use appropriate selected items based on whether buttons are shown
  const displaySelectedItems = withButtons ? internalSelectedItems : externalSelectedItems;

  const allSelected = displaySelectedItems.length === options.length;
  const partiallySelected = displaySelectedItems.length > 0 && displaySelectedItems.length < options.length;

  return (
    <div className={clsx("flex flex-col gap-2", className)}>
      <div ref={triggerRef} className="relative z-10">
        <Button
          variant={showPopover ? variants.secondary : variants.ghost}
          size={sizes.compact}
          textColor="text-text-primary"
          className="overflow-hidden !px-3"
          onClick={() => setShowPopover((prev) => !prev)}
          testId={`filter-dropdown-${title}`}
          suffixIcon={
            <div
              className={clsx("opacity-60 transition-transform duration-200", {
                "rotate-180": showPopover,
              })}
            >
              <ChevronDown width="w-3" />
            </div>
          }
        >
          {title}
        </Button>

        {showPopover ? (
          <DropdownFilterPopover
            options={options}
            displaySelectedItems={displaySelectedItems}
            allSelected={allSelected}
            partiallySelected={partiallySelected}
            handleSelectAll={handleSelectAll}
            handleToggleItem={handleToggleItem}
            withButtons={withButtons}
            showSelectAll={showSelectAll}
            handleReset={handleReset}
            handleApply={handleApply}
            popoverRef={popoverRef}
            optionsMaxHeight={optionsMaxHeight}
            position={popoverPosition}
            closePopover={() => setShowPopover(false)}
          />
        ) : null}
      </div>
    </div>
  );
};

const DropdownFilter = (props: DropdownFilterProps) => {
  return (
    <PopoverProvider>
      <FilterContent {...props} />
    </PopoverProvider>
  );
};

export default DropdownFilter;
