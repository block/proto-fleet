import { moduleName } from "./moduleListModel";
import type { HashboardAction } from "@/protoOS/api/adapters/types";
import { asModuleId, type ContainerTopology } from "@/protoOS/store/contract";
import { countLabel } from "@/shared/utils/countLabel";

export interface ModuleAction {
  id: HashboardAction;
  label: string;
  description: string;
  progress: string;
  success: string;
}

export const moduleActions: ModuleAction[] = [
  {
    id: "stop",
    label: "Stop mining",
    description: "The hashboards will stop mining. The container’s mining setting stays the same.",
    progress: "Stopping mining",
    success: "The controller accepted the request to stop mining",
  },
  {
    id: "start",
    label: "Start mining",
    description: "The hashboards will start mining. The container’s mining setting stays the same.",
    progress: "Starting mining",
    success: "The controller accepted the request to start mining",
  },
  {
    id: "identify",
    label: "Blink LEDs",
    description: "Blink the identification LEDs on each hashboard.",
    progress: "Turning on the identification LEDs",
    success: "The identification LEDs are blinking",
  },
  {
    id: "stopIdentify",
    label: "Stop blinking LEDs",
    description: "Turn off the identification LEDs on each hashboard.",
    progress: "Turning off the identification LEDs",
    success: "Turned off the identification LEDs",
  },
  {
    id: "isolate",
    label: "Isolate",
    description: "The hashboards will ignore container start and stop commands and automatic mining controls.",
    progress: "Isolating",
    success: "Isolated",
  },
  {
    id: "clearIsolation",
    label: "Remove isolation",
    description: "The hashboards will follow the container’s current mining setting and automatic controls.",
    progress: "Removing isolation",
    success: "Removed isolation",
  },
];

export function moduleActionText(action: ModuleAction, moduleCount?: number) {
  let scope = "";
  if (moduleCount !== undefined) {
    const modules = countLabel(moduleCount, "module");
    if (action.id === "isolate") scope = ` ${modules}`;
    else if (action.id === "clearIsolation") scope = ` from ${modules}`;
    else scope = ` on ${modules}`;
  }
  const toastScope = !scope && action.id === "isolate" ? " hashboards" : scope;
  return {
    title: action.label + scope,
    progress: action.progress + toastScope,
    success: action.success + toastScope,
  };
}

export interface ModuleActionTarget {
  moduleIds: string[];
  names: string[];
  identifiers: string[];
}

export const moduleActionTarget = (topology: ContainerTopology, ids: string[]): ModuleActionTarget | undefined => {
  if (!ids.length) return undefined;
  const moduleIds = [...new Set(ids)];
  const names: string[] = [];
  const identifiers = new Set<string>();
  for (const id of moduleIds) {
    const module = topology.modules.get(asModuleId(id));
    if (!module?.hashboardIds.length || module.incompleteHashboardMap) return undefined;
    names.push(moduleName(module, module.tankId ? topology.tanks.get(module.tankId) : undefined));
    for (const boardId of module.hashboardIds) {
      const board = topology.hashboards.get(boardId);
      if (!board || board.moduleId !== module.id || board.identity.kind === "unknown" || !board.identity.value.trim())
        return undefined;
      identifiers.add(board.identity.value.trim());
    }
  }
  return { moduleIds, names, identifiers: [...identifiers].sort() };
};
