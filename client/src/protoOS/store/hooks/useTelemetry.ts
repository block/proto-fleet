import { useMemo } from "react";

import { ROOT_MODULE_KEY } from "../contract";
import type { FanTelemetry, HashboardTelemetry } from "../contract";
import useMinerStore from "../useMinerStore";
import { getHashboardId } from "../utils/entityIds";

export const useHashboardTelemetry = (serial: string): HashboardTelemetry | undefined =>
  useMinerStore((state) => state.telemetry.hashboards.get(getHashboardId(serial)));
export const useFansTelemetry = (): FanTelemetry[] => {
  const values = useMinerStore((state) => state.telemetry.fans);
  return useMemo(() => [...values.values()], [values]);
};
export const useCoolingMode = () => useMinerStore((state) => state.telemetry.coolingModeByOwner.get(ROOT_MODULE_KEY));
