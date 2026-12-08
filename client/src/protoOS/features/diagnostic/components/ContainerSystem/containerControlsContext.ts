import { createContext, useContext } from "react";
import type { useContainerControlWrites } from "./useContainerControlWrites";

export type ContainerControlsForm = ReturnType<typeof useContainerControlWrites>;

/**
 * One plant controls form shared by every card on a page, so all writes go through one queue and
 * every card shows the same read. Without a provider, `ContainerSystemControls` runs its own form.
 */
export const ContainerControlsContext = createContext<ContainerControlsForm | undefined>(undefined);
export const useSharedContainerControls = () => useContext(ContainerControlsContext);
