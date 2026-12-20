import type { HashboardAction, MinerAdapter } from "./types";
import type { CommandCapabilities } from "@/protoOS/store/contract";
import type { AdapterPolicy, EmbeddedCapability } from "@/shared/types/adapterPolicy";

type AdapterMember = keyof MinerAdapter;

/**
 * What a denied capability does to the adapter. `remove` hides optional members. `reject` replaces
 * required members, which cannot be absent. `unsupported` marks commands as unsupported.
 */
interface DeniedCapability {
  remove?: AdapterMember[];
  reject?: AdapterMember[];
  unsupported?: Array<keyof CommandCapabilities>;
}

const DENIED: Record<EmbeddedCapability, DeniedCapability> = {
  mining: {
    remove: ["startScopedMining", "stopScopedMining"],
    reject: ["startMining", "stopMining"],
    unsupported: ["startStop"],
  },
  identify: { unsupported: ["locate"] },
  powerTarget: { remove: ["setScopedPowerTarget", "clearScopedPowerTarget"], unsupported: ["powerTarget"] },
  plantControls: { remove: ["setContainerControl", "setContainerSetpoint"], unsupported: ["cooling"] },
  plantAlarms: { remove: ["muteContainerAlarm", "resetContainerAlarm"] },
  fanReversal: { remove: ["runDryCoolerFanReversal"] },
  mainBreaker: { remove: ["setMainCircuitBreakerState"] },
  powerFeeds: { remove: ["setPowerFeedState"] },
  moduleVoltage: { remove: ["setModuleFixedVoltage", "clearModuleFixedVoltage"] },
  runIn: { remove: ["startModuleRunIn"] },
};

const HASHBOARD_ACTION_CAPABILITY: Record<HashboardAction, EmbeddedCapability> = {
  start: "mining",
  stop: "mining",
  isolate: "mining",
  clearIsolation: "mining",
  identify: "identify",
  stopIdentify: "identify",
};

/** True when the policy allows the hashboard action. No policy allows every action. */
export const allowsHashboardAction = (policy: AdapterPolicy | undefined, action: HashboardAction) =>
  !policy || policy.allowed.has(HASHBOARD_ACTION_CAPABILITY[action]);

/**
 * Returns a view of `adapter` without the write functions that `policy` denies. ProtoOS hides or
 * disables a control when its adapter method is absent or its command is "unsupported". The host
 * still authorizes each request; the policy only removes controls that would fail.
 */
export const applyAdapterPolicy = (adapter: MinerAdapter, policy: AdapterPolicy): MinerAdapter => {
  const commands: CommandCapabilities = { ...adapter.commands };
  // Each member that the policy changes maps to its replacement value.
  const overrides = new Map<PropertyKey, unknown>([["commands", commands]]);
  // The reversal can outlast the miner proxy timeout. Only Fleet can supply the hosted command.
  overrides.set("runDryCoolerFanReversal", policy.runFanReversal);
  for (const [capability, denied] of Object.entries(DENIED) as Array<[EmbeddedCapability, DeniedCapability]>) {
    if (policy.allowed.has(capability)) continue;
    for (const member of denied.remove ?? []) overrides.set(member, undefined);
    for (const member of denied.reject ?? []) {
      overrides.set(member, () => Promise.reject(new Error(`The "${capability}" function is not allowed.`)));
    }
    for (const command of denied.unsupported ?? []) commands[command] = "unsupported";
  }
  const runHashboardAction = adapter.runHashboardAction;
  if (runHashboardAction) {
    overrides.set("runHashboardAction", ((action, identifiers, params) =>
      allowsHashboardAction(policy, action)
        ? runHashboardAction.call(adapter, action, identifiers, params)
        : Promise.reject(
            new Error(`The hashboard action "${action}" is not allowed.`),
          )) satisfies MinerAdapter["runHashboardAction"]);
  }

  // One bound function per method keeps identities stable for hook dependencies.
  const bound = new Map<PropertyKey, unknown>();
  return new Proxy(adapter, {
    get(target, property) {
      if (overrides.has(property)) return overrides.get(property);
      const value: unknown = Reflect.get(target, property, target);
      if (typeof value !== "function") return value;
      // Methods keep the adapter as `this`, so private state stays on one object.
      if (!bound.has(property)) bound.set(property, value.bind(target));
      return bound.get(property);
    },
  });
};
