import { isMacAddress, macKey } from "@/protoOS/utils/macAddress";

export interface PerformanceTestTarget {
  mac: string;
  serial: string;
}

// The board view uses the MAC address. The controller schedules tests by serial.
export function uniquePerformanceSerial(
  mac: string,
  boards: ReadonlyArray<{ macAddress?: string; serial?: string } | undefined>,
): string | undefined {
  const wanted = macKey(mac);
  if (!isMacAddress(wanted)) return;
  const serial = boards.find((board) => board?.macAddress && macKey(board.macAddress) === wanted)?.serial?.trim();
  if (!serial) return;
  const serialKey = serial.toLowerCase();
  for (const board of boards) {
    const sameMac = !!board?.macAddress && macKey(board.macAddress) === wanted;
    const sameSerial = board?.serial?.trim().toLowerCase() === serialKey;
    if (sameMac !== sameSerial) return;
  }
  return serial;
}

export const POWER_TARGET_WATTS = [10, 10000] as const;
export const INLET_TARGET_CELSIUS = [20, 55] as const;

export function isValidTarget(value: number, [min, max]: readonly [number, number]) {
  return Number.isFinite(value) && value >= min && value <= max;
}

export function isValidTestDuration(minutes: number) {
  return Number.isSafeInteger(minutes) && minutes >= 1 && minutes <= 10080;
}

export function targetCountError(watts: number[], temperatures: number[]) {
  if (watts.length > 64) return { field: "power", message: "Enter up to 64 power targets." } as const;
  if (temperatures.length > 64)
    return { field: "temperature", message: "Enter up to 64 inlet temperature targets." } as const;
  if (watts.length * Math.max(1, temperatures.length) > 1024)
    return {
      field: "combinations",
      message: "Use fewer targets. A test can measure up to 1,024 combinations of power and inlet temperature.",
    } as const;
}

export interface PerformanceTestSettings extends PerformanceTestTarget {
  watts: number[];
  temperatures: number[];
  minutes: number;
}

export interface PerformanceTest {
  id: string;
  definitionId: string;
  name: string;
  state: string;
  active: boolean;
  cancelRequested: boolean;
  progress: string;
  requestedAt?: Date;
  watts: number[];
  temperatures: number[];
}

export interface PerformancePoint {
  taskId: string;
  serverId: string;
  targetWatts?: number;
  targetC?: number;
  state: string;
  size: number;
  databaseSize: number;
  digest: string;
  ready: boolean;
}

export interface PerformanceReading {
  note?: string;
  hashrate?: number;
  power?: number;
  efficiency?: number;
}

export interface PerformanceTests {
  list(
    serial: string,
    signal: AbortSignal,
  ): Promise<{
    runs: PerformanceTest[];
    prepared: { id: string; name: string; changesCooling: boolean }[];
    historyAtLimit?: boolean;
    startUnavailable?: string;
  }>;
  getRun(serial: string, id: string, signal: AbortSignal): Promise<PerformanceTest>;
  prepare(settings: PerformanceTestSettings): Promise<string>;
  discard(definitionId: string, serial: string): Promise<void>;
  start(definitionId: string, target: PerformanceTestTarget): Promise<PerformanceTest>;
  cancel(id: string): Promise<void>;
  points(run: PerformanceTest, signal: AbortSignal): Promise<PerformancePoint[]>;
  read(point: PerformancePoint, signal: AbortSignal): Promise<PerformanceReading>;
}
