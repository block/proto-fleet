import { ColTitles } from "@/shared/components/List/types";

export const MINERS_PAGE_SIZE = 50;

export const minerCols = {
  name: "name",
  workerName: "workerName",
  poolConfiguration: "poolConfiguration",
  assignedAccount: "assignedAccount",
  model: "model",
  macAddress: "macAddress",
  serialNumber: "serialNumber",
  ipAddress: "ipAddress",
  status: "status",
  issues: "issues",
  hashrate: "hashrate",
  efficiency: "efficiency",
  powerUsage: "powerUsage",
  temperature: "temperature",
  firmware: "firmware",
  groups: "groups",
  site: "site",
  building: "building",
  rack: "rack",
} as const;

export type MinerColumn = (typeof minerCols)[keyof typeof minerCols];

export const minerColTitles: ColTitles<MinerColumn> = {
  name: "Name",
  workerName: "Worker name",
  poolConfiguration: "Pool configuration",
  assignedAccount: "Allocated to",
  model: "Model",
  macAddress: "MAC address",
  serialNumber: "Serial number",
  ipAddress: "IP address",
  status: "Status",
  issues: "Issues",
  hashrate: "Hashrate",
  efficiency: "Efficiency",
  powerUsage: "Power",
  temperature: "Temp",
  firmware: "Firmware",
  groups: "Groups",
  site: "Site",
  building: "Building",
  rack: "Rack",
};

export const deviceStatusFilterStates = {
  hashing: "hashing",
  offline: "offline",
  sleeping: "sleeping",
  needsAttention: "needsAttention",
};

export type DeviceStatusFilterState = (typeof deviceStatusFilterStates)[keyof typeof deviceStatusFilterStates];

export const minerTypes = {
  protoRig: "proto",
  bitmain: "bitmain",
};

export const componentIssues = {
  controlBoard: "control-board",
  fans: "fans",
  hashBoards: "hash-boards",
  psu: "psu",
};

export const miningColumnWidths = {
  name: "w-[208px] max-w-[208px]",
  model: "w-[176px]",
  poolConfiguration: "w-[208px]",
  status: "w-[200px]",
  hashrate: "w-[80px]",
  efficiency: "w-[80px]",
  powerUsage: "w-[80px]",
  temperature: "w-[80px]",
  site: "w-[160px]",
} as const;
