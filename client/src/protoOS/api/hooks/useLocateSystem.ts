import { useCallback } from "react";
import { type CommandCallbacks, useMinerCommand } from "./useMinerCommand";

interface UseLocateSystemParams extends CommandCallbacks {
  enable?: boolean;
  ledOnTime?: number;
}

export const useLocateSystem = () => {
  const { pending, run } = useMinerCommand();
  const locateSystem = useCallback(
    ({ enable, ledOnTime, onError, onSuccess }: UseLocateSystemParams) =>
      run((adapter, params) => adapter.locateSystem({ enable, ledOnTime }, params), { onError, onSuccess }),
    [run],
  );

  return { pending, locateSystem };
};
