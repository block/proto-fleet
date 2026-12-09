import type { HashboardAction, MinerAdapter } from "./types";
import type { CommandCapabilities } from "@/protoOS/store/contract";

/** A write function that a host can allow or deny in the hosted view. */
export type EmbeddedCapability =
  | "mining"
  | "identify"
  | "powerTarget"
  | "plantControls"
  | "plantAlarms"
  | "fanReversal"
  | "mainBreaker"
  | "powerFeeds"
  | "moduleVoltage"
  | "runIn";

/** The write functions the host allows. Every capability not in `allowed` is removed from the adapter. */
export interface AdapterPolicy {
  allowed: ReadonlySet<EmbeddedCapability>;
}

/** No write function. Use it while the host cannot tell what the caller can do. */
export const READ_ONLY_POLICY: AdapterPolicy = { allowed: new Set() };

type AdapterMember = keyof MinerAdapter;

const REMOVED_MEMBERS: Record<EmbeddedCapability, AdapterMember[]> = {
  mining: ["startScopedMining", "stopScopedMining"],
  identify: [],
  powerTarget: ["setScopedPowerTarget", "clearScopedPowerTarget"],
  plantControls: ["setContainerControl", "setContainerSetpoint"],
  plantAlarms: ["muteContainerAlarm", "resetContainerAlarm"],
  fanReversal: ["runDryCoolerFanReversal"],
  mainBreaker: ["setMainCircuitBreakerState"],
  powerFeeds: ["setPowerFeedState"],
  moduleVoltage: ["setModuleFixedVoltage", "clearModuleFixedVoltage"],
  runIn: ["startModuleRunIn"],
};

// Required adapter members cannot be absent, so a denied capability makes them reject.
const REJECTED_MEMBERS: Partial<Record<EmbeddedCapability, AdapterMember[]>> = {
  mining: ["startMining", "stopMining"],
};

const UNSUPPORTED_COMMANDS: Partial<Record<EmbeddedCapability, Array<keyof CommandCapabilities>>> = {
  mining: ["startStop"],
  identify: ["locate"],
  powerTarget: ["powerTarget"],
  plantControls: ["cooling"],
};

const HASHBOARD_ACTION_CAPABILITY: Record<HashboardAction, EmbeddedCapability> = {
  start: "mining",
  stop: "mining",
  isolate: "mining",
  clearIsolation: "mining",
  identify: "identify",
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
  const denied = (Object.keys(REMOVED_MEMBERS) as EmbeddedCapability[]).filter(
    (capability) => !policy.allowed.has(capability),
  );
  const removed = new Set<PropertyKey>(denied.flatMap((capability) => REMOVED_MEMBERS[capability]));
  const rejected = new Map<PropertyKey, () => Promise<never>>(
    denied.flatMap((capability) =>
      (REJECTED_MEMBERS[capability] ?? []).map(
        (member) => [member, () => Promise.reject(new Error(`The "${capability}" function is not allowed.`))] as const,
      ),
    ),
  );
  const commands: CommandCapabilities = { ...adapter.commands };
  for (const capability of denied) {
    for (const command of UNSUPPORTED_COMMANDS[capability] ?? []) commands[command] = "unsupported";
  }
  const runHashboardAction = adapter.runHashboardAction;
  const allowsAnyAction = (Object.keys(HASHBOARD_ACTION_CAPABILITY) as HashboardAction[]).some((action) =>
    allowsHashboardAction(policy, action),
  );
  const guardedRunHashboardAction: MinerAdapter["runHashboardAction"] =
    runHashboardAction && allowsAnyAction
      ? (action, identifiers, params) =>
          allowsHashboardAction(policy, action)
            ? runHashboardAction.call(adapter, action, identifiers, params)
            : Promise.reject(new Error(`The hashboard action "${action}" is not allowed.`))
      : undefined;

  // One bound function per method keeps identities stable for hook dependencies.
  const bound = new Map<PropertyKey, unknown>();
  return new Proxy(adapter, {
    get(target, property) {
      if (property === "commands") return commands;
      if (property === "runHashboardAction") return guardedRunHashboardAction;
      if (removed.has(property)) return undefined;
      if (rejected.has(property)) return rejected.get(property);
      const value: unknown = Reflect.get(target, property, target);
      if (typeof value !== "function") return value;
      // Methods keep the adapter as `this`, so private state stays on one object.
      if (!bound.has(property)) bound.set(property, value.bind(target));
      return bound.get(property);
    },
    has(target, property) {
      if (property === "runHashboardAction") return guardedRunHashboardAction !== undefined;
      return !removed.has(property) && Reflect.has(target, property);
    },
  });
};
