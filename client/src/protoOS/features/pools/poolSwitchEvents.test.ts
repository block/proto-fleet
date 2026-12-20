import { expect, test } from "vitest";
import { includesPoolSwitches, poolSwitchEvents } from "./poolSwitchEvents";
import type { ControllerLogEntry } from "@/shared/features/controllerLogs/types";

const entry = (message: string, timestamp?: string): ControllerLogEntry => ({
  component: "frigate",
  severity: "info",
  message,
  timestamp,
});

test("keeps failures and returns independent when pool names repeat", () => {
  expect(
    poolSwitchEvents([
      entry("active pool exceeded max failures, failing over pool=Main pool", "2026-12-02T09:00:00Z"),
      entry("failing back to higher-priority pool from=Backup pool to=Main pool", "2026-12-02T09:03:00Z"),
      entry(
        "active pool notify timeout, failing over pool=Main pool last_notify=10m0s conn_alive=true last_recv=1m0s msg_count=25",
      ),
    ]),
  ).toEqual([
    { kind: "failover", pool: "Main pool", reason: "notify_timeout" },
    {
      kind: "return",
      reason: "failback",
      route: { from: "Backup pool", to: "Main pool" },
      time: "2026-12-02T09:03:00Z",
    },
    {
      kind: "failover",
      pool: "Main pool",
      reason: "health_check",
      time: "2026-12-02T09:00:00Z",
    },
  ]);
});

test("keeps a switch with ambiguous names and a failure with a multiline pool name", () => {
  expect(
    poolSwitchEvents([
      entry("active pool exceeded max failures, failing over pool=Main\npool"),
      entry("failing back to higher-priority pool from=A to=B to=C", "2026-12-02T09:03:00Z"),
    ]),
  ).toEqual([
    { kind: "return", reason: "failback", time: "2026-12-02T09:03:00Z" },
    { kind: "failover", pool: "Main\npool", reason: "health_check" },
  ]);
});

test("separates pool names from added or reordered log attributes", () => {
  expect(
    poolSwitchEvents([
      entry("active pool exceeded max failures, failing over pool=Main region=west failures=3"),
      entry("active pool notify timeout, failing over msg_count=25 pool=Backup pool last_recv=1m0s"),
      entry("failing back to higher-priority pool from=Backup region=east to=Main region=west priority=0"),
    ]),
  ).toEqual([
    { kind: "return", route: { from: "Backup region=east", to: "Main region=west" }, reason: "failback" },
    { kind: "failover", pool: "Backup pool", reason: "notify_timeout" },
    { kind: "failover", pool: "Main region=west", reason: "health_check" },
  ]);
});

test("requires every earlier switch in order, including repeated switches without a time", () => {
  const [failure, recovery] = poolSwitchEvents([
    entry("failing back to higher-priority pool from=Backup to=Primary"),
    entry("active pool exceeded max failures, failing over pool=Primary"),
  ]);
  expect(includesPoolSwitches([failure, recovery, failure], [failure, failure])).toBe(true);
  expect(includesPoolSwitches([failure, recovery], [failure, failure])).toBe(false);
  expect(includesPoolSwitches([recovery, failure], [failure, recovery])).toBe(false);
  expect(includesPoolSwitches([{ ...failure, time: "2026-12-02T10:00:00Z" }], [failure])).toBe(false);
});

test("keeps a confirmed switch when the pool name is missing or cut short", () => {
  const cut = (message: string) => ({ ...entry(message), truncated: true });
  expect(
    poolSwitchEvents([
      cut("active pool notify timeout, failing over pool=Part"),
      entry("active pool exceeded max failures, failing over pool= failures=3"),
      cut("failing back to higher-priority pool"),
      entry("failing back to higher-priority pool from= to=Primary"),
      entry("failing back to higher-priority pool from=Backup to="),
    ]),
  ).toEqual([
    { kind: "return", reason: "failback" },
    { kind: "return", reason: "failback" },
    { kind: "return", reason: "failback" },
    { kind: "failover", reason: "health_check" },
    { kind: "failover", reason: "notify_timeout" },
  ]);
});

test("does not infer switches from connection failures or an incomplete event prefix", () => {
  const failure = entry("active pool exceeded max failures, failing over pool=Main");
  expect(
    poolSwitchEvents([
      entry("pool activated pool=Main priority=1 extranonce1=ab"),
      entry("deactivating pool pool=Main"),
      entry("active pool health check failed pool=Main failures=1"),
      entry("failed to connect to pool pool=Main error=dial tcp timeout"),
      { ...failure, component: "other" },
      { ...failure, message: "active pool exceeded max", truncated: true },
    ]),
  ).toEqual([]);
});
