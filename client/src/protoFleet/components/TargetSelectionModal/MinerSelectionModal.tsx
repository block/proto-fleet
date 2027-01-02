import { useCallback, useRef, useState } from "react";

import type { MinerListFilter } from "@/protoFleet/api/generated/fleetmanagement/v1/fleetmanagement_pb";
import MinerSelectionList, {
  type FilterConfig,
  type MinerSelectionListHandle,
} from "@/protoFleet/components/MinerSelectionList";
import type { SiteFilterFields } from "@/protoFleet/routing/siteFilter";
import Modal from "@/shared/components/Modal";

export interface MinerSelectionValue {
  selectedMinerIds: string[];
  // Every miner that the list has shown. A selected id that is not among them
  // can be cleared, but nothing confirms that it is a miner.
  listedMinerIds?: string[];
  allSelected: boolean;
  totalMiners: number | undefined;
  filter?: MinerListFilter;
}

export interface MinerSelectionModalProps {
  open: boolean;
  allMinersSelected?: boolean;
  selectedMinerIds: string[];
  // Soft default from the topbar SitePicker; forwarded to MinerSelectionList.
  scope?: SiteFilterFields;
  // Forwarded to MinerSelectionList to hide facets whose list RPCs the caller
  // can't call (e.g. rack/group filters need rack:read).
  filterConfig?: FilterConfig;
  initialFilter?: MinerListFilter;
  onDismiss: () => void;
  onSave: (selection: MinerSelectionValue) => void;
}

const MinerSelectionModal = ({
  open,
  allMinersSelected = false,
  selectedMinerIds,
  scope,
  filterConfig,
  initialFilter,
  onDismiss,
  onSave,
}: MinerSelectionModalProps) => {
  const selectionRef = useRef<MinerSelectionListHandle>(null);
  const [draftSelection, setDraftSelection] = useState<MinerSelectionValue>({
    selectedMinerIds,
    allSelected: allMinersSelected,
    totalMiners: undefined,
  });

  // MinerSelectionList notifies from an effect keyed on this callback, so it
  // must keep its identity across renders or every notification re-renders
  // the modal, hands the list a new callback, and re-fires the effect.
  const handleSelectionChange = useCallback(
    ({
      selectedItems,
      allSelected,
      totalMiners,
    }: {
      selectedItems: string[];
      allSelected: boolean;
      totalMiners?: number;
    }) =>
      setDraftSelection((prev) =>
        prev.allSelected === allSelected &&
        prev.totalMiners === totalMiners &&
        prev.selectedMinerIds.length === selectedItems.length &&
        prev.selectedMinerIds.every((id, i) => id === selectedItems[i])
          ? prev
          : { selectedMinerIds: selectedItems, allSelected, totalMiners },
      ),
    [],
  );

  if (!open) {
    return null;
  }

  const getSelectionValue = (): MinerSelectionValue => {
    const selection = selectionRef.current?.getSelection();
    if (!selection) {
      return draftSelection;
    }

    return {
      selectedMinerIds: selection.selectedItems,
      listedMinerIds: selection.listedItems,
      allSelected: selection.allSelected,
      totalMiners: selection.totalMiners,
      filter: selection.filter,
    };
  };

  return (
    <Modal
      open={open}
      onDismiss={onDismiss}
      title="Select miners"
      size="large"
      className="flex !h-[calc(100dvh-(--spacing(32)))] max-h-[calc(100dvh-(--spacing(32)))] flex-col !overflow-hidden"
      bodyClassName="flex flex-1 min-h-0 flex-col"
      divider={false}
      buttons={[
        {
          text: "Done",
          variant: "primary",
          onClick: () => onSave(getSelectionValue()),
          dismissModalOnClick: false,
        },
      ]}
    >
      <div className="flex h-full min-h-0 flex-col gap-4">
        <MinerSelectionList
          ref={selectionRef}
          key={`${allMinersSelected ? "all" : "subset"}:${selectedMinerIds.join(",")}`}
          initialAllSelected={allMinersSelected}
          initialSelectedItems={selectedMinerIds}
          initialFilter={initialFilter}
          disableFilteredSelectAll
          scope={scope}
          filterConfig={filterConfig}
          onSelectionChange={handleSelectionChange}
        />
      </div>
    </Modal>
  );
};

export default MinerSelectionModal;
