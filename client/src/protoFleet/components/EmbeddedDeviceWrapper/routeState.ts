import type { Container } from "@/protoFleet/api/generated/containers/v1/containers_pb";
import type { MinerStateSnapshot } from "@/protoFleet/api/generated/fleetmanagement/v1/fleetmanagement_pb";
import { getMinerBuildingLabel, getMinerRackLabel, getMinerSiteLabel } from "@/protoFleet/utils/minerPlacement";
import type { MinerMetadata } from "@/shared/types/minerMetadata";

export type SingleMinerMetadata = MinerMetadata;

/** What the embedded view hosts. Selects the default close destination. */
export type EmbeddedDeviceKind = "miner" | "container" | "module";

export type EmbeddedViewRouteState = {
  singleMinerMetadata?: SingleMinerMetadata;
  /** Fleet page (pathname + search) that opened the view; close returns here. */
  returnTo?: string;
  kind?: EmbeddedDeviceKind;
};

const nonEmpty = (value: string | undefined): string | undefined => {
  const normalized = value?.trim();
  return normalized ? normalized : undefined;
};

export const buildSingleMinerMetadata = (miner: MinerStateSnapshot): SingleMinerMetadata => ({
  // Match the miner-list name column (MinerName): the device name, falling back
  // to its identifier — not the model.
  minerName: nonEmpty(miner.name) ?? nonEmpty(miner.deviceIdentifier),
  ipAddress: nonEmpty(miner.ipAddress),
  macAddress: nonEmpty(miner.macAddress),
  firmwareVersion: nonEmpty(miner.firmwareVersion),
  site: nonEmpty(getMinerSiteLabel(miner)),
  building: nonEmpty(getMinerBuildingLabel(miner)),
  rack: nonEmpty(getMinerRackLabel(miner)),
});

export const buildContainerMetadata = (container: Pick<Container, "name" | "site">): SingleMinerMetadata => ({
  minerName: nonEmpty(container.name),
  site: nonEmpty(container.site?.label),
});

/**
 * A return path must stay on this origin: one leading slash, and no second
 * slash or backslash that a URL parser reads as a protocol-relative host.
 */
export const safeReturnTo = (value: unknown): string | undefined =>
  typeof value === "string" && /^\/(?![/\\])/.test(value) && !value.includes("\\") ? value : undefined;

// The protoOS index routes redirect via loaders (loader: () => redirect(...)),
// which run before render and drop navigation state — so the opener's state
// can't ride on location.state into EmbeddedDeviceWrapper. The opener stamps it
// here keyed by device id; the wrapper reads it back.
const visitsByDevice = new Map<string, EmbeddedViewRouteState>();

export const rememberEmbeddedView = (deviceIdentifier: string, state: EmbeddedViewRouteState): void => {
  visitsByDevice.set(deviceIdentifier, state);
};

export const recallEmbeddedView = (deviceIdentifier: string): EmbeddedViewRouteState | undefined =>
  visitsByDevice.get(deviceIdentifier);

export const canOpenEmbeddedMinerView = (miner: MinerStateSnapshot): boolean => miner.embeddedWebViewAvailable;
