import { useCallback } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import {
  buildSingleMinerMetadata,
  canOpenEmbeddedMinerView,
  type EmbeddedViewRouteState,
  rememberEmbeddedView,
} from "./routeState";
import type { MinerStateSnapshot } from "@/protoFleet/api/generated/fleetmanagement/v1/fleetmanagement_pb";

const DEFAULT_SINGLE_MINER_ROUTE = "hashrate";

/**
 * Opens a miner the same way from every entry point (row click, actions menu):
 * the embedded single-miner view when the miner can be proxied, otherwise the
 * miner's own web UI in a new tab. Centralized so the callers can't drift —
 * the embed gate must match what the server proxy can actually serve.
 */
export const useOpenMinerView = () => {
  const navigate = useNavigate();
  const { pathname, search } = useLocation();

  return useCallback(
    (miner: MinerStateSnapshot) => {
      if (canOpenEmbeddedMinerView(miner)) {
        const state: EmbeddedViewRouteState = {
          kind: "miner",
          returnTo: `${pathname}${search}`,
          singleMinerMetadata: buildSingleMinerMetadata(miner),
        };
        rememberEmbeddedView(miner.deviceIdentifier, state);
        navigate(`/miners/${encodeURIComponent(miner.deviceIdentifier)}/${DEFAULT_SINGLE_MINER_ROUTE}`, { state });
        return;
      }
      if (miner.url) {
        window.open(miner.url, "_blank", "noopener,noreferrer");
      }
    },
    [navigate, pathname, search],
  );
};
