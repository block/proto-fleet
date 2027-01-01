import { create } from "@bufbuild/protobuf";
import {
  CustomerImportAction,
  type CustomerImportClientResult,
  type CustomerImportMapping,
  CustomerImportMappingSchema,
  CustomerImportMinerStatus,
  type CustomerImportPlan,
  CustomerImportPlanSchema,
  CustomerImportPoolState,
  type ForemanClient,
  ForemanClientType,
} from "@/protoFleet/api/generated/foremanimport/v1/foremanimport_pb";

// Target values for one Foreman client. A value that starts with
// existingPrefix names a Fleet client account.
export const targetSkip = "skip";
export const targetOwn = "own";
export const targetNew = "new";
export const existingPrefix = "existing:";

export type Targets = Record<string, string>;

/**
 * Returns the target that the import proposes for a Foreman client. The user
 * can change it. A Fleet client that has the same name is used again, thus a
 * second import does not create a second account.
 */
export const defaultTarget = (client: ForemanClient): string => {
  if (client.matchingAccountId) return existingPrefix + client.matchingAccountId;
  return client.type === ForemanClientType.COLO ? targetNew : targetOwn;
};

export const defaultTargets = (clients: ForemanClient[]): Targets =>
  Object.fromEntries(clients.map((client) => [client.id, defaultTarget(client)]));

const mappingFor = (clientId: string, target: string): CustomerImportMapping | null => {
  if (target === targetOwn)
    return create(CustomerImportMappingSchema, {
      foremanClientId: clientId,
      action: CustomerImportAction.OWN_MINERS,
    });
  if (target === targetNew)
    return create(CustomerImportMappingSchema, {
      foremanClientId: clientId,
      action: CustomerImportAction.NEW_CUSTOMER,
    });
  if (target.startsWith(existingPrefix))
    return create(CustomerImportMappingSchema, {
      foremanClientId: clientId,
      action: CustomerImportAction.EXISTING_CUSTOMER,
      childAccountId: target.slice(existingPrefix.length),
    });
  return null;
};

/** Builds the plan for the server. A Foreman client with the target "skip" gets no mapping. */
export const buildPlan = (args: {
  apiKey: string;
  accountId: string;
  clients: ForemanClient[];
  targets: Targets;
  importTags: boolean;
  allowPoolRemoval: boolean;
}): CustomerImportPlan =>
  create(CustomerImportPlanSchema, {
    apiKey: args.apiKey,
    accountId: args.accountId,
    importTags: args.importTags,
    allowPoolRemoval: args.allowPoolRemoval,
    mappings: args.clients
      .map((client) => mappingFor(client.id, args.targets[client.id] ?? targetSkip))
      .filter((mapping): mapping is CustomerImportMapping => mapping !== null),
  });

/** Returns the text for the target column of a result row. */
export const targetLabel = (result: CustomerImportClientResult, applied: boolean): string => {
  if (result.action === CustomerImportAction.OWN_MINERS) return "My own miners";
  if (!result.accountCreated) return result.accountName;
  return applied ? `${result.accountName} (new)` : `${result.accountName} (new client)`;
};

/** Returns the number of miners that the import did not or will not allocate. */
export const notAllocatedCount = (result: CustomerImportClientResult): number =>
  result.minersNotInFleet +
  result.minersOtherCustomer +
  result.minersDuplicate +
  result.minersNotAvailable +
  result.minersFailed;

const plural = (count: number, singular: string, pluralForm: string) =>
  `${count.toLocaleString()} ${count === 1 ? singular : pluralForm}`;

/**
 * Returns one line for each reason why miners of a Foreman client are not
 * allocated. The lines are empty when the import allocates all miners.
 */
export const issueLines = (result: CustomerImportClientResult): string[] => {
  const lines: string[] = [];
  if (result.minersNotInFleet > 0)
    lines.push(`${plural(result.minersNotInFleet, "miner is", "miners are")} not paired in Fleet.`);
  if (result.minersOtherCustomer > 0)
    lines.push(
      `${plural(result.minersOtherCustomer, "miner is", "miners are")} allocated to a different client. The import does not move them.`,
    );
  if (result.minersDuplicate > 0)
    lines.push(
      `${plural(result.minersDuplicate, "miner is", "miners are")} also in a Foreman client earlier in the list.`,
    );
  if (result.minersNotAvailable > 0)
    lines.push(`Fleet cannot allocate ${plural(result.minersNotAvailable, "miner", "miners")} at this time.`);
  if (result.minersFailed > 0)
    lines.push(`The allocation of ${plural(result.minersFailed, "miner", "miners")} failed.`);
  return lines;
};

export interface PoolLine {
  text: string;
  // The line tells the user that miners are held or that Fleet removes pools.
  warning: boolean;
}

/**
 * Returns the line that tells what occurs to the pools of the miners of a
 * Foreman client. Fleet applies the default pool configuration of a client to
 * each miner that the client gets, or removes the pools if the client has
 * none. Returns null when no miner changes its owner.
 */
export const poolLine = (result: CustomerImportClientResult): PoolLine | null => {
  const hasDefault = result.poolState === CustomerImportPoolState.DEFAULT;
  const noDefault = result.poolState === CustomerImportPoolState.NO_DEFAULT;
  if (result.minersHeld > 0) {
    const reason = noDefault
      ? "this client has no default pool configuration"
      : "you cannot read the pool configurations of this client";
    return { text: `${plural(result.minersHeld, "miner is", "miners are")} held because ${reason}.`, warning: true };
  }
  if (result.minersAllocated === 0 || result.poolState === CustomerImportPoolState.UNSPECIFIED) return null;
  if (hasDefault)
    return {
      text: "Fleet applies the default pool configuration of this client to the allocated miners.",
      warning: false,
    };
  return {
    text: noDefault
      ? "Fleet removes the pools from the allocated miners because this client has no default pool configuration."
      : "Fleet removes the pools from the allocated miners if this client has no default pool configuration.",
    warning: true,
  };
};

const statusText: Record<CustomerImportMinerStatus, string> = {
  [CustomerImportMinerStatus.UNSPECIFIED]: "Not allocated",
  [CustomerImportMinerStatus.NOT_IN_FLEET]: "Not paired in Fleet",
  [CustomerImportMinerStatus.OTHER_CUSTOMER]: "Allocated to a different client",
  [CustomerImportMinerStatus.DUPLICATE]: "Also in an earlier Foreman client",
  [CustomerImportMinerStatus.NOT_AVAILABLE]: "Cannot be allocated at this time",
  [CustomerImportMinerStatus.FAILED]: "Allocation failed",
};

export const minerStatusText = (status: CustomerImportMinerStatus, ownerAccountName: string): string =>
  status === CustomerImportMinerStatus.OTHER_CUSTOMER && ownerAccountName
    ? `Allocated to ${ownerAccountName}`
    : statusText[status];

export const clientTypeLabel = (type: ForemanClientType): string => {
  if (type === ForemanClientType.COLO) return "Hosting customer";
  if (type === ForemanClientType.PRIVATE) return "Private";
  return "";
};
