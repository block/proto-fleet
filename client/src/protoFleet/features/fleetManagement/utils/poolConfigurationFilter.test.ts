import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { getDefaultSortDirection, getSortField } from "../components/MinerList/sortConfig";
import { encodeActiveFiltersToURL, FILTER_URL_PARAM_KEYS, parseUrlToActiveFilters } from "./filterUrlParams";
import { encodeSortToURL, parseSortFromURL } from "./sortUrlParams";
import { inventorySort } from "@/protoFleet/api/fleetInventory";
import { SortConfigSchema, SortDirection, SortField } from "@/protoFleet/api/generated/common/v1/sort_pb";
import { InventorySort } from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";

describe("Pool Config fleet filters", () => {
  it("preserves multi-selection with other filters in URLs", () => {
    const filters = parseUrlToActiveFilters(new URLSearchParams("pool-config=b&pool-config=a&pool-config=b&model=S21"));
    expect(filters.dropdownFilters["pool-config"]).toEqual(["b", "a"]);
    const params = encodeActiveFiltersToURL(filters);
    expect(params.getAll("pool-config")).toEqual(["a", "b"]);
    expect(params.get("model")).toBe("S21");
    expect(FILTER_URL_PARAM_KEYS).toContain("pool-config");
  });
  it.each([SortDirection.ASC, SortDirection.DESC])("preserves sort direction %s and maps to inventory", (direction) => {
    const sort = create(SortConfigSchema, { field: SortField.POOL_CONFIGURATION, direction });
    const params = new URLSearchParams();
    encodeSortToURL(params, sort);
    expect(parseSortFromURL(params)).toEqual(sort);
    expect(inventorySort(sort)).toBe(InventorySort.POOL_CONFIGURATION);
    expect(getSortField("poolConfiguration")).toBe(SortField.POOL_CONFIGURATION);
    expect(getDefaultSortDirection("poolConfiguration")).toBe("asc");
  });
});
