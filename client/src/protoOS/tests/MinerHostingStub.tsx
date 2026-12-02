import { type ReactNode, useMemo } from "react";

import type { MinerAdapter } from "@/protoOS/api/adapters/types";
import MinerHostingContext from "@/protoOS/contexts/MinerHostingContext/MinerHostingContext";
import type { MinerAdapterId } from "@/protoOS/store/contract";

const NO_METADATA = {};

interface MinerHostingStubProps {
  /** The adapter that the content calls. */
  adapter: MinerAdapter;
  adapterId?: MinerAdapterId;
  /** True for a miner that ProtoFleet hosts. */
  fleetHosted?: boolean;
  children: ReactNode;
}

/**
 * Supplies the miner hosting context to a story or a test, with an adapter
 * that is ready. Use it instead of a copy of the context value.
 */
export const MinerHostingStub = ({
  adapter,
  adapterId = "mdk-v2",
  fleetHosted = false,
  children,
}: MinerHostingStubProps) => {
  const value = useMemo(
    () => ({
      adapter,
      resolution: { status: "ready" as const, adapterId, adapter },
      minerRoot: "",
      closeButton: null,
      mode: fleetHosted ? ("fleet" as const) : ("direct" as const),
      metadata: NO_METADATA,
    }),
    [adapter, adapterId, fleetHosted],
  );
  return <MinerHostingContext.Provider value={value}>{children}</MinerHostingContext.Provider>;
};
