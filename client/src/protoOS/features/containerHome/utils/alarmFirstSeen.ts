import { useEffect, useSyncExternalStore } from "react";
import type { PlantAlarm } from "@/protoOS/store/contract";

/**
 * The controller reports which alarms are active, not when each was raised. This remembers when
 * this browser first saw each alarm on a controller, so the Systems page can order a fault that has
 * been standing for days apart from one that just appeared. An alarm that clears and comes back
 * starts over.
 */
export type AlarmFirstSeen = Readonly<Record<string, number>>;

const EMPTY: AlarmFirstSeen = Object.freeze({});
const KEY_PREFIX = "proto-os:plant-alarms:first-seen:";
const storageKey = (deviceId: string) => `${KEY_PREFIX}${encodeURIComponent(deviceId)}`;
const memory = new Map<string, AlarmFirstSeen>();
const listeners = new Set<() => void>();
const notify = () => listeners.forEach((listener) => listener());

export const alarmKey = (alarm: PlantAlarm) => alarm.id || `${alarm.name}:${alarm.componentId ?? ""}`;

const readStored = (deviceId: string): AlarmFirstSeen => {
  let stored: AlarmFirstSeen = EMPTY;
  try {
    const parsed: unknown = JSON.parse(localStorage.getItem(storageKey(deviceId)) ?? "null");
    if (parsed && typeof parsed === "object") {
      stored = Object.fromEntries(
        Object.entries(parsed).filter((entry): entry is [string, number] => typeof entry[1] === "number"),
      );
    }
  } catch {
    // Unreadable storage means no history, not an error worth surfacing.
  }
  return stored;
};

const load = (deviceId: string): AlarmFirstSeen => {
  const cached = memory.get(deviceId);
  if (cached) return cached;
  const stored = readStored(deviceId);
  memory.set(deviceId, stored);
  return stored;
};

// Another tab on the same controller writes the same key. Its record replaces this tab's cache, so an
// alarm it saw clear and come back cannot be restored from here as one long occurrence.
const onStorage = (event: StorageEvent) => {
  if (event.key === null) {
    memory.clear();
  } else if (event.key.startsWith(KEY_PREFIX)) {
    const deviceId = decodeURIComponent(event.key.slice(KEY_PREFIX.length));
    memory.set(deviceId, readStored(deviceId));
  } else {
    return;
  }
  notify();
};
if (typeof window !== "undefined") window.addEventListener("storage", onStorage);

/** Records the alarms a reading lists. Pass only readings that carry the list; an absent list is unknown. */
export const recordAlarmsSeen = (deviceId: string, alarms: readonly PlantAlarm[], nowMs = Date.now()) => {
  const previous = load(deviceId);
  // Storage is the shared record and wins; the cache only stands in when storage could not be written.
  const stored = readStored(deviceId);
  const next: Record<string, number> = {};
  for (const alarm of alarms) {
    const key = alarmKey(alarm);
    next[key] = stored[key] ?? previous[key] ?? nowMs;
  }
  const keys = Object.keys(next);
  const unchanged = keys.length === Object.keys(previous).length && keys.every((key) => previous[key] === next[key]);
  if (unchanged) return previous;
  memory.set(deviceId, next);
  try {
    localStorage.setItem(storageKey(deviceId), JSON.stringify(next));
  } catch {
    // Storage can be full or blocked; the in-memory record still serves this session.
  }
  notify();
  return next;
};

const subscribe = (listener: () => void) => {
  listeners.add(listener);
  return () => listeners.delete(listener);
};

/** First-seen times for the current alarms, recording the ones in `alarms` as a side effect. */
export function useAlarmFirstSeen(deviceId: string | undefined, alarms: readonly PlantAlarm[] | undefined) {
  useEffect(() => {
    if (deviceId && alarms) recordAlarmsSeen(deviceId, alarms);
  }, [deviceId, alarms]);
  return useSyncExternalStore(subscribe, () => (deviceId ? load(deviceId) : EMPTY));
}

/** Test seam. */
export const resetAlarmFirstSeenForTests = () => {
  memory.clear();
  listeners.clear();
};
