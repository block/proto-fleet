import {
  ChangeEvent,
  cloneElement,
  type CSSProperties,
  Fragment,
  isValidElement,
  type MouseEvent,
  type MutableRefObject,
  ReactNode,
  Ref,
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
} from "react";
import clsx from "clsx";
import {
  closestCenter,
  DndContext,
  DragEndEvent,
  KeyboardSensor,
  PointerSensor,
  type UniqueIdentifier,
  useSensor,
  useSensors,
} from "@dnd-kit/core";
import {
  SortableContext,
  sortableKeyboardCoordinates,
  useSortable,
  verticalListSortingStrategy,
} from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";

import Button, { sizes, variants } from "@/shared/components/Button";
import Checkbox from "@/shared/components/Checkbox";
import Filters from "@/shared/components/List/Filters";
import { ActiveFilters, FilterItem } from "@/shared/components/List/Filters/types";
import ListActions from "@/shared/components/List/ListActions";
import { formatListCountLabel } from "@/shared/components/List/listCountLabel";
import {
  ColConfig,
  ColTitles,
  ListAction,
  resolveListActionValue,
  SORT_ASC,
  SORT_DESC,
  SortDirection,
} from "@/shared/components/List/types";
import { PopoverProvider } from "@/shared/components/Popover";
import ProgressCircular from "@/shared/components/ProgressCircular";
import Radio from "@/shared/components/Radio";
import SortIndicator from "@/shared/components/SortIndicator";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";
import { Breakpoint, breakpoints } from "@/shared/constants/breakpoints";
import { useStickyState } from "@/shared/hooks/useStickyState";

const INTERACTIVE_ELEMENT_SELECTOR =
  'button, a, input, select, textarea, [role="button"], [role="link"], [data-interactive]';

const isStandaloneInactivePlaceholder = (content: ReactNode): boolean => {
  if (content === INACTIVE_PLACEHOLDER) return true;

  if (!isValidElement<{ children?: ReactNode }>(content)) return false;

  return content.props.children === INACTIVE_PLACEHOLDER;
};

const renderTableCellContent = (content: ReactNode): ReactNode => {
  if (content === INACTIVE_PLACEHOLDER) {
    return <span className="text-text-primary-50">{INACTIVE_PLACEHOLDER}</span>;
  }

  if (isValidElement<{ children?: ReactNode; className?: string }>(content)) {
    if (content.props.children === INACTIVE_PLACEHOLDER) {
      return cloneElement(content, {
        className: clsx(content.props.className, "text-text-primary-50"),
      });
    }
  }

  return content;
};

const getCssPixelValue = (variable: string) => {
  const value = window.getComputedStyle(document.body).getPropertyValue(variable);
  const parsedValue = Number.parseFloat(value);
  return Number.isFinite(parsedValue) ? parsedValue : 0;
};

const getActiveBreakpoint = (): Breakpoint => {
  const width = window.innerWidth;
  const phoneMaxWidth = getCssPixelValue("--phone-max-width");
  const tabletMaxWidth = getCssPixelValue("--tablet-max-width");
  const laptopMaxWidth = getCssPixelValue("--laptop-max-width");

  if (width > laptopMaxWidth) return breakpoints.desktop;
  if (width > tabletMaxWidth) return breakpoints.laptop;
  if (width > phoneMaxWidth) return breakpoints.tablet;
  return breakpoints.phone;
};

const getOverflowMeasurementWidth = (
  table: HTMLTableElement,
  paddingRight: Partial<Record<Breakpoint, string>> | undefined,
  hasHorizontalOverflow: boolean,
) => {
  if (!paddingRight || !hasHorizontalOverflow) {
    return table.offsetWidth;
  }

  const activePadding = Number.parseFloat(paddingRight[getActiveBreakpoint()] ?? "0");
  return table.offsetWidth - (Number.isFinite(activePadding) ? activePadding : 0);
};

type SelectionMode = "none" | "all" | "subset";

export type ListChildRow<ColKey extends string> = {
  key: string;
  label: string;
  highlighted?: boolean;
  cells: Partial<Record<ColKey, ReactNode>>;
  /** Optional parent-managed selection control. Children do not join bulk selection. */
  selection?: ReactNode;
};

type ControlledSelectionModeProps<ItemKeyValueType> = {
  customSelectedItems: ItemKeyValueType[];
  customSetSelectedItems: (selected: ItemKeyValueType[]) => void;
  /**
   * Callback when selection mode changes.
   * "all": Select All with no row hidden by a client-side filter, or a row
   * change that selects every selectable row. Both also need `hasActiveFilters`
   * to be false and `pageScopedSelection` and `preserveOffPageSelection` unset.
   * "subset": any other change that leaves a selection.
   * "none": the selection is empty.
   */
  onSelectionModeChange: (mode: SelectionMode) => void;
  /**
   * Controlled selection mode value.
   * Use with customSelectedItems/customSetSelectedItems when the parent owns
   * selection state and needs to keep the list's derived mode in sync.
   */
  customSelectionMode: SelectionMode;
};

type UncontrolledSelectionModeProps<ItemKeyValueType> = {
  customSelectedItems?: ItemKeyValueType[];
  customSetSelectedItems?: (selected: ItemKeyValueType[]) => void;
  /**
   * Callback when selection mode changes.
   * "all": Select All with no row hidden by a client-side filter, or a row
   * change that selects every selectable row. Both also need `hasActiveFilters`
   * to be false and `pageScopedSelection` and `preserveOffPageSelection` unset.
   * "subset": any other change that leaves a selection.
   * "none": the selection is empty.
   */
  onSelectionModeChange?: (mode: SelectionMode) => void;
  customSelectionMode?: undefined;
};

type RowReorderDisabledProps = {
  onRowReorder?: undefined;
  rowDragHandleColumn?: undefined;
};

type RowReorderEnabledProps<ColKey extends string, ItemKeyValueType> = {
  onRowReorder: (
    activeId: ItemKeyValueType,
    overId: ItemKeyValueType,
    visibleItemKeys: ItemKeyValueType[],
  ) => void | Promise<void>;
  /**
   * Column key that renders the drag handle when row reordering is enabled.
   */
  rowDragHandleColumn: ColKey;
};

type ListProps<ListItem, ItemKeyValueType, ColKey extends string = keyof ListItem & string> = {
  /** Children stay outside filtering, counts, bulk selection and sorting. */
  getChildRows?: (item: ListItem) => ListChildRow<ColKey>[];
  activeCols: ColKey[];
  colTitles: ColTitles<ColKey>;
  colConfig: ColConfig<ListItem, ItemKeyValueType, ColKey>;
  filters?: FilterItem[];
  filterItem?: (item: ListItem, filters: ActiveFilters) => boolean;
  onServerFilter?: (filters: ActiveFilters) => Promise<void>;
  filterSize?: keyof typeof sizes;
  headerControls?: ReactNode;
  /** Controls rendered at the trailing edge of the filter group, between
   * the last filter pill and the right-aligned `headerControls`. A control
   * that grows on activation (the collapsible search) expands into that gap
   * instead of pushing its siblings. */
  trailingFilterControls?: ReactNode;
  items: ListItem[];
  itemKey: keyof ListItem;
  itemSelectable?: boolean;
  rowSelectionLabel?: (item: ListItem) => string;
  isRowPartiallySelected?: (item: ListItem) => boolean;
  /**
   * Controls whether selectable rows use checkboxes (multi-select) or radio buttons (single-select).
   * Defaults to "checkbox". When "radio", the header select-all is hidden and only one item can be selected.
   */
  selectionType?: "checkbox" | "radio";
  initialSelectedItems?: ItemKeyValueType[];
  disabled?: boolean;
  actions?: ListAction<ListItem>[];
  actionPlaceholder?: (item: ListItem) => ReactNode;
  noDataElement?: ReactNode;
  emptyStateRow?: ReactNode;
  renderActionBar?: (
    selectedItems: ItemKeyValueType[],
    clearSelection: () => void,
    selectionMode: SelectionMode,
    totalSelectable?: number,
  ) => ReactNode;
  containerClassName?: string;
  tableClassName?: string;
  /** Draw a separator after this row; defaults to every row. */
  showRowDivider?: (item: ListItem) => boolean;
  /**
   * Overrides the filter row's default `py-6` vertical padding. The `gap-4`
   * spacing and the horizontal list padding are always applied; only the
   * top/bottom padding is replaced. Lets a page-scroll consumer (e.g. the
   * Miners tab) line its filter row up with sibling tabs that render their
   * filter row in a `pt-10 … pb-6` container outside the List.
   */
  filtersClassName?: string;
  paddingLeft?: Partial<Record<Breakpoint, string>>;
  paddingRight?: Partial<Record<Breakpoint, string>>;
  /**
   * true: contain table scrolling; false: page scrolling on laptop/desktop,
   * with a bounded table on smaller screens; "page": page scrolling at every
   * breakpoint. Page mode requires an ancestor that owns both scroll axes.
   */
  overflowContainer?: boolean | "page";
  stickyChromePaddingLeft?: Partial<Record<Breakpoint, string>>;
  /**
   * Extra classes for the sticky-left chrome (filter row and count).
   * Used in page-scroll mode to give them an explicit viewport width so they
   * stay pinned while the table scrolls the page horizontally. Left empty for
   * bounded lists, where the chrome never moves.
   */
  stickyChromeClassName?: string;
  stickyBgColor?: string;
  total?: number;
  /**
   * Total number of *non-selectable* items across all pages (drives
   * `totalSelectable = total - totalDisabled`, used for action-bar copy and
   * confirmation counts). When `isRowSelectable` is provided, this must
   * count rows for which `isRowSelectable` returns false — not rows that
   * are merely greyed via `isRowDisabled`. Pass 0 when every row is
   * selectable regardless of disabled styling.
   */
  totalDisabled?: number;
  itemName?: {
    singular: string;
    plural: string;
  };
  /**
   * Unfiltered total for the current scope. When provided alongside an active
   * filter set (`hasActiveFilters`), the built-in count line reads "X of Y
   * nouns" once the filtered `total` diverges from this value; otherwise it
   * falls back to the plain "X nouns" form. Leave unset for lists that have no
   * meaningful unfiltered denominator.
   */
  totalUnfiltered?: number;
  initialActiveFilters?: ActiveFilters;
  /**
   * When true, suppresses the built-in item count display below the filter bar.
   * Use when the parent component renders its own count.
   */
  hideTotal?: boolean;
  /**
   * Optional callback to attach refs to list row elements.
   * Useful for viewport visibility tracking (Intersection Observer).
   * @param itemKey - The key value of the item
   * @param element - The tr element for the row (null on unmount)
   */
  itemRef?: (itemKey: ItemKeyValueType, element: HTMLTableRowElement | null) => void;
  /**
   * Whether server-side filters are currently active.
   * Used to determine selection mode: "all" (no filters) vs "subset" (with filters).
   */
  hasActiveFilters?: boolean;
  /**
   * Callback when filters change.
   * Called with the current active filters whenever the user modifies filters.
   */
  onFilterChange?: (filters: ActiveFilters) => void;
  /*
   * Optional callback for infinite scroll. Called when the user scrolls
   * near the bottom of the list.
   */
  onLoadMore?: () => void;
  /**
   * Whether more items are available to load. When false, onLoadMore
   * will not be triggered.
   */
  hasMore?: boolean;
  /**
   * Whether the list is currently loading more items.
   */
  isLoadingMore?: boolean;
  /**
   * Greys out the row. Also blocks selection unless `isRowSelectable` is
   * passed to opt into the split.
   */
  isRowDisabled?: (item: ListItem) => boolean;
  /**
   * Whether the row may be selected. Defaults to `!isRowDisabled?.(item)`;
   * provide explicitly to keep a greyed row checkable.
   */
  isRowSelectable?: (item: ListItem) => boolean;
  /**
   * Optional set of column keys that should NOT be affected by disabled row styling.
   * These columns will maintain full opacity even when the row is disabled.
   */
  columnsExemptFromDisabledStyling?: Set<ColKey>;
  /**
   * Set of column keys that support sorting.
   * When provided, these columns will have clickable headers with sort indicators.
   */
  sortableColumns?: Set<ColKey>;
  /**
   * Current sort state. When provided, shows sort indicator on the sorted column.
   */
  currentSort?: { field: ColKey; direction: SortDirection };
  /**
   * Callback fired when a sortable column header is clicked.
   * The direction passed is the NEW direction to sort by.
   */
  onSort?: (field: ColKey, direction: SortDirection) => void;
  stickyFirstColumn?: boolean;
  /** Scroll away the leading gutter, keeping 8px between pinned content and the edge. */
  scrollLeadingPadding?: boolean;
  /**
   * Optional callback to determine the default sort direction for a column.
   * Called when clicking on a column that isn't currently sorted.
   * Defaults to "asc" if not provided.
   */
  getDefaultSortDirection?: (field: ColKey) => SortDirection;
  /**
   * Optional content to render at the bottom of the scroll container.
   * Useful for pagination controls that should scroll with the list content.
   */
  footerContent?: ReactNode;
  /**
   * When true, apply the configured column widths to the <th>/<td> cells
   * instead of the inner content wrapper. Use this when the configured width
   * should represent the total cell width including inner padding.
   */
  applyColumnWidthsToCells?: boolean;
  /**
   * Ref forwarded to the scrollable container element.
   * Useful for programmatic scroll control (e.g., scroll-to-top on pagination).
   */
  scrollRef?: Ref<HTMLDivElement>;
  /**
   * When true, skips automatic cleanup of customSelectedItems that are not
   * in the current items list. Use for paginated lists where the parent
   * manages selections across pages.
   */
  preserveOffPageSelection?: boolean;
  /**
   * When true, header and row checkbox behavior stays scoped to the current
   * page instead of promoting selection into a dataset-wide "all" state.
   */
  pageScopedSelection?: boolean;
  /**
   * Optional accessibility labels for column headers when the visible title is empty or abbreviated.
   */
  columnHeaderAriaLabels?: Partial<Record<ColKey, string>>;
  /**
   * Optional callback fired when a row is clicked.
   * When provided, rows get cursor-pointer and hover styling.
   *
   * Standard interactive descendants (button, a, input, select, textarea,
   * [role="button"], [role="link"]) are automatically excluded — clicks on
   * them will not trigger this callback. For non-standard interactive elements
   * (e.g. a clickable `<div>`), add the `data-interactive` attribute.
   */
  onRowClick?: (item: ListItem, index: number) => void;
} & (ControlledSelectionModeProps<ItemKeyValueType> | UncontrolledSelectionModeProps<ItemKeyValueType>) &
  (RowReorderDisabledProps | RowReorderEnabledProps<ColKey, ItemKeyValueType>);

type SortableDragHandleProps = Pick<ReturnType<typeof useSortable>, "attributes" | "listeners">;

type ListRowRenderProps<ListItem, ItemKeyValueType, ColKey extends string = keyof ListItem & string> = {
  childRow?: ListChildRow<ColKey>;
  item: ListItem;
  index: number;
  itemKey: keyof ListItem;
  itemSelectable: boolean;
  rowSelectionLabel?: (item: ListItem) => string;
  isRowPartiallySelected?: (item: ListItem) => boolean;
  selectionType: "checkbox" | "radio";
  radioGroupName: string;
  pageScopedSelection: boolean;
  currentSelectionMode: SelectionMode;
  currentSelectedItems: ItemKeyValueType[];
  activeCols: ColKey[];
  actions: ListAction<ListItem>[];
  actionPlaceholder?: (item: ListItem) => ReactNode;
  rowDisabled: boolean;
  rowSelectable: boolean;
  columnsExemptFromDisabledStyling?: Set<ColKey>;
  colConfig: ColConfig<ListItem, ItemKeyValueType, ColKey>;
  tdClassList: string;
  firstStickyClasses: string;
  secondStickyClasses: string;
  stickyFirstColumn: boolean;
  flushFirstColumn: boolean;
  columnShadowBaseClassList: string;
  columnShadowVisibleClassList: string;
  stickyStateHorizontalIsStuck: boolean;
  applyColumnWidthsToCells: boolean;
  extendRowDividerToContainerEdge: boolean;
  rightPaddingClasses: string;
  paddingCssVariables: Record<string, string>;
  tdPaddingClassList: string;
  disabled: boolean;
  handleSelectItem: (
    itemKeyValue: ItemKeyValueType,
    checked: boolean,
    index: number,
    event: ChangeEvent<HTMLInputElement>,
  ) => void;
  itemRef?: (itemKey: ItemKeyValueType, element: HTMLTableRowElement | null) => void;
  rowDragHandleColumn?: ColKey;
  dragHandleProps?: SortableDragHandleProps;
  showDivider: boolean;
  rowClassName?: string;
  rowStyle?: CSSProperties;
  rowRef?: (element: HTMLTableRowElement | null) => void;
  onRowClick?: (item: ListItem, index: number) => void;
};

const renderListRow = <ListItem, ItemKeyValueType, ColKey extends string = keyof ListItem & string>({
  childRow,
  item,
  index,
  itemKey,
  itemSelectable,
  rowSelectionLabel,
  isRowPartiallySelected,
  selectionType,
  radioGroupName,
  pageScopedSelection,
  currentSelectionMode,
  currentSelectedItems,
  activeCols,
  actions,
  actionPlaceholder,
  rowDisabled,
  rowSelectable,
  columnsExemptFromDisabledStyling,
  colConfig,
  tdClassList,
  firstStickyClasses,
  secondStickyClasses,
  stickyFirstColumn,
  flushFirstColumn,
  columnShadowBaseClassList,
  columnShadowVisibleClassList,
  stickyStateHorizontalIsStuck,
  applyColumnWidthsToCells,
  extendRowDividerToContainerEdge,
  rightPaddingClasses,
  paddingCssVariables,
  tdPaddingClassList,
  disabled,
  handleSelectItem,
  itemRef,
  rowDragHandleColumn,
  dragHandleProps,
  showDivider,
  rowClassName = showDivider ? rowClassList : undefined,
  rowStyle,
  rowRef,
  onRowClick,
}: ListRowRenderProps<ListItem, ItemKeyValueType, ColKey>) => {
  const visibleActions = childRow ? [] : actions.filter((action) => !resolveListActionValue(action.hidden, item));
  const placeholderContent = childRow ? undefined : actionPlaceholder?.(item);
  const singleVisibleAction = visibleActions.length === 1 ? visibleActions[0] : null;
  const singleVisibleActionTitle = singleVisibleAction
    ? resolveListActionValue(singleVisibleAction.title, item)
    : undefined;
  const singleVisibleActionDisabled = singleVisibleAction
    ? rowDisabled || resolveListActionValue(singleVisibleAction.disabled, item) === true
    : rowDisabled;
  const singleVisibleActionVariant =
    singleVisibleAction && resolveListActionValue(singleVisibleAction.variant, item) === "destructive"
      ? variants.secondaryDanger
      : variants.secondary;
  const rowKey = item[itemKey] as ItemKeyValueType;
  const isActionColumnVisible = actions.length > 0;
  const shouldExtendDividerForDataCell =
    extendRowDividerToContainerEdge && !isActionColumnVisible && activeCols.length > 0;

  return (
    <tr
      id={childRow?.key}
      aria-label={childRow?.label}
      key={rowKey as string | number}
      className={clsx(
        rowClassName,
        onRowClick && "group cursor-pointer",
        childRow?.highlighted &&
          "[&>td]:bg-[linear-gradient(var(--color-core-accent-10),var(--color-core-accent-10))] [&>td:first-child]:inset-shadow-[3px_0_var(--color-core-accent-fill)]",
      )}
      ref={(element) => {
        itemRef?.(rowKey, element);
        rowRef?.(element);
      }}
      data-testid={childRow ? "list-child-row" : "list-row"}
      style={rowStyle}
      onClick={
        onRowClick
          ? (e: MouseEvent<HTMLTableRowElement>) => {
              const target = e.target;
              if (!(target instanceof Element)) return;
              if (!e.currentTarget.contains(target)) return;
              if (target.closest(INTERACTIVE_ELEMENT_SELECTOR)) return;
              if (target.closest("[data-no-row-click]")) return;
              onRowClick(item, index);
            }
          : undefined
      }
      onKeyDown={
        onRowClick
          ? (e) => {
              if (e.key === "Enter" || e.key === " ") {
                const target = e.target;
                if (!(target instanceof Element)) return;
                if (target.closest(INTERACTIVE_ELEMENT_SELECTOR)) return;
                e.preventDefault();
                onRowClick(item, index);
              }
            }
          : undefined
      }
      tabIndex={onRowClick ? 0 : undefined}
    >
      {itemSelectable ? (
        <td
          className={clsx(tdClassList, firstStickyClasses, "w-9", onRowClick && rowHoverOverlayClassList)}
          style={paddingCssVariables}
          data-testid="checkbox"
          data-no-row-click
        >
          <div
            className={clsx("w-9 truncate overflow-hidden py-3", {
              "opacity-50": rowDisabled,
            })}
          >
            {childRow ? (
              (childRow.selection ?? null)
            ) : selectionType === "radio" ? (
              <Radio
                name={radioGroupName}
                value={String(rowKey)}
                selected={currentSelectedItems.includes(rowKey)}
                onChange={(e) => handleSelectItem(rowKey, e.target.checked, index, e)}
                disabled={!rowSelectable}
              />
            ) : (
              <Checkbox
                ariaLabel={rowSelectionLabel?.(item) ?? `Select ${String(rowKey)}`}
                partiallyChecked={isRowPartiallySelected?.(item)}
                checked={
                  pageScopedSelection && currentSelectionMode === "all"
                    ? rowSelectable
                    : currentSelectedItems.includes(rowKey)
                }
                onChange={(e) => handleSelectItem(rowKey, e.target.checked, index, e)}
                disabled={!rowSelectable}
              />
            )}
          </div>
        </td>
      ) : null}

      {activeCols.map((row, columnIndex) => {
        const isExempt = columnsExemptFromDisabledStyling?.has(row) ?? false;
        const columnWidthClass = colConfig[row]?.width;
        const allowWrap = colConfig[row]?.allowWrap ?? false;
        const allowOverflow = colConfig[row]?.allowOverflow ?? false;
        const overflowClass = allowOverflow
          ? "overflow-visible"
          : allowWrap
            ? "overflow-hidden"
            : "truncate overflow-hidden";
        const content = childRow
          ? (childRow.cells[row] ?? INACTIVE_PLACEHOLDER)
          : colConfig[row]?.component
            ? colConfig[row].component(item, currentSelectedItems)
            : typeof item === "object" && item !== null && row in item
              ? ((item as Record<string, unknown>)[row as string] as ReactNode)
              : null;
        const isInactivePlaceholder = isStandaloneInactivePlaceholder(content);
        const cellContent = renderTableCellContent(content);
        const isDragHandleColumn = rowDragHandleColumn === row && dragHandleProps !== undefined;

        return (
          <td
            className={clsx(
              tdClassList,
              onRowClick && rowHoverOverlayClassList,
              columnIndex === 0 && stickyFirstColumn && (itemSelectable ? secondStickyClasses : firstStickyClasses),
              columnIndex === 0 && stickyFirstColumn && columnShadowBaseClassList,
              columnIndex === 0 && stickyFirstColumn && stickyStateHorizontalIsStuck && columnShadowVisibleClassList,
              columnIndex === 0 && stickyFirstColumn && "border-r border-border-5 phone:border-r-0",
              columnIndex === activeCols.length - 1 && shouldExtendDividerForDataCell && "relative",
              applyColumnWidthsToCells && columnWidthClass,
              columnIndex === activeCols.length - 1 && rightPaddingClasses,
            )}
            key={row}
            style={paddingCssVariables}
            data-testid={row}
          >
            <div
              className={clsx(
                overflowClass,
                colConfig[row]?.align === "right" && "text-right",
                columnIndex === 0 && flushFirstColumn
                  ? "py-3 pr-2"
                  : columnIndex === 1 && stickyFirstColumn
                    ? "py-3 pr-2 pl-4 phone:pl-2"
                    : tdPaddingClassList,
                applyColumnWidthsToCells ? "box-border w-full" : columnWidthClass,
                {
                  "opacity-50": rowDisabled && !isExempt,
                },
                {
                  "text-core-primary-50": disabled,
                  "text-text-primary-50": isInactivePlaceholder,
                },
              )}
            >
              {isDragHandleColumn ? (
                <div
                  {...dragHandleProps.attributes}
                  {...dragHandleProps.listeners}
                  role="button"
                  aria-label="Drag to reorder row"
                  tabIndex={0}
                  className="cursor-grab touch-none active:cursor-grabbing"
                  data-testid="reorder-handle"
                >
                  {cellContent}
                </div>
              ) : (
                cellContent
              )}
            </div>
            {columnIndex === activeCols.length - 1 && shouldExtendDividerForDataCell ? (
              <div aria-hidden className={rowDividerExtensionClassList} data-testid="row-divider-extension" />
            ) : null}
          </td>
        );
      })}

      {visibleActions.length === 1 && singleVisibleAction && singleVisibleActionTitle ? (
        <td
          className={clsx(tdClassList, onRowClick && rowHoverOverlayClassList, {
            "opacity-50": rowDisabled,
            relative: extendRowDividerToContainerEdge,
          })}
          data-testid="action"
          data-no-row-click
        >
          <div className={clsx("flex justify-end", tdPaddingClassList)}>
            <Button
              variant={singleVisibleActionVariant}
              size={sizes.compact}
              text={singleVisibleActionTitle}
              onClick={() => singleVisibleAction.actionHandler(item)}
              disabled={singleVisibleActionDisabled}
            />
          </div>
          {extendRowDividerToContainerEdge ? (
            <div aria-hidden className={rowDividerExtensionClassList} data-testid="row-divider-extension" />
          ) : null}
        </td>
      ) : visibleActions.length > 1 ? (
        <td
          className={clsx(tdClassList, onRowClick && rowHoverOverlayClassList, {
            "opacity-50": rowDisabled,
            relative: extendRowDividerToContainerEdge,
          })}
          data-testid="action"
          data-no-row-click
        >
          <div className={clsx("w-11", tdPaddingClassList)}>
            <PopoverProvider>
              <ListActions<ListItem> item={item} actions={visibleActions} disabled={rowDisabled} />
            </PopoverProvider>
          </div>
          {extendRowDividerToContainerEdge ? (
            <div aria-hidden className={rowDividerExtensionClassList} data-testid="row-divider-extension" />
          ) : null}
        </td>
      ) : actions.length > 0 ? (
        <td
          className={clsx(tdClassList, onRowClick && rowHoverOverlayClassList, {
            "opacity-50": rowDisabled,
            relative: extendRowDividerToContainerEdge,
          })}
          data-testid="action"
          data-no-row-click
        >
          <div className={clsx("flex w-11 justify-center", tdPaddingClassList)}>{placeholderContent}</div>
          {extendRowDividerToContainerEdge ? (
            <div aria-hidden className={rowDividerExtensionClassList} data-testid="row-divider-extension" />
          ) : null}
        </td>
      ) : null}
    </tr>
  );
};

type StaticListRowProps<ListItem, ItemKeyValueType, ColKey extends string = keyof ListItem & string> = Omit<
  ListRowRenderProps<ListItem, ItemKeyValueType, ColKey>,
  "rowRef" | "rowStyle" | "rowClassName" | "dragHandleProps"
>;

const StaticListRow = <ListItem, ItemKeyValueType, ColKey extends string = keyof ListItem & string>(
  props: StaticListRowProps<ListItem, ItemKeyValueType, ColKey>,
) => renderListRow(props);

type SortableListRowProps<
  ListItem,
  ItemKeyValueType,
  ColKey extends string = keyof ListItem & string,
> = StaticListRowProps<ListItem, ItemKeyValueType, ColKey> & {
  dragId: UniqueIdentifier;
};

const SortableListRow = <ListItem, ItemKeyValueType, ColKey extends string = keyof ListItem & string>({
  dragId,
  ...props
}: SortableListRowProps<ListItem, ItemKeyValueType, ColKey>) => {
  const { attributes, listeners, setNodeRef, transform, isDragging } = useSortable({
    id: dragId,
    animateLayoutChanges: () => false,
  });

  return renderListRow({
    ...props,
    dragHandleProps: { attributes, listeners },
    rowRef: setNodeRef,
    rowStyle: {
      transform: CSS.Translate.toString(transform),
      transition: undefined,
      opacity: isDragging ? 0.5 : 1,
      position: "relative",
      zIndex: isDragging ? 1 : 0,
    },
  });
};

const cellClassList = "text-left";
const rowClassList = "border-b border-border-5";
const rowHoverOverlayClassList =
  "group-hover:bg-[linear-gradient(var(--color-surface-5),var(--color-surface-5))] dark:group-hover:bg-[linear-gradient(var(--color-core-primary-5),var(--color-core-primary-5))]";
const rowDividerExtensionClassList = `pointer-events-none absolute top-0 left-full h-full w-[100vw] border-b border-border-5 bg-transparent ${rowHoverOverlayClassList}`;
const thClassList = cellClassList + " py-3 text-emphasis-300 text-text-primary";
const baseStickyClassList = "tablet:sticky z-1";
const tdClassList = "text-left text-300";
const tdPaddingClassList = "px-2 py-3";
const stickyShadowMaskColors: Record<string, string> = {
  "bg-surface-base": "var(--color-surface-base)",
  "bg-surface-elevated-base": "var(--color-surface-elevated-base)",
  "bg-surface-5": "var(--color-surface-5)",
};
// use before element as an opaque mask and after element as the shadow so
// horizontally scrolled content cannot bleed through at the sticky edge
// (both hidden on phone since column isn't sticky)
const columnShadowBaseClassList =
  "before:content-[''] before:absolute before:top-0 before:right-[-6px] before:bottom-[-1px] before:w-[9px] before:bg-[var(--list-sticky-shadow-mask-bg)] before:opacity-0 before:transition-opacity before:duration-500 group-hover:before:bg-[linear-gradient(var(--color-surface-5),var(--color-surface-5))] dark:group-hover:before:bg-[linear-gradient(var(--color-core-primary-5),var(--color-core-primary-5))] after:content-[''] after:absolute after:top-0 after:right-[-6px] after:bottom-[-1px] after:w-[9px] after:bg-[linear-gradient(90deg,rgba(0,0,0,0.06)0%,rgba(0,0,0,0)100%)] after:opacity-0 after:transition-opacity after:duration-500 phone:before:content-none phone:after:content-none";
const columnShadowVisibleClassList = "before:opacity-100 after:opacity-100";

const List = <ListItem, ItemKeyValueType, ColKey extends string = keyof ListItem & string>({
  getChildRows,
  activeCols,
  colTitles,
  colConfig,
  filters,
  filterItem,
  onServerFilter,
  filterSize = sizes.compact,
  headerControls,
  trailingFilterControls,
  initialSelectedItems = [],
  customSetSelectedItems,
  customSelectedItems,
  items,
  itemKey,
  itemSelectable = false,
  rowSelectionLabel,
  isRowPartiallySelected,
  selectionType = "checkbox",
  disabled = false,
  actions = [],
  actionPlaceholder,
  noDataElement,
  emptyStateRow,
  initialActiveFilters,
  hideTotal = false,
  renderActionBar,
  containerClassName = "",
  tableClassName,
  showRowDivider,
  filtersClassName,
  paddingLeft,
  paddingRight,
  overflowContainer = true,
  stickyChromePaddingLeft,
  stickyChromeClassName,
  stickyBgColor = "bg-surface-base",
  total,
  totalUnfiltered,
  totalDisabled = 0,
  itemName = { singular: "item", plural: "items" },
  itemRef,
  hasActiveFilters = false,
  onFilterChange,
  onSelectionModeChange,
  customSelectionMode,
  onLoadMore,
  hasMore = false,
  isLoadingMore = false,
  isRowDisabled,
  isRowSelectable,
  columnsExemptFromDisabledStyling,
  sortableColumns,
  currentSort,
  onSort,
  onRowReorder,
  rowDragHandleColumn,
  stickyFirstColumn = true,
  scrollLeadingPadding = false,
  getDefaultSortDirection,
  footerContent,
  applyColumnWidthsToCells = false,
  scrollRef,
  preserveOffPageSelection = false,
  pageScopedSelection = false,
  columnHeaderAriaLabels,
  onRowClick,
}: ListProps<ListItem, ItemKeyValueType, ColKey>) => {
  const containsOverflow = overflowContainer === true;
  const { refs, stickyState } = useStickyState();
  const loadMoreTriggerRef = useRef<HTMLDivElement>(null);
  const internalScrollRef = useRef<HTMLDivElement>(null);
  const tableRef = useRef<HTMLTableElement>(null);
  const lastClickedIndexRef = useRef<number | null>(null);

  const radioGroupName = useId();
  const [selectedItems, setSelectedItems] = useState<ItemKeyValueType[]>(initialSelectedItems);
  const [filteredItems, setFilteredItems] = useState<ListItem[]>(items);
  const [selectionMode, setSelectionMode] = useState<SelectionMode>("none");
  const [hoveredHeader, setHoveredHeader] = useState<ColKey | null>(null);
  const [hasHorizontalOverflow, setHasHorizontalOverflow] = useState(false);
  const isServerSideFiltering = useMemo(() => onServerFilter !== undefined, [onServerFilter]);
  const prevCustomSelectedLengthRef = useRef<number | undefined>(undefined);
  const currentSelectionMode = customSelectionMode ?? selectionMode;
  const currentSelectedItems = customSelectedItems ?? selectedItems;
  const rowDragEnabled = !!onRowReorder && filteredItems.length > 1;
  const activeColsKey = useMemo(() => activeCols.join("|"), [activeCols]);
  const sensors = useSensors(
    useSensor(PointerSensor, {
      activationConstraint: { distance: 8 },
    }),
    useSensor(KeyboardSensor, {
      coordinateGetter: sortableKeyboardCoordinates,
    }),
  );

  // Prefers `isRowSelectable`; falls back to `!isRowDisabled(item)` for back-compat.
  const getSelectableItems = useCallback(
    (itemList: ListItem[]) => {
      if (isRowSelectable) return itemList.filter(isRowSelectable);
      if (!isRowDisabled) return itemList;
      return itemList.filter((item) => !isRowDisabled(item));
    },
    [isRowDisabled, isRowSelectable],
  );

  // Calculate total selectable count (total - disabled)
  const totalSelectable = useMemo(() => {
    if (total === undefined) return undefined;
    return total - totalDisabled;
  }, [total, totalDisabled]);

  const clearSelection = useCallback(() => {
    customSetSelectedItems ? customSetSelectedItems([]) : setSelectedItems([]);
    setSelectionMode("none");
    onSelectionModeChange?.("none");
  }, [customSetSelectedItems, onSelectionModeChange]);

  const handleSelectAll = (checked: boolean) => {
    // Paginated lists pass only the current page as `items`, so the header
    // checkbox can only see this page. When the parent manages selection
    // across pages (preserveOffPageSelection), replacing the selection with
    // just this page would silently drop off-page selections. Instead toggle
    // only this page's keys into / out of the existing selection.
    if (preserveOffPageSelection) {
      const pageKeys = getSelectableItems(filteredItems).map((item) => item[itemKey] as ItemKeyValueType);
      const next = checked
        ? Array.from(new Set([...currentSelectedItems, ...pageKeys]))
        : currentSelectedItems.filter((key) => !pageKeys.includes(key));
      customSetSelectedItems ? customSetSelectedItems(next) : setSelectedItems(next);
      const newMode = next.length === 0 ? "none" : "subset";
      setSelectionMode(newMode);
      onSelectionModeChange?.(newMode);
      return;
    }
    if (checked) {
      // Select only filtered items (respects both client-side and server-side filters)
      const selectableItems = getSelectableItems(filteredItems);
      const selection = selectableItems.map((item) => item[itemKey] as ItemKeyValueType);
      if (selection.length === 0) {
        clearSelection();
        return;
      }
      customSetSelectedItems ? customSetSelectedItems(selection) : setSelectedItems(selection);
      // If we're selecting filtered items, it's a subset (unless all items match the filter)
      const allItemsMatchFilter = filteredItems.length === items.length;
      const newMode = pageScopedSelection || hasActiveFilters || !allItemsMatchFilter ? "subset" : "all";
      setSelectionMode(newMode);
      onSelectionModeChange?.(newMode);
    } else {
      clearSelection();
    }
  };

  // Clear selection anchor when bulk selection changes (Select All or Clear Selection)
  useEffect(() => {
    if (currentSelectionMode === "all" || currentSelectionMode === "none") {
      lastClickedIndexRef.current = null;
    }
  }, [currentSelectionMode]);

  // Reset selectionMode when customSelectedItems is externally changed from non-empty to empty
  // This handles "Select none" from external controls like ModalSelectAllFooter
  useEffect(() => {
    const prevLength = prevCustomSelectedLengthRef.current;
    const currentLength = customSelectedItems?.length;

    // Only reset when selection changed from non-empty to empty
    if (prevLength !== undefined && prevLength > 0 && currentLength === 0 && currentSelectionMode !== "none") {
      setSelectionMode("none");
      onSelectionModeChange?.("none");
    }

    // Update ref for next render
    prevCustomSelectedLengthRef.current = currentLength;
  }, [customSelectedItems?.length, currentSelectionMode, onSelectionModeChange]);

  const selectRange = (anchorIndex: number, targetIndex: number, currentSelected: ItemKeyValueType[]) => {
    const start = Math.min(anchorIndex, targetIndex);
    const end = Math.max(anchorIndex, targetIndex);
    const rangeItems = filteredItems.slice(start, end + 1);
    const selectableRangeItems = getSelectableItems(rangeItems);
    const rangeKeys = selectableRangeItems.map((item) => item[itemKey] as ItemKeyValueType);

    const selectedSet = new Set(currentSelected);
    rangeKeys.forEach((key) => selectedSet.add(key));
    return Array.from(selectedSet);
  };

  const toggleSingleItem = (itemKeyValue: ItemKeyValueType, checked: boolean, currentSelected: ItemKeyValueType[]) => {
    if (checked && !currentSelected.includes(itemKeyValue)) {
      return [...currentSelected, itemKeyValue];
    } else if (!checked) {
      return currentSelected.filter((key) => key !== itemKeyValue);
    }
    return currentSelected;
  };

  const handleSelectItem = (
    itemKeyValue: ItemKeyValueType,
    checked: boolean,
    index: number,
    event: ChangeEvent<HTMLInputElement>,
  ) => {
    const currentSelected =
      pageScopedSelection && currentSelectionMode === "all"
        ? getSelectableItems(filteredItems).map((item) => item[itemKey] as ItemKeyValueType)
        : currentSelectedItems;
    const isShiftClick = event.nativeEvent instanceof MouseEvent && event.nativeEvent.shiftKey;
    const canRangeSelect = isShiftClick && lastClickedIndexRef.current !== null && checked;

    let newSelectedItems: ItemKeyValueType[];

    if (selectionType === "radio") {
      // Radio mode: always single-select, no toggle-off.
      // `checked` is always true for radio onChange events — we ignore it intentionally.
      newSelectedItems = [itemKeyValue];
    } else if (canRangeSelect) {
      newSelectedItems = selectRange(lastClickedIndexRef.current!, index, currentSelected);
      lastClickedIndexRef.current = null;
    } else {
      newSelectedItems = toggleSingleItem(itemKeyValue, checked, currentSelected);
      lastClickedIndexRef.current = checked ? index : null;
    }

    if (customSetSelectedItems) {
      customSetSelectedItems(newSelectedItems);
    } else {
      setSelectedItems(newSelectedItems);
    }

    const selectableItems = getSelectableItems(items);
    const allItemsSelected = newSelectedItems.length === selectableItems.length && selectableItems.length > 0;
    const newMode =
      newSelectedItems.length === 0
        ? "none"
        : // Paginated lists pass one page as `items`, so "all" here only
          // means "all of this page". Promoting to "all" mode lets the
          // sync effect rewrite the controlled selection with just the
          // current-page keys, dropping off-page selections the parent
          // holds. Stay in "subset" so cross-page selections survive.
          pageScopedSelection || preserveOffPageSelection
          ? "subset"
          : allItemsSelected && !hasActiveFilters
            ? "all"
            : "subset";
    setSelectionMode(newMode);
    onSelectionModeChange?.(newMode);
  };

  const allSelected = useMemo(() => {
    // Check if all filtered items are selected (not all items)
    const selectableItems = getSelectableItems(filteredItems);
    const selectableCount = selectableItems.length;
    if (selectableCount === 0) return false;
    if (pageScopedSelection && currentSelectionMode === "all") {
      return selectableCount > 0;
    }

    const currentSelected = currentSelectedItems;
    // Use Set for O(1) lookups instead of O(n) array.includes()
    const selectedSet = new Set<ItemKeyValueType>(currentSelected);
    return selectableItems.every((item) => selectedSet.has(item[itemKey] as ItemKeyValueType));
  }, [currentSelectedItems, currentSelectionMode, filteredItems, getSelectableItems, itemKey, pageScopedSelection]);

  const visibleSelectedCount = useMemo(() => {
    const selectableItems = getSelectableItems(filteredItems);
    if (selectableItems.length === 0) return 0;

    const selectedSet = new Set<ItemKeyValueType>(currentSelectedItems);
    return selectableItems.filter((item) => selectedSet.has(item[itemKey] as ItemKeyValueType)).length;
  }, [currentSelectedItems, filteredItems, getSelectableItems, itemKey]);

  const handleServerFiltering = useCallback(
    (activeFilters: ActiveFilters) => {
      if (isServerSideFiltering) {
        onServerFilter!(activeFilters);
      }
      onFilterChange?.(activeFilters);
    },
    [isServerSideFiltering, onServerFilter, onFilterChange],
  );

  const handleClientFiltering = useCallback(
    (activeFilters: ActiveFilters) => {
      setFilteredItems(items.filter((item) => filterItem === undefined || filterItem(item, activeFilters)));
      onFilterChange?.(activeFilters);
    },
    [filterItem, items, onFilterChange],
  );

  // Determine if Filters component will render (and handle filtering)
  const shouldRenderFilters = !!(filters?.length || headerControls);

  // Update filteredItems when items change
  useEffect(() => {
    if (isServerSideFiltering) {
      // Server-side filtering: items are already filtered by server
      // eslint-disable-next-line react-hooks/set-state-in-effect -- refresh filteredItems when parent items prop changes
      setFilteredItems(items);
    } else if (!shouldRenderFilters && filterItem) {
      // Client-side filtering without Filters component: apply filterItem directly
      setFilteredItems(
        items.filter((item) =>
          filterItem(item, { buttonFilters: [], dropdownFilters: {}, numericFilters: {}, textareaListFilters: {} }),
        ),
      );
    } else if (!shouldRenderFilters) {
      // No filtering at all: use items directly
      setFilteredItems(items);
    }
    // When shouldRenderFilters is true, Filters component handles filtering via onFilter callback
  }, [items, isServerSideFiltering, shouldRenderFilters, filterItem]);

  // Clear selection anchor when filtered items change to prevent invalid range selection
  useEffect(() => {
    lastClickedIndexRef.current = null;
  }, [filteredItems]);

  // Sync selected items when items list changes
  useEffect(() => {
    const selectableItems = getSelectableItems(items);
    const currentItemKeys = new Set(items.map((item) => item[itemKey] as ItemKeyValueType));
    const currentSelected = currentSelectedItems;

    // In "all" mode, ensure all selectable current items are selected (handles Load More).
    // Skipped under preserveOffPageSelection: there `items` is only the current
    // page, so rewriting the selection to the page's keys would drop the
    // parent's off-page selections. Those consumers never enter "all" mode via
    // the row/header paths, but guard here too in case mode is driven externally.
    if (currentSelectionMode === "all" && !preserveOffPageSelection) {
      const allSelectableItemKeys = selectableItems.map((item) => item[itemKey] as ItemKeyValueType);
      const currentSelectedSet = new Set(currentSelected);
      const needsUpdate = allSelectableItemKeys.some((key) => !currentSelectedSet.has(key));

      if (needsUpdate) {
        if (customSetSelectedItems) {
          customSetSelectedItems(allSelectableItemKeys);
        } else {
          // eslint-disable-next-line react-hooks/set-state-in-effect -- ensure newly loaded items join existing "select all" selection
          setSelectedItems(allSelectableItemKeys);
        }
      }
      return;
    }

    // When preserveOffPageSelection is enabled, skip cleanup so the parent
    // can manage selections across pages.
    if (preserveOffPageSelection) {
      return;
    }

    if (customSetSelectedItems && customSelectedItems) {
      const newSelectedItems = customSelectedItems.filter((selectedKey) => currentItemKeys.has(selectedKey));
      if (newSelectedItems.length !== customSelectedItems.length) {
        customSetSelectedItems(newSelectedItems);
        const newMode = newSelectedItems.length === 0 ? "none" : "subset";
        setSelectionMode(newMode);
        onSelectionModeChange?.(newMode);
      }
    } else {
      const newSelectedItems = selectedItems.filter((selectedKey) => currentItemKeys.has(selectedKey));
      if (newSelectedItems.length !== selectedItems.length) {
        setSelectedItems(newSelectedItems);
        const newMode = newSelectedItems.length === 0 ? "none" : "subset";
        setSelectionMode(newMode);
        onSelectionModeChange?.(newMode);
      }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [
    items,
    itemKey,
    customSetSelectedItems,
    onSelectionModeChange,
    isRowDisabled,
    currentSelectedItems,
    currentSelectionMode,
  ]);

  // Infinite scroll: trigger loadMore when scroll reaches near bottom
  useEffect(() => {
    if (!onLoadMore || !hasMore || isLoadingMore) return;

    const trigger = loadMoreTriggerRef.current;
    if (!trigger) return;

    const observer = new IntersectionObserver(
      (entries) => {
        const [entry] = entries;
        if (entry.isIntersecting && hasMore && !isLoadingMore) {
          onLoadMore();
        }
      },
      {
        rootMargin: "200px", // Start loading 200px before reaching the bottom
        threshold: 0,
      },
    );

    observer.observe(trigger);

    return () => {
      observer.disconnect();
    };
  }, [onLoadMore, hasMore, isLoadingMore]);

  const paddingCssVariables = useMemo(() => {
    const style: Record<string, string> = {};
    Object.entries(breakpoints).forEach(([, breakpoint]) => {
      style[`--list-padding-${breakpoint}`] = paddingLeft?.[breakpoint] || "0px";
      style[`--list-padding-right-${breakpoint}`] = paddingRight?.[breakpoint] || "0px";
    });
    style["--list-sticky-shadow-mask-bg"] = stickyShadowMaskColors[stickyBgColor] ?? "var(--color-surface-base)";
    return style;
  }, [paddingLeft, paddingRight, stickyBgColor]);

  const resolvedStickyChromePaddingLeft = stickyChromePaddingLeft ?? paddingLeft;
  const stickyChromePaddingCssVariables = useMemo(() => {
    const style: Record<string, string> = {};
    Object.entries(breakpoints).forEach(([, breakpoint]) => {
      style[`--list-padding-${breakpoint}`] = resolvedStickyChromePaddingLeft?.[breakpoint] || "0px";
      style[`--list-padding-right-${breakpoint}`] = paddingRight?.[breakpoint] || "0px";
    });
    style["--list-sticky-shadow-mask-bg"] = stickyShadowMaskColors[stickyBgColor] ?? "var(--color-surface-base)";
    return style;
  }, [resolvedStickyChromePaddingLeft, paddingRight, stickyBgColor]);

  const paddingClasses = clsx(
    paddingLeft
      ? [
          "phone:pl-(--list-padding-phone)",
          "tablet:pl-(--list-padding-tablet)",
          "laptop:pl-(--list-padding-laptop)",
          "desktop:pl-(--list-padding-desktop)",
        ]
      : "",
  );

  const stickyChromePaddingClasses = clsx(
    resolvedStickyChromePaddingLeft
      ? [
          "phone:pl-(--list-padding-phone)",
          "tablet:pl-(--list-padding-tablet)",
          "laptop:pl-(--list-padding-laptop)",
          "desktop:pl-(--list-padding-desktop)",
        ]
      : "",
  );

  const rightPaddingClasses = clsx(
    (!containsOverflow || hasHorizontalOverflow) && paddingRight
      ? [
          "phone:pr-(--list-padding-right-phone)",
          "tablet:pr-(--list-padding-right-tablet)",
          "laptop:pr-(--list-padding-right-laptop)",
          "desktop:pr-(--list-padding-right-desktop)",
        ]
      : "",
  );

  /* eslint-disable react-hooks/immutability -- callback-ref combiner forwards node to caller's mutable ref (standard ref-forwarding pattern) */
  const setCombinedScrollRef = useCallback(
    (node: HTMLDivElement | null) => {
      internalScrollRef.current = node;

      if (!scrollRef) return;

      if (typeof scrollRef === "function") {
        scrollRef(node);
        return;
      }

      (scrollRef as MutableRefObject<HTMLDivElement | null>).current = node;
    },
    [scrollRef],
  );
  /* eslint-enable react-hooks/immutability */

  useEffect(() => {
    if (!containsOverflow) {
      // eslint-disable-next-line react-hooks/set-state-in-effect -- clear overflow flag when overflowContainer mode is disabled
      setHasHorizontalOverflow(false);
      return;
    }

    const scrollContainer = internalScrollRef.current;
    const table = tableRef.current;
    if (!scrollContainer || !table) return;

    const updateOverflowState = () => {
      const measuredTableWidth = getOverflowMeasurementWidth(table, paddingRight, hasHorizontalOverflow);
      setHasHorizontalOverflow(measuredTableWidth > scrollContainer.clientWidth + 1);
    };

    updateOverflowState();
    window.addEventListener("resize", updateOverflowState);

    const resizeObserver =
      typeof ResizeObserver !== "undefined" ? new ResizeObserver(() => updateOverflowState()) : undefined;
    resizeObserver?.observe(scrollContainer);
    resizeObserver?.observe(table);

    return () => {
      window.removeEventListener("resize", updateOverflowState);
      resizeObserver?.disconnect();
    };
  }, [
    activeColsKey,
    filteredItems.length,
    itemSelectable,
    actions.length,
    hasHorizontalOverflow,
    containsOverflow,
    paddingRight,
    tableClassName,
  ]);

  const firstStickyClasses = clsx(
    baseStickyClassList,
    scrollLeadingPadding
      ? "tablet:left-[calc(theme(spacing.2)-var(--list-padding-tablet))] laptop:left-[calc(theme(spacing.2)-var(--list-padding-laptop))] desktop:left-[calc(theme(spacing.2)-var(--list-padding-desktop))]"
      : "tablet:left-0",
    stickyBgColor,
    paddingClasses,
  );

  const secondStickyClasses = clsx(
    baseStickyClassList,
    stickyBgColor,
    scrollLeadingPadding
      ? "tablet:left-11"
      : "desktop:left-[calc(var(--list-padding-desktop)+theme(spacing.9))] laptop:left-[calc(var(--list-padding-laptop)+theme(spacing.9))] tablet:left-[calc(var(--list-padding-tablet)+theme(spacing.9))]",
  );

  const hasVisibleRows = filteredItems.length > 0;
  const shouldRenderNoDataElement = Boolean(noDataElement && !hasVisibleRows && !emptyStateRow);
  const shouldShowFilterItems =
    Boolean(filters?.length) && (items.length > 0 || !shouldRenderNoDataElement || hasActiveFilters);
  const visibleFilters = shouldShowFilterItems ? (filters ?? []) : [];

  const filtersElement =
    visibleFilters.length || headerControls ? (
      <Filters<ListItem>
        className={clsx("gap-4", filtersClassName ?? "py-6", stickyChromePaddingClasses)}
        filterItems={visibleFilters}
        filterSize={filterSize}
        items={items}
        onFilter={isServerSideFiltering ? handleServerFiltering : handleClientFiltering}
        isServerSide={isServerSideFiltering}
        headerControls={headerControls}
        trailingFilterControls={trailingFilterControls}
        initialActiveFilters={initialActiveFilters}
      />
    ) : null;

  const visibleItemKeys = useMemo(
    () => filteredItems.map((item) => item[itemKey] as ItemKeyValueType),
    [filteredItems, itemKey],
  );

  const handleRowDragEnd = useCallback(
    (event: DragEndEvent) => {
      if (!onRowReorder || !event.over || event.active.id === event.over.id) {
        return;
      }

      // Async handlers surface their own UI; catch here to avoid unhandled rejections.
      void Promise.resolve(
        onRowReorder(event.active.id as ItemKeyValueType, event.over.id as ItemKeyValueType, visibleItemKeys),
      ).catch((error) => {
        console.error("List row reorder failed:", error);
      });
    },
    [onRowReorder, visibleItemKeys],
  );

  const totalColumnCount = activeCols.length + (itemSelectable ? 1 : 0) + (actions.length > 0 ? 1 : 0);
  const shouldShowTotal = !hideTotal && total !== undefined && !shouldRenderNoDataElement;

  const renderRow = (item: ListItem, index: number) => {
    const showDivider = showRowDivider?.(item) ?? true;
    const rowKey = item[itemKey] as ItemKeyValueType;
    const sharedRowProps: StaticListRowProps<ListItem, ItemKeyValueType, ColKey> = {
      item,
      index,
      itemKey,
      itemSelectable,
      rowSelectionLabel,
      isRowPartiallySelected,
      selectionType,
      radioGroupName,
      pageScopedSelection,
      currentSelectionMode,
      currentSelectedItems,
      activeCols,
      actions,
      actionPlaceholder,
      rowDisabled: isRowDisabled?.(item) ?? false,
      rowSelectable: isRowSelectable ? isRowSelectable(item) : !(isRowDisabled?.(item) ?? false),
      columnsExemptFromDisabledStyling,
      colConfig,
      tdClassList,
      firstStickyClasses,
      secondStickyClasses,
      stickyFirstColumn,
      // The cell already supplies the gutter; do not add another 8px inside it.
      flushFirstColumn: stickyFirstColumn && scrollLeadingPadding && !!paddingLeft && !itemSelectable,
      columnShadowBaseClassList,
      columnShadowVisibleClassList,
      stickyStateHorizontalIsStuck: stickyState.horizontal.isStuck,
      applyColumnWidthsToCells,
      showDivider,
      extendRowDividerToContainerEdge: showDivider && containsOverflow && !hasHorizontalOverflow,
      rightPaddingClasses,
      paddingCssVariables,
      tdPaddingClassList,
      disabled,
      handleSelectItem,
      itemRef,
      onRowClick,
    };

    return (
      <Fragment key={rowKey as string | number}>
        {rowDragEnabled ? (
          <SortableListRow<ListItem, ItemKeyValueType, ColKey>
            dragId={rowKey as UniqueIdentifier}
            {...sharedRowProps}
            rowDragHandleColumn={rowDragHandleColumn}
          />
        ) : (
          <StaticListRow<ListItem, ItemKeyValueType, ColKey> {...sharedRowProps} />
        )}
        {getChildRows?.(item).map((childRow) => (
          <StaticListRow<ListItem, ItemKeyValueType, ColKey>
            {...sharedRowProps}
            key={childRow.key}
            childRow={childRow}
            itemRef={undefined}
            onRowClick={undefined}
            rowSelectable={false}
            rowDisabled={false}
          />
        ))}
      </Fragment>
    );
  };

  const listContent = (
    <>
      <div ref={refs.vertical.start} />
      <div className={clsx("sticky top-0 flex justify-between", scrollLeadingPadding && paddingClasses)}>
        {/* eslint-disable-next-line react-hooks/refs -- ref object from useStickyState is passed to <div ref>; React writes .current during commit, not read during render */}
        <div ref={refs.horizontal.start} className={scrollLeadingPadding ? "-translate-x-2" : undefined} />
        {/* eslint-disable-next-line react-hooks/refs -- ref object from useStickyState is passed to <div ref>; React writes .current during commit, not read during render */}
        <div ref={refs.horizontal.end} />
      </div>
      <table ref={tableRef} className={clsx("min-w-full table-fixed border-collapse", tableClassName ?? "mb-6")}>
        <thead data-testid="list-header">
          <tr
            className={clsx(
              "sticky top-0 z-2 border-b border-border-5 transition-shadow duration-500",
              stickyBgColor,
              stickyState.vertical.isStuck
                ? "shadow-[0_4px_6px_0_rgba(0,0,0,0.06)]"
                : "shadow-[0_4px_6px_0_rgba(0,0,0,0)]",
            )}
          >
            {itemSelectable ? (
              <th scope="col" className={clsx(thClassList, firstStickyClasses, "w-9")} style={paddingCssVariables}>
                {selectionType !== "radio" ? (
                  <div className="w-9 truncate overflow-hidden" data-testid="select-all-checkbox">
                    <Checkbox
                      ariaLabel={`Select all ${itemName.plural}`}
                      checked={allSelected}
                      partiallyChecked={visibleSelectedCount > 0 ? !allSelected : false}
                      onChange={(e) => handleSelectAll(e.target.checked)}
                    />
                  </div>
                ) : null}
              </th>
            ) : null}

            {activeCols.map((row, idx) => {
              const isSortable = sortableColumns?.has(row);
              const isCurrentSort = currentSort?.field === row;
              const sortDirection = isCurrentSort ? currentSort.direction : undefined;
              const isHovering = hoveredHeader === row;
              const columnWidthClass = colConfig[row]?.width;

              const handleHeaderClick = () => {
                if (!isSortable || !onSort) return;

                let newDirection: SortDirection;
                if (isCurrentSort) {
                  newDirection = sortDirection === SORT_ASC ? SORT_DESC : SORT_ASC;
                } else {
                  newDirection = getDefaultSortDirection?.(row) ?? SORT_ASC;
                }
                onSort(row, newDirection);
              };

              return (
                <th
                  scope="col"
                  className={clsx(
                    idx === 1 && stickyFirstColumn ? "pl-4 phone:pl-2" : "pl-2",
                    thClassList,
                    idx === 0 && stickyFirstColumn && (itemSelectable ? secondStickyClasses : firstStickyClasses),
                    idx === 0 && stickyFirstColumn && columnShadowBaseClassList,
                    idx === 0 && stickyFirstColumn && stickyState.horizontal.isStuck && columnShadowVisibleClassList,
                    idx === 0 && stickyFirstColumn && "border-r border-border-5 phone:border-r-0",
                    idx === activeCols.length - 1 && rightPaddingClasses,
                    applyColumnWidthsToCells && columnWidthClass,
                  )}
                  key={idx}
                  style={paddingCssVariables}
                  aria-label={columnHeaderAriaLabels?.[row]}
                  aria-sort={isCurrentSort ? (sortDirection === SORT_ASC ? "ascending" : "descending") : undefined}
                >
                  {isSortable ? (
                    <button
                      type="button"
                      className={clsx(
                        "inline-flex w-full cursor-pointer items-center truncate overflow-hidden text-left select-none",
                        colConfig[row]?.align === "right" && "justify-end",
                        applyColumnWidthsToCells ? "box-border" : columnWidthClass,
                      )}
                      onClick={handleHeaderClick}
                      onMouseEnter={() => setHoveredHeader(row)}
                      onMouseLeave={() => setHoveredHeader(null)}
                    >
                      {colTitles[row]}
                      <SortIndicator
                        direction={sortDirection}
                        defaultDirection={getDefaultSortDirection?.(row)}
                        isHovering={isHovering}
                      />
                    </button>
                  ) : (
                    <div
                      className={clsx(
                        "inline-flex w-full items-center truncate overflow-hidden",
                        colConfig[row]?.align === "right" && "justify-end",
                        applyColumnWidthsToCells ? "box-border" : columnWidthClass,
                      )}
                    >
                      {colTitles[row]}
                    </div>
                  )}
                </th>
              );
            })}
            {actions.length > 0 ? (
              <th scope="col" className={thClassList}>
                <div className="w-11 truncate overflow-hidden" />
              </th>
            ) : null}
          </tr>
        </thead>
        {rowDragEnabled ? (
          <SortableContext items={visibleItemKeys as UniqueIdentifier[]} strategy={verticalListSortingStrategy}>
            <tbody data-testid="list-body">
              {hasVisibleRows ? (
                filteredItems.map(renderRow)
              ) : emptyStateRow ? (
                <tr data-testid="list-empty-row">
                  <td colSpan={totalColumnCount}>{emptyStateRow}</td>
                </tr>
              ) : null}
            </tbody>
          </SortableContext>
        ) : (
          <tbody data-testid="list-body">
            {hasVisibleRows ? (
              filteredItems.map(renderRow)
            ) : emptyStateRow ? (
              <tr data-testid="list-empty-row">
                <td colSpan={totalColumnCount}>{emptyStateRow}</td>
              </tr>
            ) : null}
          </tbody>
        )}
      </table>
      {footerContent}
      {onLoadMore && hasMore ? (
        <div ref={loadMoreTriggerRef} className="flex justify-center py-6">
          {isLoadingMore ? <ProgressCircular indeterminate /> : null}
        </div>
      ) : null}
      {/* eslint-disable-next-line react-hooks/refs -- ref object from useStickyState is passed to <div ref>; React writes .current during commit, not read during render */}
      <div ref={refs.vertical.end} />
    </>
  );

  return (
    <>
      <div style={stickyChromePaddingCssVariables} className={clsx("sticky left-0 z-3", stickyChromeClassName)}>
        {filtersElement}
      </div>
      <div style={paddingCssVariables}>
        {shouldShowTotal ? (
          <div style={stickyChromePaddingCssVariables} className={clsx("sticky left-0 flex", stickyChromeClassName)}>
            <div
              className={clsx("sticky left-0 pb-4 text-emphasis-300 text-text-primary-70", stickyChromePaddingClasses)}
            >
              {formatListCountLabel(total, {
                unfilteredTotal: totalUnfiltered,
                hasActiveFilters,
                singular: itemName.singular,
                plural: itemName.plural,
              })}
            </div>
          </div>
        ) : null}
        <div
          className={clsx(
            "flex flex-col",
            containsOverflow ? "min-w-0" : "phone:min-w-0 tablet-only:min-w-0",
            containerClassName,
          )}
        >
          <div
            ref={setCombinedScrollRef}
            className={clsx({
              "max-w-full min-w-0": containsOverflow,
              "overflow-x-auto": containsOverflow && hasHorizontalOverflow,
              "overflow-x-hidden": containsOverflow && !hasHorizontalOverflow,
              "phone:max-w-full phone:min-w-0 phone:overflow-x-auto phone:overscroll-x-contain tablet-only:max-w-full tablet-only:min-w-0 tablet-only:overflow-x-auto tablet-only:overscroll-x-contain":
                overflowContainer === false,
            })}
          >
            {!shouldRenderNoDataElement ? (
              rowDragEnabled ? (
                <DndContext sensors={sensors} collisionDetection={closestCenter} onDragEnd={handleRowDragEnd}>
                  {listContent}
                </DndContext>
              ) : (
                listContent
              )
            ) : (
              noDataElement
            )}
          </div>
          {renderActionBar ? (
            // No sticky/width treatment here: action bars position themselves.
            <div className="w-full">
              {renderActionBar(currentSelectedItems, clearSelection, currentSelectionMode, totalSelectable)}
            </div>
          ) : null}
        </div>
      </div>
    </>
  );
};

export default List;
export type { SelectionMode };
