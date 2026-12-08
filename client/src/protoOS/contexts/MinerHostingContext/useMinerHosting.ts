import { useContext, useMemo } from "react";
import MinerHostingContext from "./MinerHostingContext";

export const useMinerHosting = () => {
  const { adapter, resolution, minerRoot, closeButton, onClose, mode, metadata, adapterPolicy } =
    useContext(MinerHostingContext);

  return useMemo(
    () => ({
      adapter,
      resolution,
      minerRoot,
      closeButton,
      onClose,
      mode,
      metadata,
      adapterPolicy,
      isFleetHosted: mode === "fleet",
    }),
    [adapter, resolution, minerRoot, closeButton, onClose, mode, metadata, adapterPolicy],
  );
};
