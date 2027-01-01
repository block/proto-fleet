import { renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { ContainerSchema } from "./generated/containers/v1/containers_pb";
import { useContainerCatalog } from "./useContainerCatalog";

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

beforeEach(() => {
  permissions.clear();
  READ_PERMISSIONS.forEach((permission) => permissions.add(permission));
  useContainers.mockReset().mockReturnValue(response);
});

describe("useContainerCatalog", () => {
  it("keeps the last catalog that loaded through a refresh failure", () => {
    useContainers.mockReturnValue(loading);
    const { result, rerender } = renderHook(() => useContainerCatalog());
    expect(result.current).toMatchObject({ containers: undefined, loading: true, failed: false });

    useContainers.mockReturnValue(response);
    rerender();
    const catalog = result.current;
    expect(catalog).toMatchObject({ containers: [north], loading: false, failed: false });
    expect([...catalog.identifiers]).toEqual(["ct-north"]);

    useContainers.mockReturnValue(failure);
    rerender();
    expect(result.current).toBe(catalog);
  });

  it("reports a first load that fails", () => {
    useContainers.mockReturnValue(failure);
    const { result } = renderHook(() => useContainerCatalog());
    expect(result.current).toMatchObject({ containers: undefined, loading: false, failed: true });
  });

  it("does not load while it is disabled", () => {
    useContainers.mockReturnValue({ containers: [], error: undefined, loading: false });
    const { result } = renderHook(() => useContainerCatalog(false));
    expect(useContainers).toHaveBeenLastCalledWith([], false, false);
    expect(result.current).toMatchObject({ containers: undefined, loading: false, failed: false });
  });

  it.each(READ_PERMISSIONS)("is empty and does not load without %s", (permission) => {
    permissions.delete(permission);
    const { result } = renderHook(() => useContainerCatalog());
    expect(useContainers).toHaveBeenLastCalledWith([], false, false);
    expect(result.current).toMatchObject({ canRead: false, containers: [], loading: false, failed: false });
  });
});
