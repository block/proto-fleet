import { moduleName } from "./moduleListModel";
import type { HashboardAction } from "@/protoOS/api/adapters/types";
import { asModuleId, type ContainerTopology } from "@/protoOS/store/contract";

export const moduleActions: Array<{ id: HashboardAction; label: string; description: string }> = [
  {
    id: "stop",
    label: "Stop mining",
    description: "Stop mining on these hashboards. Container mining intent stays unchanged.",
  },
  {
    id: "start",
    label: "Start mining",
    description: "Start mining on these hashboards. Container mining intent stays unchanged.",
  },
  { id: "identify", label: "Blink LEDs", description: "Blink the identification LEDs on these hashboards." },
  {
    id: "stopIdentify",
    label: "Stop blinking LEDs",
    description: "Turn off the identification LEDs on these hashboards.",
  },
  {
    id: "isolate",
    label: "Isolate",
    description: "Exclude these hashboards from container start/stop commands and automatic mining control.",
  },
  {
    id: "clearIsolation",
    label: "Remove isolation",
    description: "Return these hashboards to automatic control. They will follow the current container mining intent.",
  },
];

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
