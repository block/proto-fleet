import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { containerViewLink, moduleViewLink, tankViewLink } from "./useOpenEmbeddedView";
import { ContainerSchema } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import { EntityKind, InventoryItemSchema } from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";
import { recallEmbeddedView } from "@/protoFleet/components/EmbeddedDeviceWrapper/routeState";

const tank = (overrides: { deviceIdentifier?: string; embeddedWebViewAvailable?: boolean } = {}) =>
  create(InventoryItemSchema, {
    ref: { kind: EntityKind.TANK, id: 41n },
    deviceIdentifier: "ct 1",
    position: 3,
    facilityName: "CT North",
    embeddedWebViewAvailable: true,
    ...overrides,
  });

describe("containerViewLink", () => {
  it("opens the embedded ProtoOS shell and records the origin", () => {
    const container = create(ContainerSchema, {
      deviceIdentifier: "ct 1",
      name: "CT North",
      embeddedWebViewAvailable: true,
    });
    const link = containerViewLink(container, "/fleet/buildings?q=north");
    expect(link?.to).toBe("/miners/ct%201");
    expect(link?.state).toMatchObject({ kind: "container", returnTo: "/fleet/buildings?q=north" });
    link?.onClick?.();
    expect(recallEmbeddedView("ct 1")?.singleMinerMetadata?.minerName).toBe("CT North");
  });

  it("opens a ProtoOS page of the container", () => {
    const container = create(ContainerSchema, { deviceIdentifier: "ct 1", embeddedWebViewAvailable: true });
    expect(containerViewLink(container, "/fleet/buildings", "logs")?.to).toBe("/miners/ct%201/logs");
  });

  it("has no link when the proxy cannot reach the controller", () => {
    const container = create(ContainerSchema, { deviceIdentifier: "ct-2", embeddedWebViewAvailable: false });
    expect(containerViewLink(container, "/fleet/buildings")).toBeUndefined();
  });
});

describe("tankViewLink", () => {
  it("opens Modules filtered by the controller tank slot", () => {
    const link = tankViewLink(tank(), "/fleet/racks");
    expect(link?.to).toBe("/miners/ct%201/modules?tank=3");
    expect(link?.state).toMatchObject({ kind: "container", returnTo: "/fleet/racks" });
  });

  it("has no link when the embedded view is unavailable", () => {
    expect(tankViewLink(tank({ embeddedWebViewAvailable: false }), "/fleet/racks")).toBeUndefined();
  });

  it("has no route without a controller identifier", () => {
    expect(tankViewLink(tank({ deviceIdentifier: "" }), "/fleet/racks")).toBeUndefined();
  });
});

describe("moduleViewLink", () => {
  const module = (overrides: { embeddedWebViewAvailable?: boolean; tankPosition?: number; state?: string } = {}) =>
    create(InventoryItemSchema, {
      ref: { kind: EntityKind.MODULE, id: 77n },
      ancestors: [{ kind: EntityKind.TANK, id: 41n }],
      deviceIdentifier: "ct-1",
      position: 6,
      tankPosition: 2,
      embeddedWebViewAvailable: true,
      ...overrides,
    });

  it("opens the module-only view at the controller tank and module slots", () => {
    const link = moduleViewLink(module(), "/fleet/miners?status=offline");
    expect(link?.to).toBe("/miners/ct-1/module/2/6");
    expect(link?.state).toMatchObject({ kind: "module", returnTo: "/fleet/miners?status=offline" });
  });

  it("has no link without the embedded view or the tank slot", () => {
    expect(moduleViewLink(module({ embeddedWebViewAvailable: false }), "/fleet/miners")).toBeUndefined();
    expect(moduleViewLink(module({ tankPosition: 0 }), "/fleet/miners")).toBeUndefined();
  });

  it("has no route for a retired module", () => {
    expect(moduleViewLink(module({ state: "retired" }), "/fleet/miners")).toBeUndefined();
  });
});
