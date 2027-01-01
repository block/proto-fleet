import type { Device } from "@/protoFleet/api/generated/pairing/v1/pairing_pb";

export type DiscoveryDevice = Device & {
  retained?: boolean;
  lastSeen?: Date;
  authenticationNeeded?: boolean;
};

export type MinerDiscoveryMode = "onboarding" | "pairing";

export type RemoteDiscoveryReadiness =
  "none" | "noNodes" | "enrollmentIncomplete" | "partialCoverage" | "discoveryNotConfigured" | "checkFailed";
