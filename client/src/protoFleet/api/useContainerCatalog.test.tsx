import { renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { ContainerSchema } from "./generated/containers/v1/containers_pb";
import { useContainerCatalog } from "./useContainerCatalog";
import { useFleetStore } from "@/protoFleet/store/useFleetStore";

const { permissions, useContainers } = vi.hoisted(() => ({
  permissions: new Set<string>(),
  useContainers: vi.fn(),
}));
vi.mock("./useContainers", () => ({ useContainers }));
vi.mock("@/protoFleet/store", () => ({ useHasPermission: (key: string) => permissions.has(key) }));

const READ_PERMISSIONS = ["site:read", "fleet:read", "miner:read"];
const north = create(ContainerSchema, { deviceIdentifier: "ct-north" });
const response = { containers: [north], error: undefined, loading: false };
const loading = { containers: [], error: undefined, loading: true };
const failure = { containers: [], error: "unavailable", loading: false };
const disabled = { containers: [], error: undefined, loading: false };

beforeEach(() => {
  permissions.clear();
  READ_PERMISSIONS.forEach((permission) => permissions.add(permission));
  useFleetStore.getState().auth.setPermissions([], {});
  useContainers.mockReset().mockReturnValue(response);
});

describe("useContainerCatalog", () => {
  it("keeps the last catalog that loaded through a refresh failure", () => {
    useContainers.mockReturnValue(loading);
    const { result, rerender } = renderHook(() => useContainerCatalog());
    expect(result.current).toMatchObject({ containers: undefined, complete: false, loading: true, failed: false });

    useContainers.mockReturnValue(response);
    rerender();
    const catalog = result.current;
    expect(catalog).toMatchObject({ containers: [north], complete: true, loading: false, failed: false });
    expect([...catalog.identifiers]).toEqual(["ct-north"]);

    useContainers.mockReturnValue(failure);
    rerender();
    expect(result.current).toBe(catalog);
  });

  it("reports a first load that fails", () => {
    useContainers.mockReturnValue(failure);
    const { result } = renderHook(() => useContainerCatalog());
    expect(result.current).toMatchObject({ containers: undefined, complete: false, loading: false, failed: true });
  });

  it("does not load while it is disabled", () => {
    useContainers.mockReturnValue(disabled);
    const { result } = renderHook(() => useContainerCatalog(false));
    expect(useContainers).toHaveBeenLastCalledWith([], false, false);
    expect(result.current).toMatchObject({ containers: undefined, loading: false, failed: false });
  });

  it("stops after one catalog loads, and starts again to poll", () => {
    useContainers.mockImplementation((_sites, _unassigned, active) => (active ? failure : disabled));
    const { result, rerender } = renderHook(({ poll }) => useContainerCatalog(true, poll), {
      initialProps: { poll: false },
    });
    // A failed load is not a catalog, so the requests continue.
    expect(useContainers).toHaveBeenLastCalledWith([], false, true);

    useContainers.mockImplementation((_sites, _unassigned, active) => (active ? response : disabled));
    rerender({ poll: false });
    expect(useContainers).toHaveBeenLastCalledWith([], false, false);
    expect(result.current).toMatchObject({ containers: [north], loading: false, failed: false });

    rerender({ poll: true });
    expect(useContainers).toHaveBeenLastCalledWith([], false, true);
  });

  it.each(READ_PERMISSIONS)("is empty and does not load without %s", (permission) => {
    permissions.delete(permission);
    const { result } = renderHook(() => useContainerCatalog());
    expect(useContainers).toHaveBeenLastCalledWith([], false, false);
    expect(result.current).toMatchObject({
      canRead: false,
      containers: [],
      complete: false,
      loading: false,
      failed: false,
    });
  });

  it.each(READ_PERMISSIONS)("is not complete for a caller who lacks %s at one site", (permission) => {
    const atSite = READ_PERMISSIONS.filter((key) => key !== permission);
    useFleetStore.getState().auth.setPermissions([], { 7: { permissions: atSite } });
    const { result } = renderHook(() => useContainerCatalog());
    expect(result.current).toMatchObject({ canRead: true, containers: [north], complete: false });
  });
});
