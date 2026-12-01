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
const storageKey = (deviceId: string) => `proto-os:plant-alarms:first-seen:${encodeURIComponent(deviceId)}`;
const memory = new Map<string, AlarmFirstSeen>();
const listeners = new Set<() => void>();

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

/** Records the alarms a reading lists. Pass only readings that carry the list; an absent list is unknown. */
export const recordAlarmsSeen = (deviceId: string, alarms: readonly PlantAlarm[], nowMs = Date.now()) => {
  const previous = load(deviceId);
  // Another tab on the same controller writes the same key; take the earlier of the two records.
  const stored = readStored(deviceId);
  const next: Record<string, number> = {};
  for (const alarm of alarms) {
    const key = alarmKey(alarm);
    const known = [previous[key], stored[key]].filter((value): value is number => value !== undefined);
    next[key] = known.length > 0 ? Math.min(...known) : nowMs;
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
  listeners.forEach((listener) => listener());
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
