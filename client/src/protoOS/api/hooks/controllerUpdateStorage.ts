import type { ControllerUpdateRecord, ControllerUpdateStep } from "../adapters/controllerUpdate";

/**
 * Keep the original storage prefix so the app can resume updates across versions.
 * Each tab writes and removes only its own job. The controllers decide which Start request wins.
 */
const keyPrefix = (deviceId: string) => `proto-os:frigate-update:${encodeURIComponent(deviceId)}:`;

/** Whether a `storage` event's key is one of this device's records. A null key means storage was cleared. */
export const isControllerUpdateKey = (deviceId: string, key: string | null) =>
  key === null || key.startsWith(keyPrefix(deviceId));

const steps = new Set<ControllerUpdateStep>(["staging", "staged", "starting", "started"]);

const isRecord = (value: ControllerUpdateRecord | null): value is ControllerUpdateRecord =>
  !!value?.jobId &&
  !!value.idempotencyKey &&
  typeof value.targetVersion === "string" &&
  typeof value.packageName === "string" &&
  steps.has(value.step) &&
  Array.isArray(value.instanceIds) &&
  value.instanceIds.length > 0 &&
  value.instanceIds.every((id) => typeof id === "string") &&
  !!value.fingerprints &&
  typeof value.fingerprints === "object" &&
  Object.values(value.fingerprints).every((fingerprint) => typeof fingerprint === "string");

/** Every saved record for this device, in a stable order. Unreadable or malformed entries are not tracked updates. */
export const readControllerUpdates = (deviceId: string): ControllerUpdateRecord[] => {
  const prefix = keyPrefix(deviceId);
  const records: ControllerUpdateRecord[] = [];
  try {
    for (let index = 0; index < localStorage.length; index++) {
      const key = localStorage.key(index);
      if (!key?.startsWith(prefix)) continue;
      try {
        const value = JSON.parse(localStorage.getItem(key) || "null") as ControllerUpdateRecord | null;
        if (isRecord(value) && value.jobId === key.slice(prefix.length)) records.push(value);
      } catch {
        /* A malformed entry is skipped; the others are still read. */
      }
    }
  } catch {
    /* Inaccessible storage is handled before staging: saving the record fails, which refuses the update. */
  }
  return records.sort((a, b) => (a.jobId < b.jobId ? -1 : 1));
};

/** The record to show: one update is presented at a time. */
export const readControllerUpdate = (deviceId: string): ControllerUpdateRecord | undefined =>
  readControllerUpdates(deviceId)[0];

/** Throws when storage is unavailable, so the caller can refuse the update rather than lose recovery information. */
export const saveControllerUpdate = (deviceId: string, record: ControllerUpdateRecord) =>
  localStorage.setItem(keyPrefix(deviceId) + record.jobId, JSON.stringify(record));

export const removeControllerUpdate = (deviceId: string, jobId: string) =>
  localStorage.removeItem(keyPrefix(deviceId) + jobId);
