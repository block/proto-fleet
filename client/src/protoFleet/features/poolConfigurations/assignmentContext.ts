import { createContext, useContext } from "react";
import type {
  EquipmentAssignment,
  ReportedPool,
} from "@/protoFleet/api/generated/poolconfigurations/v1/poolconfigurations_pb";

type DisplayAssignment = EquipmentAssignment & { primaryPool?: Pick<ReportedPool, "url" | "username"> };

type AssignmentContext = {
  byIdentifier: Map<string, DisplayAssignment>;
  byId: Map<string, DisplayAssignment>;
  boards?: DisplayAssignment[];
  readable: boolean;
  refresh: () => void;
  loadedAt?: number;
  loading: boolean;
  error: string | null;
};
export const PoolAssignmentsContext = createContext<AssignmentContext | null>(null);
export const useSavedPoolAssignments = () => useContext(PoolAssignmentsContext);
