// Public surface of the Fleet adapter. A ProtoOS host builds it from a source that reads its own API.
export { FleetAdapter } from "./FleetAdapter";
export type {
  FleetCt1Board,
  FleetCt1ModuleSource,
  FleetCt1ModuleView,
  FleetCt1Psu,
  FleetCt1Slot,
  FleetModuleIssue,
  FleetSource,
} from "./source";
