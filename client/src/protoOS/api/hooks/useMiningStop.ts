import { useCallback, useMemo } from "react";
import { type CommandCallbacks, useMinerCommand } from "./useMinerCommand";

export const useMiningStop = () => {
  const { pending, run } = useMinerCommand();
  const stopMining = useCallback(
    (callbacks: CommandCallbacks = {}) => run((adapter, params) => adapter.stopMining(params), callbacks),
    [run],
  );

  return useMemo(() => ({ pending, stopMining }), [pending, stopMining]);
};
