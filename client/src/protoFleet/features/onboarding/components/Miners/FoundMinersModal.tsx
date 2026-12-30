import { Dispatch, SetStateAction, useCallback, useMemo, useState } from "react";
import { fleetSourceLabel, foundSummary } from "./foundMinersLabels";
import { createFoundMinersModelFilter, filterFoundMinerByModel } from "./foundMinersModelFilter";
import type { DiscoveryDevice } from "./types";
import { DeviceClass } from "@/protoFleet/api/generated/common/v1/common_pb";
import { type FleetNodeItem } from "@/protoFleet/api/useFleetNodes";
import ListPagination from "@/protoFleet/components/ListPagination";
import { sizes, variants } from "@/shared/components/Button";
import List from "@/shared/components/List";
import Filters from "@/shared/components/List/Filters";
import { ActiveFilters } from "@/shared/components/List/Filters/types";
import Modal, { ModalSelectAllFooter } from "@/shared/components/Modal";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";
import { useWindowDimensions } from "@/shared/hooks/useWindowDimensions";
import { countLabel } from "@/shared/utils/countLabel";

type FoundMinerRow = DiscoveryDevice & { source: string; scanLabel?: string };

const PAGE_SIZE = 100;

const minerColTitles = {
  model: "Model",
  ipAddress: "IP address",
  source: "Source",
};
type FoundColumn = keyof typeof minerColTitles;
const activeCols: FoundColumn[] = ["model", "ipAddress", "source"];
const phoneCols: FoundColumn[] = ["model"];

const renderModel = (item: FoundMinerRow) => (
  <div className="wrap-anywhere">
    {item.deviceClass === DeviceClass.CONTAINER ? "Proto Container" : item.model}
    <div className="text-200 text-text-primary-70">{item.deviceIdentifier}</div>
    {item.scanLabel ? <div className="text-200">{item.scanLabel}</div> : null}
    {item.authenticationNeeded ? <div className="text-200">Authentication needed</div> : null}
  </div>
);

const renderAddresses = (item: FoundMinerRow) => {
  const addresses = new Set(
    [item.ipAddress, ...(item.endpoints ?? []).map((endpoint) => endpoint.host)].filter(Boolean),
  );
  return addresses.size
    ? [...addresses].map((address) => (
        <div className="wrap-anywhere" key={address}>
          {address}
        </div>
      ))
    : INACTIVE_PLACEHOLDER;
};

const renderSource = (item: FoundMinerRow) => (
  <div className="wrap-anywhere">
    {item.source}
    {item.lastSeen ? (
      <div className="text-200 text-text-primary-70">
        Last seen: <time dateTime={item.lastSeen.toISOString()}>{item.lastSeen.toLocaleString()}</time>
      </div>
    ) : null}
  </div>
);

const colConfig = {
  source: { width: "w-full pr-3", allowWrap: true, component: renderSource },
  model: { width: "w-full pr-10", allowWrap: true, component: renderModel },
  ipAddress: { width: "w-full pr-10", allowWrap: true, component: renderAddresses },
};

const phoneColConfig = {
  model: {
    width: "w-full",
    allowWrap: true,
    component: (item: FoundMinerRow) => (
      <>
        {renderModel(item)}
        <div data-testid="ipAddress">{renderAddresses(item)}</div>
        {renderSource(item)}
      </>
    ),
  },
};

type FoundMinersModalProps = {
  open?: boolean;
  miners: DiscoveryDevice[];
  selectable?: boolean;
  viewingStored?: boolean;
  deselectedMinerIds: ReadonlySet<string>;
  fleetNodes?: FleetNodeItem[];
  setDeselectedMiners: Dispatch<SetStateAction<string[]>>;
  onDismiss: () => void;
};

const FoundMinersModal = ({
  open,
  miners,
  selectable = true,
  viewingStored = false,
  deselectedMinerIds,
  fleetNodes,
  setDeselectedMiners,
  onDismiss,
}: FoundMinersModalProps) => {
  const { isPhone } = useWindowDimensions();
  const [page, setPage] = useState(0);
  const [activeFilters, setActiveFilters] = useState<ActiveFilters>({
    buttonFilters: [],
    dropdownFilters: {},
    numericFilters: {},
    textareaListFilters: {},
  });

  const selectedCount = useMemo(
    () => miners.reduce((count, miner) => count + Number(!deselectedMinerIds.has(miner.deviceIdentifier)), 0),
    [miners, deselectedMinerIds],
  );

  const updateSelection = useCallback(
    (ids: Set<string>, isSelected: (id: string) => boolean) => {
      setDeselectedMiners((previous) => {
        const next = new Set(previous);
        for (const id of ids) {
          if (isSelected(id)) next.delete(id);
          else next.add(id);
        }
        return [...next];
      });
    },
    [setDeselectedMiners],
  );

  const modelFilter = useMemo(() => createFoundMinersModelFilter(miners), [miners]);

  const filteredMiners = useMemo(() => {
    return miners.filter((miner) => filterFoundMinerByModel(miner, activeFilters));
  }, [miners, activeFilters]);

  const currentPage = Math.min(page, Math.max(0, Math.ceil(filteredMiners.length / PAGE_SIZE) - 1));
  const pageStart = currentPage * PAGE_SIZE;
  const hasRetained = miners.some((miner) => miner.retained);
  const pageMiners = useMemo(() => {
    const nodes = new Map(fleetNodes?.map((node) => [node.fleetNodeId, node.name]));
    return filteredMiners.slice(pageStart, pageStart + PAGE_SIZE).map((miner) => {
      const id = miner.fleetNodeId.toString();
      return {
        ...miner,
        source: !fleetNodes && id !== "0" ? "Fleet Node" : fleetSourceLabel(id, nodes.get(id)),
        scanLabel: hasRetained ? (miner.retained ? "Retained from an earlier scan" : "Seen this scan") : undefined,
      };
    });
  }, [filteredMiners, fleetNodes, pageStart, hasRetained]);
  const filteredIds = useMemo(() => new Set(filteredMiners.map((miner) => miner.deviceIdentifier)), [filteredMiners]);
  const deviceGroups = [
    { label: "Containers", items: pageMiners.filter((device) => device.deviceClass === DeviceClass.CONTAINER) },
    { label: "Miners", items: pageMiners.filter((device) => device.deviceClass !== DeviceClass.CONTAINER) },
  ];

  // Split the discovered total by entity so the modal header matches the inline
  // FoundMiners summary ("N containers and M miners found on your network").
  const summaryTitle = useMemo(() => {
    const containerCount = miners.reduce(
      (total, miner) => total + (miner.deviceClass === DeviceClass.CONTAINER ? 1 : 0),
      0,
    );
    return foundSummary(containerCount, miners.length - containerCount);
  }, [miners]);

  return (
    <Modal
      open={open}
      onDismiss={onDismiss}
      size="large"
      divider={false}
      title={viewingStored ? "Stored devices" : hasRetained ? "Discovery results" : summaryTitle}
      dialogLabel="Review devices"
      description={selectable ? "Selected devices will be added to your fleet." : undefined}
      className="flex !h-[calc(100dvh-(--spacing(32)))] max-h-[calc(100dvh-(--spacing(32)))] flex-col !overflow-hidden phone:!h-[calc(100dvh-theme(spacing.10))] phone:max-h-[calc(100dvh-theme(spacing.10))]"
      bodyClassName="flex min-h-0 flex-1 flex-col"
      buttons={[
        {
          text: "Done",
          variant: variants.primary,
        },
      ]}
    >
      <div className="flex h-full min-h-0 flex-col">
        <Filters
          filterItems={[modelFilter]}
          items={miners}
          onFilter={(filters) => {
            if (filters !== activeFilters) {
              setActiveFilters(filters);
              setPage(0);
            }
          }}
          filterSize={sizes.compact}
        />
        <div className="min-h-0 flex-1 overflow-y-auto">
          {deviceGroups.map(({ label, items: group }) => {
            if (!group.length) return null;
            const groupIds = new Set(group.map((device) => device.deviceIdentifier));
            return (
              <section key={label} aria-label={label}>
                <h3 className="px-3 py-2 text-emphasis-300">{label}</h3>
                <List<FoundMinerRow, string, FoundColumn>
                  activeCols={isPhone ? phoneCols : activeCols}
                  colTitles={isPhone ? { ...minerColTitles, model: "Device" } : minerColTitles}
                  colConfig={isPhone ? phoneColConfig : colConfig}
                  items={group}
                  itemKey="deviceIdentifier"
                  itemSelectable={selectable}
                  preserveOffPageSelection
                  customSelectedItems={group
                    .filter((miner) => !deselectedMinerIds.has(miner.deviceIdentifier))
                    .map((miner) => miner.deviceIdentifier)}
                  customSetSelectedItems={(selected) => {
                    const selectedIds = new Set(selected);
                    updateSelection(groupIds, (id) => selectedIds.has(id));
                  }}
                  containerClassName="min-h-0"
                  tableClassName="mb-0"
                  overflowContainer={true}
                  stickyBgColor="bg-surface-elevated-base"
                />
              </section>
            );
          })}
        </div>
        <ListPagination
          firstItemIndex={pageStart + 1}
          lastItemIndex={Math.min(pageStart + PAGE_SIZE, filteredMiners.length)}
          total={filteredMiners.length}
          itemName="devices"
          hasPreviousPage={currentPage > 0}
          hasNextPage={pageStart + PAGE_SIZE < filteredMiners.length}
          onPrevious={() => setPage(currentPage - 1)}
          onNext={() => setPage(currentPage + 1)}
          className="py-3"
        />
        {selectable ? (
          <ModalSelectAllFooter
            label={`${countLabel(selectedCount, "device")} selected`}
            onSelectAll={() => updateSelection(filteredIds, () => true)}
            onSelectNone={() => updateSelection(filteredIds, () => false)}
          />
        ) : null}
      </div>
    </Modal>
  );
};

export default FoundMinersModal;
