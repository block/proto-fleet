import { type ComponentProps, Fragment, useCallback, useEffect, useState } from "react";
import { buildModuleActions, type ModuleActionType } from "./moduleActions";
import type { TankModuleState } from "./TankModuleGrid";
import ActionSheet from "@/shared/components/ActionSheet";
import Divider from "@/shared/components/Divider";
import ModuleStateTile from "@/shared/components/ModuleStateTile/ModuleStateTile";
import Popover, { PopoverProvider, popoverSizes, usePopover } from "@/shared/components/Popover";
import Row from "@/shared/components/Row";
import { positions } from "@/shared/constants";
import { useClickOutside } from "@/shared/hooks/useClickOutside";
import { useWindowDimensions } from "@/shared/hooks/useWindowDimensions";
import type { BoardTileState, FaultSeverity } from "@/shared/utils/ct1ModuleState";

interface ModuleTileProps {
  /** Composite health of the module this tile represents, including a detail-only powered-off state. */
  state: TankModuleState;
  label: string;
  /** Numbered, outlined card used in the tank detail drawing. */
  number: string;
  boards?: readonly BoardTileState[];
  severity?: FaultSeverity;
  onView?: () => void;
  /**
   * Fired with the chosen action when the caller wires an interactive tile.
   * When omitted the tile is a plain, non-interactive status bar.
   */
  onAction?: (type: ModuleActionType) => void;
}

const unknownBoards: BoardTileState[] = ["unknown", "unknown", "unknown"];

const ModuleActionMenu = ({
  tile,
  onAction,
}: {
  tile: ComponentProps<typeof ModuleStateTile>;
  onAction: (type: ModuleActionType) => void;
}) => {
  const { triggerRef, setPopoverRenderMode } = usePopover();
  const { isPhone } = useWindowDimensions();
  const [isOpen, setIsOpen] = useState(false);
  const popoverTestId = "module-actions-popover";

  // Portal-fixed keeps the menu above the tank card's overflow-hidden bounds.
  useEffect(() => {
    setPopoverRenderMode("portal-fixed");
  }, [setPopoverRenderMode]);

  const closeMenu = useCallback(() => setIsOpen(false), []);
  useClickOutside({
    ref: triggerRef,
    onClickOutside: closeMenu,
    ignoreSelectors: [".popover-content", `[data-testid="${popoverTestId}"]`],
    enabled: isOpen,
  });

  const actions = buildModuleActions((type) => {
    closeMenu();
    onAction(type);
  });

  return (
    <div className="relative h-full" ref={triggerRef}>
      <ModuleStateTile {...tile} menuOpen={isOpen} onClick={() => setIsOpen(!isOpen)} />
      {isOpen && isPhone ? (
        <ActionSheet
          items={actions}
          onClose={closeMenu}
          contentTestId={popoverTestId}
          testId={`${popoverTestId}-sheet`}
        />
      ) : null}
      {isOpen && !isPhone ? (
        <Popover
          className="!space-y-0 !rounded-2xl px-0 pt-2 pb-1"
          constrainHeightToViewport
          closeIgnoreSelectors={[`[data-testid="tank-module"]`]}
          closePopover={closeMenu}
          position={positions["bottom right"]}
          size={popoverSizes.small}
          offset={8}
          testId={popoverTestId}
        >
          {actions.map((action, index) => (
            <Fragment key={action.type}>
              <div className="px-4">
                <Row
                  className="text-emphasis-300"
                  prefixIcon={action.icon}
                  testId={action.testId}
                  onClick={action.onClick}
                  compact
                  divider={false}
                >
                  {action.label}
                </Row>
              </div>
              {action.showGroupDivider && index < actions.length - 1 ? <Divider dividerStyle="thick" /> : null}
            </Fragment>
          ))}
        </Popover>
      ) : null}
    </div>
  );
};

const ModuleTile = ({ label, state, number, severity, boards = unknownBoards, onAction, onView }: ModuleTileProps) => {
  const tile: ComponentProps<typeof ModuleStateTile> = {
    name: label,
    state: state === "isolated" ? "attention" : state,
    number,
    severity,
    boards,
  };
  if (onAction && !onView)
    return (
      <PopoverProvider>
        <ModuleActionMenu tile={tile} onAction={onAction} />
      </PopoverProvider>
    );
  return <ModuleStateTile {...tile} onClick={onView} viewAction={!!onView} />;
};

export default ModuleTile;
export type { ModuleTileProps };
