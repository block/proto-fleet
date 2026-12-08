import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";

import {
  buildPlan,
  defaultTarget,
  existingPrefix,
  issueLines,
  minerStatusText,
  targetLabel,
  targetNew,
  targetOwn,
  targetSkip,
} from "./plan";
import {
  CustomerImportAction,
  CustomerImportClientResultSchema,
  CustomerImportMinerStatus,
  ForemanClientSchema,
  ForemanClientType,
} from "@/protoFleet/api/generated/foremanimport/v1/foremanimport_pb";

const foremanClient = (id: string, type: ForemanClientType, matchingAccountId = "") =>
  create(ForemanClientSchema, { id, name: `Client ${id}`, type, matchingAccountId });

describe("defaultTarget", () => {
  it("proposes a new client for a hosting customer", () => {
    expect(defaultTarget(foremanClient("1", ForemanClientType.COLO))).toBe(targetNew);
  });

  it("proposes own miners for a private Foreman client", () => {
    expect(defaultTarget(foremanClient("1", ForemanClientType.PRIVATE))).toBe(targetOwn);
  });

  it("proposes the Fleet client that has the same name", () => {
    expect(defaultTarget(foremanClient("1", ForemanClientType.COLO, "account-1"))).toBe(`${existingPrefix}account-1`);
  });
});

describe("buildPlan", () => {
  it("makes one mapping for each Foreman client that is not skipped", () => {
    const clients = ["1", "2", "3", "4"].map((id) => foremanClient(id, ForemanClientType.COLO));

    const plan = buildPlan({
      apiKey: "key",
      accountId: "host",
      clients,
      targets: { "1": targetOwn, "2": targetNew, "3": `${existingPrefix}account-3`, "4": targetSkip },
      importTags: true,
    });

    expect(plan.apiKey).toBe("key");
    expect(plan.accountId).toBe("host");
    expect(plan.importTags).toBe(true);
    expect(plan.mappings.map((m) => [m.foremanClientId, m.action, m.childAccountId])).toEqual([
      ["1", CustomerImportAction.OWN_MINERS, ""],
      ["2", CustomerImportAction.NEW_CUSTOMER, ""],
      ["3", CustomerImportAction.EXISTING_CUSTOMER, "account-3"],
    ]);
  });

  it("skips a Foreman client that has no target", () => {
    const plan = buildPlan({
      apiKey: "key",
      accountId: "host",
      clients: [foremanClient("1", ForemanClientType.COLO)],
      targets: {},
      importTags: false,
    });

    expect(plan.mappings).toEqual([]);
  });
});

describe("result text", () => {
  it("marks an account that the import creates", () => {
    const result = create(CustomerImportClientResultSchema, {
      action: CustomerImportAction.NEW_CUSTOMER,
      accountName: "Acme",
      accountCreated: true,
    });

    expect(targetLabel(result, false)).toBe("Acme (new client)");
    expect(targetLabel(result, true)).toBe("Acme (new)");
  });

  it("gives one line for each reason why miners are not allocated", () => {
    const result = create(CustomerImportClientResultSchema, {
      minersNotInFleet: 2,
      minersOtherCustomer: 1,
      minersFailed: 3,
    });

    expect(issueLines(result)).toEqual([
      "2 miners are not paired in Fleet.",
      "1 miner is allocated to a different client. The import does not move them.",
      "The allocation of 3 miners failed.",
    ]);
  });

  it("gives no line when the import allocates all miners", () => {
    expect(issueLines(create(CustomerImportClientResultSchema, { minersAllocated: 5 }))).toEqual([]);
  });

  it("names the client that has a miner", () => {
    expect(minerStatusText(CustomerImportMinerStatus.OTHER_CUSTOMER, "Beta")).toBe("Allocated to Beta");
    expect(minerStatusText(CustomerImportMinerStatus.NOT_IN_FLEET, "")).toBe("Not paired in Fleet");
  });
});
