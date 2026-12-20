import { describe, expect, it, vi } from "vitest";
import { allowsHashboardAction, applyAdapterPolicy } from "./policy";
import type { MinerAdapter } from "./types";
import { CT1_COMMANDS } from "@/protoOS/api/adapters/mdkV2/normalize";
import type { AdapterPolicy, EmbeddedCapability } from "@/shared/types/adapterPolicy";

const WRITES = [
  "startScopedMining",
  "stopScopedMining",
  "setScopedPowerTarget",
  "clearScopedPowerTarget",
  "setContainerControl",
  "setContainerSetpoint",
  "muteContainerAlarm",
  "resetContainerAlarm",
  "runDryCoolerFanReversal",
  "setMainCircuitBreakerState",
  "setPowerFeedState",
  "setModuleFixedVoltage",
  "clearModuleFixedVoltage",
  "startModuleRunIn",
] as const;

class FakeAdapter {
  readonly commands = { ...CT1_COMMANDS, locate: "supported" as const, cooling: "supported" as const };
  calls = 0;
  getMiningStatus() {
    this.calls += 1;
    return Promise.resolve(this.calls);
  }
  runHashboardAction = vi.fn(() => Promise.resolve({ accepted: 1, failures: [] }));
  startMining = vi.fn(() => Promise.resolve());
  stopMining = vi.fn(() => Promise.resolve());
  constructor() {
    for (const write of WRITES) Object.assign(this, { [write]: vi.fn() });
  }
}

const policed = (...allowed: EmbeddedCapability[]) => {
  const adapter = new FakeAdapter();
  const policy: AdapterPolicy = { allowed: new Set(allowed) };
  return { adapter, view: applyAdapterPolicy(adapter as unknown as MinerAdapter, policy) };
};

const present = (view: MinerAdapter) => WRITES.filter((write) => view[write] !== undefined);

describe("applyAdapterPolicy", () => {
  it("removes every write function and command for a read-only policy", async () => {
    const { view } = policed();
    expect(present(view)).toEqual([]);
    await expect(view.runHashboardAction!("identify", ["aa"])).rejects.toThrow("not allowed");
    await expect(view.runHashboardAction!("stopIdentify", ["aa"])).rejects.toThrow("not allowed");
    expect(view.commands).toMatchObject({
      startStop: "unsupported",
      locate: "unsupported",
      powerTarget: "unsupported",
      cooling: "unsupported",
    });
  });

  it.each<[EmbeddedCapability, string[]]>([
    ["mining", ["startScopedMining", "stopScopedMining"]],
    ["identify", []],
    ["powerTarget", ["setScopedPowerTarget", "clearScopedPowerTarget"]],
    ["plantControls", ["setContainerControl", "setContainerSetpoint"]],
    ["plantAlarms", ["muteContainerAlarm", "resetContainerAlarm"]],
    ["fanReversal", []],
    ["mainBreaker", ["setMainCircuitBreakerState"]],
    ["powerFeeds", ["setPowerFeedState"]],
    ["moduleVoltage", ["setModuleFixedVoltage", "clearModuleFixedVoltage"]],
    ["runIn", ["startModuleRunIn"]],
  ])("keeps only the %s write functions", (capability, members) => {
    expect(present(policed(capability).view)).toEqual(members);
  });

  it("dispatches a permitted reversal only through the Fleet source", async () => {
    const adapter = new FakeAdapter() as unknown as MinerAdapter;
    const runFanReversal = vi.fn().mockResolvedValue({ state: "finished" });
    const view = applyAdapterPolicy(adapter, { allowed: new Set(["fanReversal"]), runFanReversal });
    await expect(view.runDryCoolerFanReversal!(5)).resolves.toEqual({ state: "finished" });
    expect(runFanReversal).toHaveBeenCalledOnce();
    expect(adapter.runDryCoolerFanReversal).not.toHaveBeenCalled();
    expect(applyAdapterPolicy(adapter, { allowed: new Set(), runFanReversal }).runDryCoolerFanReversal).toBeUndefined();
  });

  it("keeps the matching commands for allowed capabilities", () => {
    const { view } = policed("mining", "identify", "powerTarget", "plantControls");
    expect(view.commands).toMatchObject({
      startStop: "supported",
      locate: "supported",
      powerTarget: "supported",
      cooling: "supported",
    });
  });

  it("rejects a hashboard action that the policy does not allow", async () => {
    const { adapter, view } = policed("identify");
    await expect(view.runHashboardAction!("start", ["aa"])).rejects.toThrow("not allowed");
    await view.runHashboardAction!("identify", ["aa"]);
    await view.runHashboardAction!("stopIdentify", ["aa"]);
    expect(adapter.runHashboardAction).toHaveBeenCalledTimes(2);
    expect(adapter.runHashboardAction).toHaveBeenCalledWith("stopIdentify", ["aa"], undefined);
    expect(adapter.runHashboardAction).toHaveBeenCalledWith("identify", ["aa"], undefined);
  });

  it("rejects whole-device start and stop without mining", async () => {
    const denied = policed("identify");
    await expect(denied.view.startMining()).rejects.toThrow("not allowed");
    await expect(denied.view.stopMining()).rejects.toThrow("not allowed");
    expect(denied.adapter.startMining).not.toHaveBeenCalled();
    expect(denied.adapter.stopMining).not.toHaveBeenCalled();
    const allowed = policed("mining");
    await allowed.view.startMining();
    expect(allowed.adapter.startMining).toHaveBeenCalledTimes(1);
  });

  it("keeps reads on the adapter instance with stable method identities", async () => {
    const { adapter, view } = policed();
    expect(view.getMiningStatus).toBe(view.getMiningStatus);
    await view.getMiningStatus();
    expect(adapter.calls).toBe(1);
  });
});

describe("allowsHashboardAction", () => {
  it("allows every action without a policy", () => {
    expect(allowsHashboardAction(undefined, "isolate")).toBe(true);
  });

  it("maps start, stop, and isolation to mining and identify to identify", () => {
    const policy: AdapterPolicy = { allowed: new Set(["mining"]) };
    expect(
      ["start", "stop", "isolate", "clearIsolation"].every((action) =>
        allowsHashboardAction(policy, action as "start"),
      ),
    ).toBe(true);
    expect(allowsHashboardAction(policy, "identify")).toBe(false);
  });
});
