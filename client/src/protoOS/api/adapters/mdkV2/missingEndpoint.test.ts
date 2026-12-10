import { describe, expect, it, vi } from "vitest";
import { Code } from "@connectrpc/connect";

import type { MdkV2Client } from "./connectClient";
import { toCanonicalControllerDiagnostics } from "./controllerDiagnostics";
import { MdkV2Adapter } from "./MdkV2Adapter";
import { createPoolStatistics } from "./poolStatistics";

// A device with older firmware does not have each endpoint. These tests pin
// the HTTP statuses that each read takes as "the device does not have this
// endpoint". Each other failure must reach the caller.

const client = (overrides: Partial<Record<keyof MdkV2Client, unknown>>) =>
  ({
    miningServiceGetMiningStatus: vi.fn(async () => ({
      data: { currentMeasurements: { evaluatedAt: new Date().toISOString() } },
    })),
    hashboardServiceGetContainerMap: vi.fn().mockResolvedValue({ data: { containerMap: { tanks: [] } } }),
    ...overrides,
  }) as unknown as MdkV2Client;

const rejected = (reason: unknown): PromiseRejectedResult => ({ status: "rejected", reason });
const fulfilled = <T>(value: T): PromiseFulfilledResult<T> => ({ status: "fulfilled", value });

describe("the plant health read of the errors", () => {
  const readErrors = (failure: unknown) =>
    new MdkV2Adapter(
      client({ telemetryServiceGetContainerHealth: vi.fn().mockRejectedValue(failure) }),
    ).getErrorObservations();

  it.each([404, 405, 501])("keeps the board errors when the status is %i", async (status) => {
    await expect(readErrors({ status })).resolves.toEqual({ reports: [], thermal: [] });
  });

  it.each([400, 401, 403, 500, 503])("rejects when the status is %i", async (status) => {
    await expect(readErrors({ status })).rejects.toEqual({ status });
  });

  it("rejects for a failure that has no status", async () => {
    const failure = new TypeError("Failed to fetch");
    await expect(readErrors(failure)).rejects.toBe(failure);
  });
});

describe("the read of the recorded shares of the pools", () => {
  const readShares = (failure: unknown) =>
    new MdkV2Adapter(
      client({ poolServiceGetPoolDiagnostics: vi.fn().mockRejectedValue(failure) }),
    ).getPoolRecordedShares();

  // A REST gateway of older firmware refuses the query field that it does not know with a 400.
  it.each([400, 404, 405, 501])("gives no shares when the status is %i", async (status) => {
    await expect(readShares({ status })).resolves.toEqual({});
  });

  it.each([401, 403, 500, 503])("rejects when the status is %i", async (status) => {
    await expect(readShares({ status })).rejects.toEqual({ status });
  });

  it("rejects for a failure that has no status", async () => {
    const failure = new TypeError("Failed to fetch");
    await expect(readShares(failure)).rejects.toBe(failure);
  });
});

describe("the HA report of the controller diagnostics", () => {
  const haReport = (reason: unknown) =>
    toCanonicalControllerDiagnostics(rejected(reason), fulfilled({ status: { serverId: "ct1-a" } })).ha;

  it.each([404, 405, 501])("is unsupported when the status is %i", (status) => {
    expect(haReport(Object.assign(new Error("No HA status"), { status }))).toEqual({ status: "unsupported" });
  });

  it.each([400, 401, 403, 500, 503, 504])("is unavailable when the status is %i", (status) => {
    expect(haReport(Object.assign(new Error("No answer"), { status }))).toEqual({
      status: "unavailable",
      message: "No answer",
    });
  });

  it("is unavailable for a failure that has no status", () => {
    expect(haReport(new Error("Failed to fetch"))).toEqual({ status: "unavailable", message: "Failed to fetch" });
  });
});

describe("the capability read of the mining groups", () => {
  const readEnabled = (failure: unknown) =>
    createPoolStatistics(
      client({ miningGroupServiceGetMiningGroupCapability: vi.fn().mockRejectedValue(failure) }),
      (params = {}) => params,
    ).getMiningGroupsEnabled();

  it.each([404, 405, 501])("reports no mining groups when the status is %i", async (status) => {
    await expect(readEnabled({ status })).resolves.toBe(false);
  });

  it("reports no mining groups for the Connect code Unimplemented", async () => {
    await expect(readEnabled({ error: { code: Code.Unimplemented } })).resolves.toBe(false);
  });

  it.each([400, 401, 403, 500, 503])("rejects when the status is %i", async (status) => {
    await expect(readEnabled({ status })).rejects.toEqual({ status });
  });

  it("rejects for a failure that has no status", async () => {
    const failure = new TypeError("Failed to fetch");
    await expect(readEnabled(failure)).rejects.toBe(failure);
  });
});
