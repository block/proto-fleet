/** A write function that a host can allow or deny in the hosted ProtoOS view. */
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
  /** Fleet sends this command through its container service. */
  runFanReversal?: (
    durationMinutes: number,
    options?: { signal?: AbortSignal | null },
  ) => Promise<{ state: "finished" | "stopped" | "unknown"; recoveryRequired?: boolean }>;
}

/** No write function. Use it while the host cannot tell what the caller can do. */
export const READ_ONLY_POLICY: AdapterPolicy = { allowed: new Set() };
