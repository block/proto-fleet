import type { ControllerLogEntry } from "@/shared/features/controllerLogs/types";

export type PoolSwitchEvent = { time?: string } & (
  | { kind: "failover"; pool?: string; reason: string }
  | { kind: "return"; route?: { from: string; to: string }; reason: "failback" }
);

// Frigate leaves names unquoted. Only its pool log fields mark the end of a name.
const poolName = (value: string) =>
  value.split(/ (?:failures|last_notify|conn_alive|last_recv|msg_count|priority)=/, 1)[0].trim() || undefined;

function readFailover(message: string, truncated?: boolean) {
  const failure = /^active pool (exceeded max failures|notify timeout), failing over(?: (.*))?$/s.exec(message);
  if (!failure) return;
  const value = !truncated && /(?:^| )pool=(.*)$/s.exec(failure[2] ?? "")?.[1];
  return {
    pool: value ? poolName(value) : undefined,
    reason: failure[1] === "notify timeout" ? "notify_timeout" : "health_check",
  };
}

// Frigate's pool manager writes these messages to its process log. A plain
// activation can also mean startup or a configuration edit, not a switch.
export function poolSwitchEvents(entries: ControllerLogEntry[]): PoolSwitchEvent[] {
  const events: PoolSwitchEvent[] = [];
  // Logs identify pools by name, without a configuration ID. Keep returns as
  // independent records rather than assigning their time to a particular failure.
  for (let index = entries.length - 1; index >= 0; index--) {
    const entry = entries[index];
    if (entry.component !== "frigate") continue;
    const { message, timestamp: time } = entry;
    const failover = readFailover(message, entry.truncated);
    if (failover) {
      events.push({ time, kind: "failover", ...failover });
      continue;
    }
    const returned = /^failing back to higher-priority pool(?: (.*))?$/s.exec(message);
    if (!returned) continue;
    // Frigate does not quote names. Keep the switch even if a name contains the separator.
    const names = !entry.truncated && /^from=(.*?) to=(.*)$/s.exec(returned[1] ?? "");
    const from = names && poolName(names[1]);
    const to = names && !names[2].includes(" to=") && poolName(names[2]);
    const route = from && to ? { from, to } : undefined;
    events.push({ time, kind: "return", route, reason: "failback" });
  }
  return events;
}

// Both lists are newest first. Match in order so repeated switches each need
// their own record, including on controllers that omit timestamps.
export function includesPoolSwitches(events: PoolSwitchEvent[], previous: PoolSwitchEvent[]) {
  let matched = 0;
  for (const event of events) {
    const expected = previous[matched];
    if (!expected) break;
    if (event.time !== expected.time || event.reason !== expected.reason) continue;
    if (event.kind === "failover" && expected.kind === "failover" && event.pool === expected.pool) matched++;
    if (
      event.kind === "return" &&
      expected.kind === "return" &&
      event.route?.from === expected.route?.from &&
      event.route?.to === expected.route?.to
    )
      matched++;
  }
  return matched === previous.length;
}

export function poolSwitchReason(reason?: string) {
  switch (reason) {
    case "health_check":
      return "The pool failed its connection checks.";
    case "notify_timeout":
      return "The pool stopped sending new work.";
    case "failback":
      return "A higher-priority pool became available.";
    case "weighted_recovery":
      return "A pool with a share allocation became available.";
    default:
      return reason?.trim() || "The controller did not report a reason.";
  }
}
