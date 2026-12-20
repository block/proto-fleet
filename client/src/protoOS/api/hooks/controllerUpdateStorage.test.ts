import { beforeEach, describe, expect, it } from "vitest";
import type { ControllerUpdateRecord } from "../adapters/controllerUpdate";
import {
  readControllerUpdate,
  readControllerUpdates,
  removeControllerUpdate,
  saveControllerUpdate,
} from "./controllerUpdateStorage";

const record = (jobId: string, fields: Partial<ControllerUpdateRecord> = {}): ControllerUpdateRecord => ({
  jobId,
  idempotencyKey: `key-${jobId}`,
  targetVersion: "9.9.9",
  packageName: "frigate_9.9.9_linux_arm64.deb",
  instanceIds: ["ct1-a", "ct1-b"],
  fingerprints: {},
  step: "staging",
  ...fields,
});

describe("Controller update recovery records", () => {
  beforeEach(() => localStorage.clear());

  it("keeps one record per job and releases only its own", () => {
    saveControllerUpdate("device", record("b"));
    saveControllerUpdate("device", record("a"));
    saveControllerUpdate("device", record("a", { step: "starting", fingerprints: { "ct1-a": "fa" } }));
    saveControllerUpdate("other", record("c"));
    expect(readControllerUpdates("device").map((saved) => [saved.jobId, saved.step])).toEqual([
      ["a", "starting"],
      ["b", "staging"],
    ]);
    removeControllerUpdate("device", "a");
    expect(readControllerUpdate("device")).toEqual(record("b"));
  });

  it("skips malformed entries and entries saved under another job's key", () => {
    const prefix = "proto-os:frigate-update:device:";
    localStorage.setItem(`${prefix}broken`, "{");
    localStorage.setItem(`${prefix}unknown-step`, JSON.stringify(record("unknown-step", { step: "done" as never })));
    localStorage.setItem(`${prefix}moved`, JSON.stringify(record("elsewhere")));
    localStorage.setItem(`${prefix}no-instances`, JSON.stringify(record("no-instances", { instanceIds: [] })));
    saveControllerUpdate("device", record("ok"));
    expect(readControllerUpdates("device")).toEqual([record("ok")]);
  });
});
