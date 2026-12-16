import { useLayoutEffect, useRef, useState } from "react";
import { create } from "zustand";
import { shallow } from "zustand/shallow";

import { moduleActions, moduleActionTarget, type ModuleActionTarget } from "./moduleActions";
import { allowsHashboardAction } from "@/protoOS/api/adapters/policy";
import type { HashboardAction, HashboardActionResult } from "@/protoOS/api/adapters/types";
import { useMinerHosting } from "@/protoOS/contexts/MinerHostingContext";
import { MODULE_POOL_TARGET_ERROR, modulePoolTarget } from "@/protoOS/features/poolAssignment/targets";
import { usePoolAssignmentActions } from "@/protoOS/features/poolAssignment/usePoolAssignmentActions";
import { asModuleId, type ContainerTopology, type Topology } from "@/protoOS/store/contract";
import { useAuthRetry } from "@/protoOS/store/hooks/useAuthRetry";
import { beginStoreWrite } from "@/protoOS/store/storeWriteGuard";
import useMinerStore from "@/protoOS/store/useMinerStore";
import type { RowAction } from "@/shared/components/RowActionsMenu";
import { pushToast, removeToast } from "@/shared/features/toaster";
import { withDeadline } from "@/shared/utils/withDeadline";

interface Request {
  action: HashboardAction;
  target: ModuleActionTarget;
  generation: number;
}
export interface ModuleActionOutcome {
  result?: HashboardActionResult;
  error?: string;
  refreshFailed?: boolean;
}

// A confirmed command belongs to the device. The list and details can unmount during the write.
const useModuleCommand = create<{ controller?: AbortController; request?: Request; toastId?: number }>(() => ({}));
useMinerStore.subscribe(
  (state) => state.minerKey || state.connectionGeneration,
  () => {
    const { controller, toastId } = useModuleCommand.getState();
    useModuleCommand.setState({}, true);
    controller?.abort();
    if (toastId !== undefined) removeToast(toastId);
  },
);

const commandLabel = ({ action, target }: Request) => {
  const label = moduleActions.find((item) => item.id === action)!.label;
  const scope = target.names.length === 1 ? target.names[0] : `${target.names.length} modules`;
  return `${label} · ${scope}`;
};

const notifyResult = (request: Request, { result, error, refreshFailed }: ModuleActionOutcome) => {
  const total = request.target.identifiers.length;
  const success = result?.accepted === total && !refreshFailed;
  const message = result ? `Command accepted for ${result.accepted} of ${total} hashboards.` : error;
  const warning = refreshFailed ? " Could not refresh module status." : "";
  return pushToast({
    message: `${commandLabel(request)}. ${message}${warning}`,
    status: success ? "success" : "error",
    ttl: success ? 5_000 : false,
  });
};

const supportsModuleAction = (topology: ContainerTopology, ids: string[], action: HashboardAction) => {
  if (action !== "start" && action !== "stop") return true;
  return ids.every((id) => topology.modules.get(asModuleId(id))?.capabilities.commands.startStop === "supported");
};

const emptyModuleReason = (topology: ContainerTopology, ids: string[]) => {
  const empty = ids.some((id) => {
    const module = topology.modules.get(asModuleId(id));
    return module?.hashboardIds.length === 0 && !module.incompleteHashboardMap;
  });
  if (!empty) return undefined;
  return ids.length === 1 ? "This module has no hashboards." : "A selected module has no hashboards.";
};

export const useModuleActions = (topology?: Topology, detailModuleId?: string) => {
  const hashboards = useMinerStore((state) => state.telemetry.hashboards);
  const { adapter, adapterPolicy } = useMinerHosting();
  const authRetry = useAuthRetry();
  const generation = useMinerStore((state) => state.connectionGeneration);
  const [request, setRequest] = useState<Request>();
  const pending = useModuleCommand((state) => !!state.controller);
  const [outcome, setOutcome] = useState<ModuleActionOutcome>();
  // A history change can replace the module without unmounting the details view.
  if (request && detailModuleId && request.target.moduleIds[0] !== detailModuleId) setRequest(undefined);
  const activeRequest = request?.generation === generation ? request : undefined;
  const visibleRequest = useRef<Request | undefined>(undefined);
  useLayoutEffect(() => {
    visibleRequest.current = activeRequest;
    return () => {
      visibleRequest.current = undefined;
      const current = useModuleCommand.getState();
      if (!activeRequest || current.request !== activeRequest || current.toastId !== undefined) return;
      const toastId = pushToast({
        message: `${commandLabel(activeRequest)}. Waiting for the controller.`,
        status: "loading",
        ttl: false,
      });
      useModuleCommand.setState({ toastId });
    };
  }, [activeRequest]);

  const permitted = moduleActions.filter(({ id }) => allowsHashboardAction(adapterPolicy, id));
  const actionsFor = (ids: string[]): RowAction[] => {
    if (topology?.kind !== "container" || !permitted.length) return [];
    const target = moduleActionTarget(topology, ids);
    const missingBoards = target ? undefined : emptyModuleReason(topology, ids);
    const boardIds = ids.flatMap((id) => topology.modules.get(asModuleId(id))?.hashboardIds ?? []);
    const isolation = boardIds.map((id) => hashboards.get(id)?.isolated);
    const disabledReason = (action: HashboardAction) => {
      if (pending) return "Wait for the current command to finish.";
      if (!adapter?.runHashboardAction) return "This connection does not support module commands.";
      if (!target) return missingBoards ?? "Check the identity and location of each selected hashboard.";
      if (!supportsModuleAction(topology, ids, action)) return "A selected module does not support mining controls.";
      return undefined;
    };
    return permitted
      .filter(({ id }) => {
        if (!boardIds.length) return true;
        // Offer both options if the controller cannot confirm a peer's isolation state.
        if (id === "isolate") return isolation.some((value) => value !== true);
        if (id === "clearIsolation") return isolation.some((value) => value !== false);
        return true;
      })
      .map(({ id, label }) => {
        const reason = disabledReason(id);
        return {
          label,
          testId: `module-action-${id}`,
          disabled: Boolean(reason),
          disabledReason: reason,
          showGroupDivider: id === "start" || id === "stopIdentify",
          onClick: () => {
            if (reason || !target || useModuleCommand.getState().controller) return;
            setOutcome(undefined);
            setRequest({ action: id, target, generation });
          },
        };
      });
  };

  const confirm = async () => {
    if (!activeRequest || !adapter?.runHashboardAction || useModuleCommand.getState().controller) return;
    const { target, action } = activeRequest;
    const targetIsCurrent = () => {
      const { hardware, connectionGeneration } = useMinerStore.getState();
      if (connectionGeneration !== generation) return false;
      const currentTopology = hardware.topology;
      if (currentTopology?.kind !== "container" || !allowsHashboardAction(adapterPolicy, action)) return false;
      const current = moduleActionTarget(currentTopology, target.moduleIds);
      // A module can move to another slot without changing its ID or boards.
      if (!current || !shallow(current.names, target.names) || !shallow(current.identifiers, target.identifiers))
        return false;
      return supportsModuleAction(currentTopology, target.moduleIds, action);
    };
    const changedMessage = "The selected modules changed. Select them again.";
    if (!targetIsCurrent()) {
      setOutcome({ error: changedMessage });
      return;
    }
    const abort = new AbortController();
    const { toastId } = useModuleCommand.getState();
    if (toastId !== undefined) removeToast(toastId);
    useModuleCommand.setState({ controller: abort, request: activeRequest, toastId: undefined });
    const isActive = () => useModuleCommand.getState().controller === abort;
    const isCurrent = () => !abort.signal.aborted && isActive();
    let report: ModuleActionOutcome | undefined;
    const publish = (next: ModuleActionOutcome) => {
      report = next;
      if (visibleRequest.current === activeRequest) setOutcome(next);
    };
    let commandResult: HashboardActionResult | undefined;
    try {
      await withDeadline(
        () =>
          authRetry({
            signal: abort.signal,
            shouldRetry: () => !commandResult && isCurrent() && targetIsCurrent(),
            request: async (params) => {
              if (!isCurrent()) return undefined;
              if (!targetIsCurrent()) throw new Error(changedMessage);
              return adapter.runHashboardAction!(action, target.identifiers, params);
            },
            onSuccess: (result) => {
              if (!isCurrent() || !result) return;
              commandResult = result;
            },
            onError: () => {
              if (isCurrent())
                publish({
                  error:
                    useMinerStore.getState().connectionGeneration === generation && !targetIsCurrent()
                      ? changedMessage
                      : "Could not complete the command. Check module status before trying again.",
                });
            },
          }),
        abort,
        30_000,
      );
      if (!isCurrent()) return;
      if (!commandResult) {
        if (!report) publish({ error: "Could not confirm the command. Check module status before trying again." });
        return;
      }
      const result = commandResult;
      publish({ result });
      // A reopened Fleet view owns its own telemetry, even for the same container.
      if (useMinerStore.getState().connectionGeneration !== generation) return;
      const accept = beginStoreWrite("telemetry:current:hashboard,miner");
      try {
        const telemetry = await withDeadline(
          () => adapter.getCurrentTelemetry(["hashboard", "miner"], { signal: abort.signal }),
          abort,
          15_000,
        );
        if (isCurrent() && accept()) useMinerStore.getState().telemetry.mergeTelemetry(telemetry, accept.requestId);
      } catch {
        if (isActive()) publish({ result, refreshFailed: true });
      }
    } catch {
      if (isActive())
        publish({
          error: "The command timed out and its outcome is unknown. Check module status before trying again.",
        });
    } finally {
      if (isActive()) {
        const progress = useModuleCommand.getState().toastId;
        if (progress !== undefined) removeToast(progress);
        const toastId =
          visibleRequest.current !== activeRequest && report ? notifyResult(activeRequest, report) : undefined;
        useModuleCommand.setState({ toastId }, true);
      }
    }
  };

  return {
    actionsFor,
    available: permitted.length > 0,
    request: activeRequest,
    pending,
    outcome,
    confirm,
    dismiss: () => {
      if (!useModuleCommand.getState().controller) setRequest(undefined);
    },
  };
};

/** The module list, bulk selection and module details share the same menu. */
export const useModuleMenu = (topology?: Topology, detailModuleId?: string) => {
  const actions = useModuleActions(topology, detailModuleId);
  const poolActions = usePoolAssignmentActions();
  const actionsFor = (ids: string[]) => {
    const commands = actions.actionsFor(ids);
    if (!poolActions.available || topology?.kind !== "container") return commands;
    const target = modulePoolTarget(topology, ids);
    const reason = target ? undefined : (emptyModuleReason(topology, ids) ?? MODULE_POOL_TARGET_ERROR);
    return [...commands, ...poolActions.action(target, "module", reason)];
  };
  return { actions, poolActions, actionsFor, canSelect: actions.available || poolActions.available };
};
