import { useCallback, useMemo } from "react";
import { type CommandCallbacks, useMinerCommand } from "./useMinerCommand";

export const useMiningStart = () => {
  const { pending, run } = useMinerCommand();
  const startMining = useCallback(
    (callbacks: CommandCallbacks = {}) => run((adapter, params) => adapter.startMining(params), callbacks),
    [run],
  );

  return useMemo(() => ({ pending, startMining }), [pending, startMining]);
};
