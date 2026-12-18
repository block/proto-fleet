import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { type SortConfig, SortDirection, SortField } from "./generated/common/v1/sort_pb";
import {
  EntityKind,
  type EntityRef,
  InventorySort,
  InventoryView,
  ListInventoryRequestSchema,
} from "./generated/fleetinventory/v1/fleetinventory_pb";
import {
  type MinerListFilter,
  MinerListFilterSchema,
  NumericField,
  PairingStatus,
} from "./generated/fleetmanagement/v1/fleetmanagement_pb";
import { FLEET_VISIBLE_PAIRING_STATUSES } from "@/protoFleet/api/fleetVisiblePairingFilter";

export function inventorySort(sort?: SortConfig): InventorySort {
  const fields: Partial<Record<SortField, InventorySort>> = {
    [SortField.NAME]: InventorySort.NAME,
    [SortField.POOL_CONFIGURATION]: InventorySort.POOL_CONFIGURATION,
    [SortField.HASHRATE]: InventorySort.HASHRATE,
    [SortField.POWER]: InventorySort.POWER,
    [SortField.TEMPERATURE]: InventorySort.TEMPERATURE,
    [SortField.EFFICIENCY]: InventorySort.EFFICIENCY,
    [SortField.DEVICE_COUNT]: InventorySort.ASSET_COUNT,
    [SortField.ISSUE_COUNT]: InventorySort.ISSUE_COUNT,
    [SortField.MODEL]: InventorySort.MODEL,
    [SortField.FIRMWARE]: InventorySort.FIRMWARE,
    [SortField.IP_ADDRESS]: InventorySort.IP_ADDRESS,
    [SortField.MAC_ADDRESS]: InventorySort.MAC_ADDRESS,
    [SortField.WORKER_NAME]: InventorySort.WORKER_NAME,
    [SortField.LOCATION]: InventorySort.ZONE,
  };
  return fields[sort?.field ?? SortField.NAME] ?? InventorySort.NAME;
}

const hasCombinedPlacement = (ancestors: EntityRef[]) =>
  ancestors.some(({ kind }) => kind === EntityKind.CONTAINER || kind === EntityKind.TANK);

// Conventional placement keeps the same semantics as CSV, counts, and
// commands. Mixed CT1 scopes need typed OR groups to include modules.
function nativeFilter(original: MinerListFilter, combinedPlacement: boolean): MinerListFilter {
  return combinedPlacement
    ? create(MinerListFilterSchema, {
        ...original,
        buildingIds: [],
        rackIds: [],
        includeNoBuilding: false,
        includeNoRack: false,
      })
    : original;
}

// Fields that only miners have. Keep this list in step with hasMinerOnlyFacet
// in server/internal/domain/fleetinventory/special_filters.go.
const hasMinerOnlyField = (f: MinerListFilter) =>
  Boolean(
    f.models.length ||
    f.firmwareVersions.length ||
    f.groupIds.length ||
    f.buildingIds.length ||
    f.rackIds.length ||
    f.includeNoBuilding ||
    f.includeNoRack ||
    f.zoneKeys.length ||
    f.zones.length ||
    f.ipCidrs.length ||
    f.ipRanges.length ||
    f.errorComponentTypes.length ||
    f.numericRanges.some((range) => range.field === NumericField.VOLTAGE_V || range.field === NumericField.CURRENT_A),
  );

// The server ignores a pairing filter that includes every visible pairing
// status (coversVisiblePairing), because every listed miner has one of them.
const narrowsPairing = (pairingStatuses: PairingStatus[]) => {
  const statuses = new Set<PairingStatus>(pairingStatuses.filter((status) => status !== PairingStatus.UNSPECIFIED));
  return statuses.size > 0 && !FLEET_VISIBLE_PAIRING_STATUSES.every((status) => statuses.has(status));
};

// Native miner statuses include authentication/error semantics that do not
// correspond one-to-one to module states. Keep them in the native filter;
// the server matches modules on their state when no miner-only field is set.
const needsNativeFilter = (f: MinerListFilter) =>
  hasMinerOnlyField(f) || f.pairingStatuses.length > 0 || f.deviceStatus.length > 0;

/** Reports whether the mining-asset request for this filter returns miners only. */
export function miningFilterExcludesModules(filter?: MinerListFilter, ancestors: EntityRef[] = []): boolean {
  const f = nativeFilter(filter ?? create(MinerListFilterSchema), hasCombinedPlacement(ancestors));
  if (!needsNativeFilter(f)) return false;
  return f.deviceStatus.length === 0 || hasMinerOnlyField(f) || narrowsPairing(f.pairingStatuses);
}

export function miningInventoryRequest(
  filter?: MinerListFilter,
  sort?: SortConfig,
  ancestors: EntityRef[] = [],
): MessageInitShape<typeof ListInventoryRequestSchema> {
  const original = filter ?? create(MinerListFilterSchema);
  const combinedPlacement = hasCombinedPlacement(ancestors);
  const f = nativeFilter(original, combinedPlacement);
  const specific = needsNativeFilter(f);
  const base = {
    view: InventoryView.MINING_ASSETS,
    ancestors: [
      ...(combinedPlacement ? original.buildingIds.map((id) => ({ kind: EntityKind.BUILDING, id })) : []),
      ...(combinedPlacement ? original.rackIds.map((id) => ({ kind: EntityKind.RACK, id })) : []),
      ...ancestors,
    ],
    includeNoFacility: combinedPlacement && original.includeNoBuilding,
    includeNoGroup: combinedPlacement && original.includeNoRack,
    sort: inventorySort(sort),
    descending: sort?.direction === SortDirection.DESC,
  };
  if (specific)
    return {
      ...base,
      minerFilter: {
        ...f,
        pairingStatuses: f.pairingStatuses.length ? f.pairingStatuses : FLEET_VISIBLE_PAIRING_STATUSES,
      },
    };
  return {
    ...base,
    siteIds: f.siteIds,
    includeUnassigned: f.includeUnassigned,
    searchQuery: f.searchQuery,
    telemetryRanges: f.numericRanges.map((range) => ({
      field: Number(range.field),
      min: range.min,
      max: range.max,
      minInclusive: range.minInclusive,
      maxInclusive: range.maxInclusive,
    })),
  };
}
