import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { containerViewLink, tankViewLink } from "./useOpenEmbeddedView";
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
    expect(link.to).toBe("/miners/ct%201");
    expect(link.state).toMatchObject({ kind: "container", returnTo: "/fleet/buildings?q=north" });
    link.onClick?.();
    expect(recallEmbeddedView("ct 1")?.singleMinerMetadata?.minerName).toBe("CT North");
  });

  it("falls back to the native page when the proxy cannot reach the controller", () => {
    const container = create(ContainerSchema, { deviceIdentifier: "ct-2", embeddedWebViewAvailable: false });
    expect(containerViewLink(container, "/fleet/buildings")).toEqual({ to: "/containers/ct-2" });
  });
});

describe("tankViewLink", () => {
  it("opens Modules filtered by the controller tank slot", () => {
    const link = tankViewLink(tank(), "/fleet/racks");
    expect(link?.to).toBe("/miners/ct%201/modules?tank=3");
    expect(link?.state).toMatchObject({ kind: "container", returnTo: "/fleet/racks" });
  });

  it("falls back to the native tank page when the embedded view is unavailable", () => {
    expect(tankViewLink(tank({ embeddedWebViewAvailable: false }), "/fleet/racks")).toEqual({
      to: "/containers/ct%201/tanks/41",
    });
  });

  it("has no route without a controller identifier", () => {
    expect(tankViewLink(tank({ deviceIdentifier: "" }), "/fleet/racks")).toBeUndefined();
  });
});
