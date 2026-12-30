import { beforeEach, expect, it, vi } from "vitest";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { fleetBoardEvidence } from "./boardRecoveryEvidence";
import { EntityKind, InventoryView } from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";

const inventory = vi.hoisted(() => ({ listInventory: vi.fn(), getModuleHashboards: vi.fn() }));
const containers = vi.hoisted(() => ({ listBoardRecoveryEvidence: vi.fn(), getBoardRecoveryEvidence: vi.fn() }));
vi.mock("@/protoFleet/api/clients", () => ({ containersClient: containers, fleetInventoryClient: inventory }));

const handleAuthErrors = vi.fn();
const list = fleetBoardEvidence(7n, "ct-1", handleAuthErrors);
const mac = "02:00:00:00:00:0A";
const item = {
  ref: { id: 23n, kind: EntityKind.MODULE },
  deviceIdentifier: "ct-1",
  matchingHashboardInstallationIds: [100n, 101n],
};
const board = { hashboardId: 9007199254740993n, installationId: 101n, macAddress: "0200.0000.000a" };
const snapshot = {
  evidenceId: "e-1",
  capturedAt: timestampFromDate(new Date("2026-08-01T01:02:03.456Z")),
  trigger: "power_recovery_capture_only",
  causes: ["HASHBOARD_ERROR_CAUSE_STACK_ENUMERATION"],
  truncated: true,
};
const signal = new AbortController().signal;

beforeEach(() => {
  vi.resetAllMocks();
  inventory.listInventory.mockResolvedValue({ items: [item] });
  inventory.getModuleHashboards.mockResolvedValue({
    modules: [
      {
        moduleId: 23n,
        slots: [
          {
            occupancy: "occupied",
            board: { hashboardId: 1n, installationId: 100n, serial: mac, macAddress: "02000000000b" },
          },
          { occupancy: "occupied", board },
        ],
      },
    ],
  });
  containers.listBoardRecoveryEvidence.mockResolvedValue({
    snapshots: [snapshot],
    unknownSiteCount: 2,
    limitReached: true,
  });
});

it("matches an exact MAC in the selected container and keeps the Fleet ID for the detail read", async () => {
  const page = await list(mac, signal);
  expect(inventory.listInventory).toHaveBeenCalledWith(
    expect.objectContaining({
      ancestors: [{ kind: EntityKind.CONTAINER, id: 7n }],
      kinds: [EntityKind.MODULE],
      view: InventoryView.MINING_ASSETS,
      searchQuery: "02000000000a",
    }),
    expect.objectContaining({ signal }),
  );
  expect(inventory.getModuleHashboards).toHaveBeenCalledWith({ moduleIds: [23n] }, expect.objectContaining({ signal }));
  const target = { deviceIdentifier: "ct-1", hashboardId: board.hashboardId };
  expect(containers.listBoardRecoveryEvidence).toHaveBeenCalledWith(target, { signal });
  expect(page).toMatchObject({
    snapshots: [
      {
        id: "e-1",
        capturedAt: "2026-08-01T01:02:03.456Z",
        trigger: snapshot.trigger,
        causes: snapshot.causes,
        truncated: true,
      },
    ],
    unknownSiteCount: 2,
    limitReached: true,
  });
  expect(containers.getBoardRecoveryEvidence).not.toHaveBeenCalled();

  const evidenceJson = '{ "note": "Δ", "count": 9007199254740993 }\n';
  containers.getBoardRecoveryEvidence.mockResolvedValue({ snapshot, evidenceJson });
  const detailSignal = new AbortController().signal;
  expect(await page.readEvidence("e-1", detailSignal)).toEqual({ summary: page.snapshots[0], json: evidenceJson });
  expect(containers.getBoardRecoveryEvidence).toHaveBeenCalledWith(
    { ...target, evidenceId: "e-1" },
    { signal: detailSignal },
  );
  expect(inventory.listInventory).toHaveBeenCalledTimes(1);
});

it.each([
  ["different container", { items: [{ ...item, deviceIdentifier: "ct-2" }] }],
  ["changed installation", { items: [{ ...item, matchingHashboardInstallationIds: [100n] }] }],
  ["incomplete search", { items: [item], nextPageToken: "more" }],
])("does not read snapshots for a %s", async (_, result) => {
  inventory.listInventory.mockResolvedValue(result);
  await expect(list(mac, signal)).rejects.toThrow("could not identify");
  expect(containers.listBoardRecoveryEvidence).not.toHaveBeenCalled();
});

it("refuses ambiguous board matches", async () => {
  inventory.getModuleHashboards.mockResolvedValue({
    modules: [
      {
        moduleId: 23n,
        slots: [board, { ...board, hashboardId: 1n, installationId: 100n }].map((b) => ({
          occupancy: "occupied",
          board: b,
        })),
      },
    ],
  });
  await expect(list(mac, signal)).rejects.toThrow("could not identify");
  expect(containers.listBoardRecoveryEvidence).not.toHaveBeenCalled();
});

it("rejects a mismatched snapshot and only reports missing details as no longer available", async () => {
  const page = await list(mac, signal);
  containers.getBoardRecoveryEvidence
    .mockResolvedValueOnce({ snapshot: { ...snapshot, evidenceId: "other" }, evidenceJson: "{}" })
    .mockRejectedValueOnce(new ConnectError("missing", Code.NotFound))
    .mockRejectedValueOnce(new ConnectError("offline", Code.Unavailable));
  await expect(page.readEvidence("e-1", signal)).rejects.toThrow("selected snapshot");
  await expect(page.readEvidence("e-1", signal)).rejects.toThrow("No longer available");
  await expect(page.readEvidence("e-1", signal)).rejects.toThrow("offline");
});

const sessionExpired = new ConnectError("Session expired", Code.Unauthenticated);

it.each([
  ["inventory search", inventory.listInventory],
  ["hashboard read", inventory.getModuleHashboards],
  ["snapshot list", containers.listBoardRecoveryEvidence],
])("passes a failed %s to the Fleet session handler instead of returning an empty list", async (_, read) => {
  read.mockRejectedValue(sessionExpired);
  await expect(list(mac, signal)).rejects.toBe(sessionExpired);
  expect(handleAuthErrors).toHaveBeenCalledExactlyOnceWith({ error: sessionExpired });
});

it("passes a failed snapshot read to the Fleet session handler", async () => {
  const page = await list(mac, signal);
  containers.getBoardRecoveryEvidence.mockRejectedValue(sessionExpired);
  await expect(page.readEvidence("e-1", signal)).rejects.toBe(sessionExpired);
  expect(handleAuthErrors).toHaveBeenCalledExactlyOnceWith({ error: sessionExpired });
});
