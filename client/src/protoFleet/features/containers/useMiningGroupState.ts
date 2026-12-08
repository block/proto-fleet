import { useEffect, useState } from "react";
import { isPermanentMenuError, useMenuRefresh } from "./useMenuRefresh";
import { miningGroupsClient } from "@/protoFleet/api/clients";
import type { GetStateResponse } from "@/protoFleet/api/generated/mininggroups/v1/mininggroups_pb";

// Rows in the same container share requests, but no state survives their unmount.
const subscribers = new Map<string, number>();
const requests = new Map<string, Promise<GetStateResponse>>();
function getState(deviceIdentifier: string) {
  let request = requests.get(deviceIdentifier);
  if (!request) {
    request = miningGroupsClient.getState({ deviceIdentifier }, { timeoutMs: 10_000 }).finally(() => {
      if (requests.get(deviceIdentifier) === request) requests.delete(deviceIdentifier);
    });
    requests.set(deviceIdentifier, request);
  }
  return request;
}

// Load mode before a menu can open, then refresh while its controls are in use.
export function useMiningGroupState(
  deviceIdentifier: string,
  active: boolean,
  enabled = true,
  recoverHiddenMenu = false,
) {
  const key = enabled ? deviceIdentifier : "";
  const [previousKey, setPreviousKey] = useState(key);
  const [state, setState] = useState<GetStateResponse>();
  if (previousKey !== key) {
    setPreviousKey(key);
    setState(undefined);
  }
  useEffect(() => {
    if (!key) return;
    subscribers.set(key, (subscribers.get(key) ?? 0) + 1);
    return () => {
      const remaining = (subscribers.get(key) ?? 1) - 1;
      if (remaining) subscribers.set(key, remaining);
      else {
        subscribers.delete(key);
        requests.delete(key);
      }
    };
  }, [key]);
  useMenuRefresh(`${key}:${active}:${recoverHiddenMenu}`, !!key, async (signal) => {
    try {
      const next = await getState(key);
      if (!signal.aborted) setState(next);
      if (active) return "poll";
      if (recoverHiddenMenu && next.supported && !canEditHashboardPools(next)) return "retry";
    } catch (error) {
      // A failed read retains known mode; execution checks current readiness.
      if (!isPermanentMenuError(error) && (active || (recoverHiddenMenu && !canEditHashboardPools(state))))
        return "retry";
    }
  });
  return { state };
}

export function canEditHashboardPools(state: GetStateResponse | undefined) {
  return !!state?.supported && state.enabled;
}
