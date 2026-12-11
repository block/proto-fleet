import { describe, expect, it } from "vitest";
import { policyFromCapabilities } from "./embeddedPolicy";
import { EmbeddedCapability } from "@/protoFleet/api/generated/containers/v1/containers_pb";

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
