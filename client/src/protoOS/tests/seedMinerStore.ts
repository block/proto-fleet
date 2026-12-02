import {
  asComponentId,
  type FanTelemetry,
  type HardwareState,
  type Measurement,
  type PsuTelemetry,
  ROOT_MODULE_ID,
  type TelemetryState,
} from "@/protoOS/store/contract";
import { ensureTopology } from "@/protoOS/store/slices/hardwareSlice";
import type {
  ControlBoardHardwareData,
  FanHardwareData,
  HashboardHardwareData,
  PsuHardwareData,
} from "@/protoOS/store/types";
import useMinerStore from "@/protoOS/store/useMinerStore";
import { createEmptyTelemetryState } from "@/protoOS/store/utils/createEmptyTelemetryState";
import { getFanId, getHashboardId, getPsuId } from "@/protoOS/store/utils/entityIds";

// The functions in this file put device data in the miner store for a story or
// a test. Production code does not use them. Where a production action can
// write the data, the function calls that action, so the state has the shape
// that production code makes.

const owner = { kind: "module" as const, id: ROOT_MODULE_ID };

const mergeTelemetry = (telemetry: Partial<TelemetryState>) =>
  useMinerStore.getState().telemetry.mergeTelemetry({ ...createEmptyTelemetryState(), ...telemetry });

/** Replaces the hardware inventory, as a hardware fetch does. */
export const seedHardware = (hardware: HardwareState, requestId?: number) =>
  useMinerStore.getState().telemetry.mergeTelemetry(createEmptyTelemetryState(), requestId, hardware);

/** Adds one hashboard, or updates the hashboard that has the same serial number. */
export const seedHashboard = (hashboard: HashboardHardwareData) =>
  useMinerStore.getState().hardware.batchAddHashboards([hashboard]);

/** Replaces all hashboards. */
export const seedHashboards = (hashboards: HashboardHardwareData[]) => {
  useMinerStore.setState((state) => {
    state.hardware.hashboards.clear();
    ensureTopology(state.hardware).hashboards.clear();
  });
  useMinerStore.getState().hardware.batchAddHashboards(hashboards);
};

/** Sets the control board of the root module. */
export const seedControlBoard = (controlBoard: ControlBoardHardwareData) =>
  useMinerStore.setState((state) => {
    const id = asComponentId(`${ROOT_MODULE_ID}:controlBoard:1`);
    state.hardware.controlBoards.set(id, {
      ref: { id, kind: "controlBoard", owner },
      role: "primary",
      serialNumber: controlBoard.serial,
      boardId: controlBoard.boardId,
      machineName: controlBoard.machineName,
      firmware: controlBoard.firmware,
      cpu: controlBoard.mpu
        ? {
            modelName: controlBoard.mpu.modelName,
            architecture: controlBoard.mpu.cpuArchitecture?.toString(),
            hardware: controlBoard.mpu.hardware,
            revision: controlBoard.mpu.revision,
            implementer: controlBoard.mpu.cpuImplementer,
            part: controlBoard.mpu.cpuPart,
            variant: controlBoard.mpu.cpuVariant,
          }
        : undefined,
    });
  });

/** Adds one PSU of the root module, or updates the PSU in the same slot. */
export const seedPsu = (psu: PsuHardwareData) =>
  useMinerStore.setState((state) => {
    const slot = psu.slot ?? psu.id;
    const id = getPsuId(slot);
    state.hardware.psus.set(id, {
      ref: { id, kind: "psu", owner },
      slot,
      serialNumber: psu.serial,
      manufacturer: psu.manufacturer,
      model: psu.model,
      hardwareRevision: psu.hwRevision,
      firmware: psu.firmware
        ? {
            application: { version: psu.firmware.appVersion },
            bootloader: { version: psu.firmware.bootloaderVersion },
          }
        : undefined,
    });
  });

/** Adds one fan of the root module, or updates the fan in the same slot. */
export const seedFan = (fan: FanHardwareData) =>
  useMinerStore.setState((state) => {
    const id = getFanId(fan.slot);
    state.hardware.fans.set(id, { ref: { id, kind: "fan", owner }, slot: fan.slot, name: fan.name });
  });

/** Merges readings of the fan in `slot` of the root module. */
export const seedFanTelemetry = (slot: number, telemetry: Partial<FanTelemetry>) => {
  const componentId = getFanId(slot);
  mergeTelemetry({ fans: new Map([[componentId, { componentId, ...telemetry }]]) });
};

/** Merges readings of the PSU in `slot` of the root module. */
export const seedPsuTelemetry = (slot: number, telemetry: Partial<PsuTelemetry>) => {
  const componentId = getPsuId(slot);
  mergeTelemetry({ psus: new Map([[componentId, { componentId, ...telemetry }]]) });
};

/** Merges the latest temperatures of one hashboard. */
export const seedHashboardTemperatures = (
  serial: string,
  inlet?: Measurement,
  outlet?: Measurement,
  average?: Measurement,
  maximum?: Measurement,
) => {
  const hashboardId = getHashboardId(serial);
  mergeTelemetry({
    hashboards: new Map([
      [
        hashboardId,
        {
          hashboardId,
          ...(inlet && { inletTemperature: { latest: inlet } }),
          ...(outlet && { outletTemperature: { latest: outlet } }),
          ...(average && { averageAsicTemperature: { latest: average } }),
          ...(maximum && { maximumAsicTemperature: { latest: maximum } }),
        },
      ],
    ]),
  });
};
