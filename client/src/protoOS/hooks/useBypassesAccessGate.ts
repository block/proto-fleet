import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";

/**
 * True when a miner command must skip the direct-login access gate. The Fleet proxy authenticates fleet-hosted
 * views, and the CT1 MDK v2 API is unauthenticated on the LAN. App never shows the login modal in either case,
 * so a command that waits for `useAccessToken` to grant access never runs.
 */
export const useBypassesAccessGate = () => {
  const { isFleetHosted, resolution } = useMinerHosting();
  return isFleetHosted || (resolution.status === "ready" && resolution.adapterId === "mdk-v2");
};
