import { type Timestamp, timestampMs } from "@bufbuild/protobuf/wkt";
import { type Client, Code, ConnectError } from "@connectrpc/connect";

import { ACCOUNT_READ_TIMEOUT_MS, type createAccountClient } from "./api";
import type { ContainerService } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import type { AccountModuleIssue, AccountModuleView } from "@/protoFleet/api/generated/hosted/v1/hosted_pb";
// eslint-disable-next-line no-restricted-imports -- Fleet supplies the source for the hosted ProtoOS view
import type { FleetCt1ModuleSource, FleetCt1ModuleView, FleetModuleIssue } from "@/protoOS/api/adapters/fleet";

type AccountClient = ReturnType<typeof createAccountClient>;

const atMs = (timestamp: Timestamp | undefined) => (timestamp ? timestampMs(timestamp) : undefined);
const text = (value: string) => value || undefined;

const toIssue = (issue: AccountModuleIssue): FleetModuleIssue => ({
  component: issue.component === "psu" || issue.component === "module" ? issue.component : "hashboard",
  cause: issue.cause,
  severity: issue.severity,
  observedAtMs: atMs(issue.observedAt),
});

export const toFleetModuleView = (moduleId: bigint, view: AccountModuleView): FleetCt1ModuleView => {
  const asset = view.asset;
  const psu = view.psu;
  return {
    moduleKey: `module:${moduleId}`,
    name: asset?.name || `Module ${view.modulePosition}`,
    containerName: text(asset?.containerName ?? ""),
    tankPosition: view.tankPosition,
    modulePosition: view.modulePosition,
    state: asset?.state || "unknown",
    hashrateHs: asset?.hashrateHs,
    powerW: asset?.powerW,
    temperatureC: asset?.temperatureC,
    efficiencyJTh: asset?.efficiencyJTh,
    observedAtMs: atMs(asset?.observedAt),
    slots: view.slots.map((slot) => ({
      position: slot.position,
      occupancy: slot.occupancy === "occupied" || slot.occupancy === "empty" ? slot.occupancy : "unknown",
      board: slot.board
        ? {
            macAddress: text(slot.board.macAddress),
            serial: text(slot.board.serial),
            state: slot.board.state || "unknown",
            firmwareVersion: text(slot.board.firmwareVersion),
            hashrateHs: slot.board.hashrateHs,
            temperatureC: slot.board.temperatureC,
            powerW: slot.board.powerW,
            observedAtMs: atMs(slot.board.observedAt),
            issues: slot.board.issues.map(toIssue),
          }
        : undefined,
    })),
    psu: psu
      ? {
          serial: text(psu.serial),
          vendor: text(psu.vendor),
          model: text(psu.model),
          firmwareVersion: text(psu.firmwareVersion),
          inputVoltageV: psu.inputVoltageV,
          inputPowerW: psu.inputPowerW,
          outputVoltageV: psu.outputVoltageV,
          outputPowerW: psu.outputPowerW,
          inletTemperatureC: psu.inletTemperatureC,
          srHeatsinkTemperatureC: psu.srHeatsinkTemperatureC,
          pfcHeatsinkTemperatureC: psu.pfcHeatsinkTemperatureC,
          electricalObservedAtMs: atMs(psu.electricalObservedAt),
          thermalObservedAtMs: atMs(psu.thermalObservedAt),
        }
      : undefined,
    issues: view.issues.map(toIssue),
  };
};

/** One client-held CT1 module. The server applies the account scope to every reading. */
export const accountModuleSource = (
  client: AccountClient,
  accountId: string,
  moduleId: bigint,
  containers: Pick<Client<typeof ContainerService>, "streamBoardASICReadings">,
): FleetCt1ModuleSource => ({
  product: "ct1",
  scope: "module",
  async *streamBoardReadings(identifier, signal) {
    // Resolve the stable Fleet identity through the same account-scoped module read.
    const { module } = await client.getAccountModuleView(
      { accountId, moduleId },
      { timeoutMs: ACCOUNT_READ_TIMEOUT_MS, signal: signal ?? undefined },
    );
    const board = module?.slots
      .map((slot) => slot.board)
      .find(
        (board) =>
          board &&
          (board.macAddress
            ? board.macAddress.toLowerCase() === identifier.toLowerCase()
            : board.serial === identifier),
      );
    if (!board || board.installationId <= 0n)
      throw new ConnectError("The board is unavailable in this account.", Code.NotFound);
    for await (const frame of containers.streamBoardASICReadings(
      { board: { hashboardId: board.hashboardId, installationId: board.installationId } },
      { signal: signal ?? undefined },
    )) {
      yield {
        asicsPerStack: frame.asicsPerStack,
        asics: frame.asics,
        observedAt: frame.observedAt ? new Date(timestampMs(frame.observedAt)).toISOString() : undefined,
      };
    }
  },
  getModuleView: async (signal) => {
    const { module } = await client.getAccountModuleView(
      { accountId, moduleId },
      { timeoutMs: ACCOUNT_READ_TIMEOUT_MS, signal: signal ?? undefined },
    );
    if (!module) throw new Error("The module is unavailable in this account.");
    return toFleetModuleView(moduleId, module);
  },
});
