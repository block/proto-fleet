import type { ControllerUpdateMessage } from "./controllerUpdateMessages";
import type { AdapterRequestOptions } from "./types";

/**
 * A controller software release includes the Debian package, release statement, and signature.
 * ProtoOS checks that the three files agree with each other and with the controllers.
 * The controllers verify the signature against their trusted keys when the update starts.
 */
export interface ControllerUpdatePackage {
  deb: File;
  /** The statement's exact bytes, as signed. */
  statement: Uint8Array;
  signature: Uint8Array;
  version: string;
  architecture: string;
  repository: string;
  sha256: string;
  sizeBytes: number;
  minInstalledVersion?: string;
  issuedAt?: string;
}

/** What one controller reports about its own update support. */
export interface ControllerUpdateTarget {
  instanceId: string;
  runningVersion: string;
  architecture: string;
  spoolFreeBytes: number;
  trustedKeyIds: string[];
}

export interface ControllerUpdatePlan {
  /** The controller this page is connected to comes first. */
  controllers: ControllerUpdateTarget[];
  /** Plain-language reasons the update can't start now. Empty when it can. */
  blockers: string[];
  /** Set when a controller reports a rollout in progress. Follow that rollout instead of starting another. */
  activeJobId?: string;
}

/**
 * Where a local update stands. "staging" and "staged" can be discarded. "starting" means Start was sent and its answer
 * is not known yet; "started" means the controllers have the rollout.
 */
export type ControllerUpdateStep = "staging" | "staged" | "starting" | "started";

/**
 * Saved before staging and updated before Start, so a reload can discard an abandoned stage and an uncertain Start is
 * checked by status rather than sent again.
 */
export interface ControllerUpdateRecord {
  jobId: string;
  /** Start's idempotency key. Sending Start again with it returns the existing rollout instead of a second one. */
  idempotencyKey: string;
  targetVersion: string;
  packageName: string;
  instanceIds: string[];
  /** Each instance's manifest fingerprint from staging. Start fails unless every one still matches. */
  fingerprints: Record<string, string>;
  /**
   * What identifies the package to a controller, saved before copying. A controller can accept the start of a copy
   * and its answer be lost, leaving no fingerprint here; Discard asks again with this to learn it.
   */
  release?: ControllerUpdateRelease;
  step: ControllerUpdateStep;
  /** Why the last Start attempt did not start the update. */
  notStarted?: ControllerUpdateMessage;
  /**
   * While "starting": until this time (ms since the epoch) Start may still be in flight, so a status answer without
   * the rollout doesn't yet mean it wasn't created. Absent once the controller refused Start.
   */
  startSettlesAt?: number;
  /**
   * A retry or cancel that status hasn't shown taking effect yet. The same key replays its recorded outcome. `since`
   * is the rollout's `updatedAt` when it was sent: a rollout that changed after that has used the key up.
   */
  pendingAction?: ControllerUpdateAction;
}

/** The statement and signature are base64, so the record can be saved as JSON. */
export interface ControllerUpdateRelease {
  sha256: string;
  sizeBytes: number;
  statement: string;
  signature: string;
}

export const encodeBytes = (bytes: Uint8Array) => {
  let binary = "";
  for (const byte of bytes) binary += String.fromCharCode(byte);
  return btoa(binary);
};
export const decodeBytes = (text: string) => Uint8Array.from(atob(text), (char) => char.charCodeAt(0));

export const releaseOf = (pkg: ControllerUpdatePackage): ControllerUpdateRelease => ({
  sha256: pkg.sha256,
  sizeBytes: pkg.sizeBytes,
  statement: encodeBytes(pkg.statement),
  signature: encodeBytes(pkg.signature),
});

export interface ControllerUpdateAction {
  kind: "retry" | "cancel";
  key: string;
  since?: number;
}

export type ControllerRolloutPhase =
  | "verifying"
  | "stopping"
  | "installing"
  | "migrating"
  | "starting"
  | "succeeded"
  | "failed"
  | "cancelled"
  | "verified"
  | "abandoned"
  | "unknown";

export interface ControllerUpdateProblem {
  code: string;
  message: string;
}

export interface ControllerRolloutInstance {
  instanceId: string;
  /** The update helper's last reported phase, worded for display. */
  phase: string;
  runningVersion?: string;
  lastContact?: Date;
  contactStale: boolean;
  problem?: ControllerUpdateProblem;
}

export interface ControllerRollout {
  jobId: string;
  targetVersion: string;
  fromVersion: string;
  phase: ControllerRolloutPhase;
  /** No more changes will happen to this rollout unless it is retried. */
  ended: boolean;
  actor: string;
  releaseKeyId: string;
  retryable: boolean;
  cancellable: boolean;
  /** When the controller software last changed this rollout, in milliseconds. */
  updatedAt?: number;
  problem?: ControllerUpdateProblem;
  nextStep?: string;
  instances: ControllerRolloutInstance[];
}

export interface ControllerUpdateStatus {
  /** Absent when the controllers have no rollout with that job id (or none at all). */
  rollout?: ControllerRollout;
  /** The maintenance service answered while the controller software was stopped for the update. */
  servedByMaintenance: boolean;
}

/**
 * `code` is the reason the controller software reported, or empty if it gave none.
 * Use the reason only for the message. Unless this is a `ControllerUpdateRefusedError`, the write might have succeeded.
 */
export class ControllerUpdateError extends Error {
  constructor(
    readonly code: string,
    message: string,
  ) {
    super(message);
    this.name = "ControllerUpdateError";
  }
}

/** The controller refused before changing anything. */
export class ControllerUpdateRefusedError extends ControllerUpdateError {
  constructor(code: string, message: string) {
    super(code, message);
    this.name = "ControllerUpdateRefusedError";
  }
}

export interface ControllerUpdate {
  /** Reads the chosen release files, or rejects naming what is missing or inconsistent. */
  readPackage(files: File[], params?: AdapterRequestOptions): Promise<ControllerUpdatePackage>;
  /** Reads both controllers' support. Package checks are added when `pkg` is given. */
  plan(pkg: ControllerUpdatePackage | undefined, params?: AdapterRequestOptions): Promise<ControllerUpdatePlan>;
  /**
   * Copies the package to every controller in the record and returns each one's manifest fingerprint. `onProgress`
   * also reports the fingerprints learned so far, so an interrupted copy can still be discarded.
   */
  stage(
    pkg: ControllerUpdatePackage,
    record: ControllerUpdateRecord,
    onProgress: (percent: number, fingerprints: Record<string, string>) => void,
    params?: AdapterRequestOptions,
  ): Promise<Record<string, string>>;
  /**
   * Removes a staged package that was never started. Rejects when a controller may still hold it: with code
   * `UPDATE_ACTIVE_JOB` when the update has started after all, otherwise with that controller's failure.
   */
  discard(record: ControllerUpdateRecord, params?: AdapterRequestOptions): Promise<void>;
  /** Never retried. Rejects with `ControllerUpdateRefusedError` only when the controller refused before any write. */
  start(record: ControllerUpdateRecord, params?: AdapterRequestOptions): Promise<ControllerRollout>;
  /** With no job id, the active rollout or else the most recent one. */
  status(jobId: string | undefined, params?: AdapterRequestOptions): Promise<ControllerUpdateStatus>;
  retry(jobId: string, idempotencyKey: string, params?: AdapterRequestOptions): Promise<ControllerRollout>;
  cancel(jobId: string, idempotencyKey: string, params?: AdapterRequestOptions): Promise<ControllerRollout>;
}
