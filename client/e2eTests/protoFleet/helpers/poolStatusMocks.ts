import type { BrowserContext } from "@playwright/test";
import { configurableMinerColumns } from "../../../src/protoFleet/features/fleetManagement/components/MinerList/minerTableColumnPreferences";
import { mockClientWorkspace } from "./clientWorkspaceMocks";

export const poolStatusMiners = [
  { id: "42", name: "Verified miner", state: "verified", resultCode: "" },
  { id: "43", name: "Different settings miner", state: "different", resultCode: "" },
  { id: "44", name: "Failed update miner", state: "failed", resultCode: "interrupted" },
  { id: "45", name: "Updating miner", state: "applying", resultCode: "" },
  { id: "46", name: "Recovery required miner", state: "verified", resultCode: "write_uncertain" },
];

/** All RPCs are intercepted. No backend or miner state is changed. */
export async function mockPoolStatuses(context: BrowserContext) {
  const permissions = ["fleet:read", "site:read", "miner:read", "pool:read", "miner:update_pools"];
  await context.addInitScript(
    ({ columns, permissions }) => {
      localStorage.setItem(
        "proto-fleet-auth",
        JSON.stringify({
          state: {
            auth: {
              sessionExpiry: new Date(Date.now() + 3600000).toISOString(),
              sessionGeneration: 1,
              isAuthenticated: true,
              username: "pool-status-test",
              role: "Admin",
              permissionsScope: "org",
              permissions,
            },
          },
          version: 0,
        }),
      );
      localStorage.setItem(
        "proto-fleet-miner-table-columns:pool-status-test",
        JSON.stringify({
          columns: columns.map((id) => ({ id, visible: ["status", "poolConfiguration", "model"].includes(id) })),
        }),
      );
    },
    { columns: [...configurableMinerColumns], permissions },
  );
  const workspace = await mockClientWorkspace(context, true, { fleet: true, permissions });
  const readings: { targets: { kind: string; targetId: string }[] }[] = [];
  let completed = false;
  const assignments = () =>
    poolStatusMiners.map((miner) => ({
      deviceId: miner.id,
      deviceIdentifier: `miner-${miner.id}`,
      deviceName: miner.name,
      configurationId: "production",
      name: "Production",
      operationId: `operation-${miner.id}`,
      state: completed && miner.id === "45" ? "failed" : miner.state,
      resultCode: miner.resultCode,
    }));
  await context.route(/\/ListInventory$/, (route) =>
    route.fulfill({
      json: {
        items: poolStatusMiners.map((miner) => ({
          ref: { kind: "ENTITY_KIND_MINER", id: miner.id },
          name: miner.name,
          deviceIdentifier: `miner-${miner.id}`,
          miner: {
            deviceIdentifier: `miner-${miner.id}`,
            name: miner.name,
            model: "S21",
            pairingStatus: "PAIRING_STATUS_PAIRED",
            deviceStatus: "DEVICE_STATUS_ONLINE",
          },
        })),
        totalCount: "5",
        minerCount: "5",
        models: ["S21"],
      },
    }),
  );
  await context.route(/\/GetAssignments$/, (route) => {
    const request = route.request().postDataJSON() as { deviceIdentifiers?: string[]; boards?: unknown };
    if (request.deviceIdentifiers?.length && request.boards) {
      workspace.unexpected.push("GetAssignments mixed device and board selection");
      return route.fulfill({ status: 400, json: { code: "invalid_argument", message: "select devices or boards" } });
    }
    return route.fulfill({
      json: { assignments: assignments().filter((a) => request.deviceIdentifiers?.includes(a.deviceIdentifier)) },
    });
  });
  await context.route(/\/ReadDevicePools$/, (route) => {
    const request = route.request().postDataJSON() as (typeof readings)[number];
    readings.push(request);
    return route.fulfill({
      json: {
        readings: request.targets.map((target) => {
          const assignment = assignments().find((a) => a.deviceId === target.targetId)!;
          return {
            target,
            configurationId: assignment.configurationId,
            operationId: assignment.operationId,
            reading: {
              state:
                target.targetId === "44" ? "unavailable" : target.targetId === "45" ? "different" : assignment.state,
              resultCode: assignment.resultCode,
              readbackAvailable: target.targetId !== "44",
            },
          };
        }),
      },
    });
  });
  await context.route(/\/GetOperation$/, (route) => {
    const request = route.request().postDataJSON() as { operationId: string };
    const assignment = assignments().find((a) => a.operationId === request.operationId)!;
    return route.fulfill({
      json: {
        operationId: assignment.operationId,
        configurationId: "production",
        configurationName: "Production",
        targets: [
          {
            kind: "device",
            targetId: assignment.deviceId,
            deviceIdentifier: assignment.deviceIdentifier,
            label: assignment.deviceName,
            state: assignment.state,
            resultCode: assignment.resultCode,
          },
        ],
      },
    });
  });
  return {
    workspace,
    readings,
    finishUpdate: () => {
      completed = true;
    },
  };
}
