import { afterEach, describe, expect, it, vi } from "vitest";
import { Code, ConnectError } from "@connectrpc/connect";
import { fleetFanReversal, policyFromCapabilities } from "./embeddedPolicy";
import { containersClient } from "@/protoFleet/api/clients";
import { EmbeddedCapability, FanReversalResult } from "@/protoFleet/api/generated/containers/v1/containers_pb";

describe("policyFromCapabilities", () => {
  it("maps every server capability to the adapter policy", () => {
    const all = Object.values(EmbeddedCapability).filter(
      (value): value is EmbeddedCapability => typeof value === "number" && value !== EmbeddedCapability.UNSPECIFIED,
    );
    expect([...policyFromCapabilities(all).allowed].sort()).toEqual(
      [
        "fanReversal",
        "identify",
        "mainBreaker",
        "mining",
        "moduleVoltage",
        "plantAlarms",
        "plantControls",
        "powerFeeds",
        "powerTarget",
        "runIn",
      ].sort(),
    );
  });

  it("grants nothing for an unspecified or unknown value", () => {
    expect(policyFromCapabilities([EmbeddedCapability.UNSPECIFIED, 99 as EmbeddedCapability]).allowed.size).toBe(0);
  });
});

describe("fleetFanReversal", () => {
  afterEach(() => vi.restoreAllMocks());

  it.each([
    [FanReversalResult.FINISHED, { state: "finished" }],
    [FanReversalResult.STOPPED, { state: "stopped" }],
    [FanReversalResult.UNKNOWN, { state: "unknown" }],
    [FanReversalResult.RECOVERY_REQUIRED, { state: "unknown", recoveryRequired: true }],
    [FanReversalResult.UNSPECIFIED, { state: "unknown" }],
  ] as const)("reads the Fleet command result %s", async (result, expected) => {
    const call = vi.spyOn(containersClient, "runDryCoolerFanReversal").mockResolvedValue({
      $typeName: "containers.v1.RunDryCoolerFanReversalResponse",
      result,
    });
    const { signal } = new AbortController();
    await expect(fleetFanReversal("ct1", vi.fn())(7, { signal })).resolves.toEqual(expected);
    expect(call).toHaveBeenCalledExactlyOnceWith({ deviceIdentifier: "ct1", durationMinutes: 7 }, { signal });
  });

  it("preserves a refusal and never repeats an unconfirmed command", async () => {
    const call = vi.spyOn(containersClient, "runDryCoolerFanReversal");
    const handleAuthErrors = vi.fn();
    const run = fleetFanReversal("ct1", handleAuthErrors);
    call.mockRejectedValueOnce(new ConnectError("A reversal is already running.", Code.FailedPrecondition));
    await expect(run(4)).rejects.toMatchObject({ message: "A reversal is already running.", writeOutcome: "refused" });
    call.mockRejectedValueOnce(new ConnectError("Fleet Node is busy.", Code.ResourceExhausted));
    await expect(run(4)).rejects.toMatchObject({ message: "Fleet Node is busy.", writeOutcome: "refused" });
    const expired = new ConnectError("session expired", Code.Unauthenticated);
    call.mockRejectedValueOnce(expired);
    await expect(run(4)).rejects.toMatchObject({ status: 401 });
    const lost = new ConnectError("Connection closed.", Code.Unavailable);
    call.mockRejectedValueOnce(lost);
    await expect(run(4)).rejects.toBe(lost);
    expect(call).toHaveBeenCalledTimes(4);
    expect(handleAuthErrors).toHaveBeenCalledExactlyOnceWith({ error: expired });
  });
});
