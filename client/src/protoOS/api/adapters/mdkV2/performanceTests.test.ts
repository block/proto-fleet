import { describe, expect, it } from "vitest";
import { Code, ConnectError, createClient, createRouterTransport, type ServiceImpl } from "@connectrpc/connect";
import type { PerformanceTestTarget } from "../performanceTests";
import { RunInCampaignStatus, type RunInDefinition, RunInService } from "./generated/proto/mdk/v2/runin_pb";
import { createPerformanceTests } from "./performanceTests";

const adapter = (
  handlers: Partial<ServiceImpl<typeof RunInService>>,
  verifyTarget: (target: PerformanceTestTarget) => Promise<void> = async () => {},
) => {
  const transport = createRouterTransport((router) =>
    router.service(RunInService, {
      // Power trials write a summary table even on controllers that only store full result files.
      getRunInCapabilities: () => ({ ownerAwareReads: true, artifactIntegrityMetadata: true, summaryArtifacts: false }),
      ...handlers,
    }),
  );
  return createPerformanceTests(
    createClient(RunInService, transport),
    () => ({ headers: { "X-Frigate-Actor": "proto-os" } }),
    verifyTarget,
  );
};
const signal = new AbortController().signal;
const target = { mac: "02:00:00:00:00:01", serial: "board-a" };
const boardSettings = {
  description: "ProtoOS hashboard performance test",
  boards: { serials: [target.serial] },
  revision: 1n,
};

describe("CT1 hashboard performance tests", () => {
  it("recovers saved settings after a lost start reply and retries with the same key", async () => {
    let saved: RunInDefinition | undefined;
    const keys: string[] = [];
    const service = adapter({
      createRunInDefinition(request, context) {
        expect(context.requestHeader.get("X-Frigate-Actor")).toBe("proto-os");
        saved = request.definition;
        if (!saved) throw new Error("Missing settings");
        saved.id = "definition";
        saved.revision = 1n;
        expect(saved.boards).toMatchObject({ all: false, serials: ["board-a"], moduleIds: [] });
        expect(saved.trials.map((p) => [p.watts, p.duration?.seconds])).toEqual([
          [900, 120n],
          [1100, 120n],
        ]);
        expect(saved.stabilization?.timeout?.seconds).toBe(5400n);
        return { definition: saved };
      },
      listRunInCampaigns: () => ({ campaigns: [] }),
      listRunInDefinitions: () => ({
        definitions: saved ? [saved, { ...boardSettings, id: "other", boards: { serials: ["board-b"] } }] : [],
      }),
      getRunInDefinition(request, context) {
        expect(context.requestHeader.get("X-Frigate-Actor")).toBe("proto-os");
        expect(request.id).toBe(saved?.id);
        return { definition: saved };
      },
      enqueueRunInCampaign(req, context) {
        expect(context.requestHeader.get("X-Frigate-Actor")).toBe("proto-os");
        keys.push(req.idempotencyKey);
        if (keys.length === 1) throw new ConnectError("Reply lost", Code.Unavailable);
        return {
          campaign: {
            id: "same-run",
            definitionId: req.definitionId,
            definition: saved,
            status: RunInCampaignStatus.CANCELED,
          },
        };
      },
    });
    const id = await service.prepare({
      ...target,
      serial: " board-a ",
      watts: [900, 1100],
      minutes: 2,
      temperatures: [30],
    });
    await expect(service.start(id, target)).rejects.toThrow("Reply lost");
    const { prepared } = await service.list("BOARD-A", signal);
    expect(prepared.map((test) => test.id)).toEqual([id]);
    await expect(service.start(prepared[0].id, target)).resolves.toMatchObject({ id: "same-run", state: "Canceled" });
    expect(keys).toEqual([id, id]);
  });

  it.each(["listRunInDefinitions", "listRunInCampaigns"] as const)(
    "shows the upgrade message when %s is unavailable on older firmware",
    async (method) => {
      const service = adapter({
        listRunInDefinitions: () => ({ definitions: [] }),
        [method]: () => {
          throw new ConnectError("unknown method", Code.Unimplemented);
        },
      });
      await expect(service.list(target.serial, signal)).resolves.toEqual({
        runs: [],
        prepared: [],
        startUnavailable: "Update the controller software to start a performance test.",
      });
    },
  );

  it("keeps a temporary history failure retryable", async () => {
    const service = adapter({
      listRunInDefinitions: () => {
        throw new ConnectError("Connection lost", Code.Unavailable);
      },
    });
    await expect(service.list(target.serial, signal)).rejects.toMatchObject({ code: Code.Unavailable });
  });

  it("discards only the selected board's original settings", async () => {
    const deleted: string[] = [];
    const service = adapter({
      getRunInDefinition: () => ({ definition: { ...boardSettings, id: "definition" } }),
      deleteRunInDefinition({ id, expectedRevision }) {
        expect(expectedRevision).toBe(1n);
        deleted.push(id);
        return {};
      },
    });
    await expect(service.discard("definition", "board-b")).rejects.toThrow("saved test changed");
    await service.discard("definition", target.serial);
    expect(deleted).toEqual(["definition"]);
  });

  it("checks the live board before saving settings and again before starting", async () => {
    let enqueued = false;
    let saved = false;
    const service = adapter(
      {
        createRunInDefinition() {
          saved = true;
          return {};
        },
        enqueueRunInCampaign() {
          enqueued = true;
          return {};
        },
      },
      async (selected) => {
        expect(selected).toEqual(target);
        throw new Error("The selected hashboard changed.");
      },
    );

    await expect(service.prepare({ ...target, watts: [900], temperatures: [], minutes: 1 })).rejects.toThrow(
      "selected hashboard changed",
    );
    expect(saved).toBe(false);
    await expect(service.start("definition", target)).rejects.toThrow("The selected hashboard changed.");
    expect(enqueued).toBe(false);
  });

  it.each([
    { ...boardSettings, revision: 2n },
    { ...boardSettings, boards: { serials: ["board-b"] } },
  ])("rejects changes to a test after listing it", async (settings) => {
    let enqueued = false;
    const definition = { ...boardSettings, id: "definition" };
    const service = adapter({
      listRunInDefinitions: () => ({ definitions: [definition] }),
      listRunInCampaigns: () => ({ campaigns: [] }),
      getRunInDefinition: () => ({ definition: { ...definition, ...settings } }),
      enqueueRunInCampaign() {
        enqueued = true;
        return {};
      },
    });

    expect((await service.list(target.serial, signal)).prepared.map((test) => test.id)).toEqual([definition.id]);
    await expect(service.start(definition.id, target)).rejects.toThrow("The saved test changed");
    expect(enqueued).toBe(false);
  });

  it("counts each inlet stabilization timeout toward the controller's 30-day limit", async () => {
    let prepares = 0;
    const service = adapter({
      createRunInDefinition() {
        prepares++;
        return { definition: { id: "definition" } };
      },
    });
    const settings = { ...target, watts: [900], temperatures: [25, 30, 35, 40, 45] };
    await expect(service.prepare({ ...settings, minutes: 8551 })).rejects.toThrow("30 days");
    await expect(service.prepare({ ...settings, minutes: 8550 })).resolves.toBe("definition");
    expect(prepares).toBe(1);
  });

  it.each(["unimplemented", "no owner-aware reads", "no artifact integrity metadata"])(
    "blocks prepare and start with %s while keeping history and cancel available",
    async (missingCapability) => {
      const mutations: string[] = [];
      const definition = { ...boardSettings, id: "definition" };
      const service = adapter({
        getRunInCapabilities() {
          if (missingCapability === "unimplemented") throw new ConnectError("Unknown method", Code.Unimplemented);
          return {
            ownerAwareReads: missingCapability !== "no owner-aware reads",
            artifactIntegrityMetadata: missingCapability !== "no artifact integrity metadata",
          };
        },
        listRunInDefinitions: () => ({ definitions: [definition] }),
        listRunInCampaigns: () => ({ campaigns: [{ id: "run", definitionId: definition.id, definition }] }),
        createRunInDefinition() {
          mutations.push("prepare");
          return {};
        },
        getRunInDefinition: () => ({ definition }),
        enqueueRunInCampaign() {
          mutations.push("enqueue");
          return {};
        },
        cancelRunInCampaign({ id }) {
          mutations.push(`cancel ${id}`);
          return {};
        },
      });
      const result = await service.list(target.serial, signal);
      expect(result.runs.map((run) => run.id)).toEqual(["run"]);
      expect(result.startUnavailable).toContain("Update the controller software");
      await expect(service.prepare({ ...target, watts: [900], temperatures: [], minutes: 5 })).rejects.toThrow(
        "Update the controller software",
      );
      await expect(service.start(definition.id, target)).rejects.toThrow("Update the controller software");
      await service.cancel("run");
      expect(mutations).toEqual(["cancel run"]);
    },
  );

  it("reads campaigns after definitions to avoid offering a test that just started", async () => {
    let started = false;
    const definition = { ...boardSettings, id: "definition" };
    const service = adapter({
      async listRunInDefinitions() {
        await Promise.resolve();
        started = true;
        return { definitions: [definition] };
      },
      listRunInCampaigns() {
        return {
          campaigns: started
            ? [{ id: "run", definitionId: definition.id, definition, status: RunInCampaignStatus.QUEUED }]
            : [],
        };
      },
    });
    const result = await service.list(target.serial, signal);
    expect(result.runs.map((d) => d.id)).toEqual(["run"]);
    expect(result.prepared).toEqual([]);
  });

  it("excludes older settings when the controller history is full", async () => {
    const service = adapter({
      listRunInCampaigns: () => ({
        campaigns: Array.from({ length: 1000 }, () => ({
          status: RunInCampaignStatus.COMPLETED,
          requestedAt: { seconds: 2n, nanos: 100 },
        })),
      }),
      listRunInDefinitions: () => ({
        definitions: [
          { ...boardSettings, id: "older", createdAt: { seconds: 1n } },
          { ...boardSettings, id: "recent", createdAt: { seconds: 2n, nanos: 200 } },
          { ...boardSettings, id: "edited", revision: 2n, createdAt: { seconds: 3n } },
        ],
      }),
    });
    const history = await service.list(target.serial, signal);
    expect(history.historyAtLimit).toBe(true);
    expect(history.prepared.map((d) => d.id)).toEqual(["recent"]);
  });

  it("reads status for one campaign and checks its ID and board", async () => {
    const definition = { ...boardSettings, id: "definition" };
    const requests: string[] = [];
    const service = adapter({
      getRunInCampaign({ id }, context) {
        expect(context.requestHeader.get("X-Frigate-Actor")).toBe("proto-os");
        requests.push(id);
        return {
          campaign: {
            id: "run",
            definitionId: definition.id,
            definition,
            phase: "TRIAL 2/3",
            warning: "Inlet did not converge.",
            status: RunInCampaignStatus.RUNNING,
          },
        };
      },
    });
    await expect(service.getRun("BOARD-A", "run", signal)).resolves.toMatchObject({
      id: "run",
      active: true,
      state: "Running",
      progress: "trial 2/3 · Inlet did not converge.",
    });
    await expect(service.getRun("board-b", "run", signal)).rejects.toThrow("did not return a test for this hashboard");
    await expect(service.getRun(target.serial, "other-run", signal)).rejects.toThrow(
      "did not return a test for this hashboard",
    );
    expect(requests).toEqual(["run", "run", "other-run"]);
  });

  it("reads all power trials and reports status beside partial retained measurements", async () => {
    const definition = { ...boardSettings, id: "definition", temperaturesC: [30, 35], trials: [{ watts: 900 }] };
    const service = adapter({
      listRunInDefinitions: () => ({ definitions: [definition] }),
      listRunInCampaigns: () => ({ campaigns: [{ id: "run", definitionId: definition.id, definition }] }),
      listRunInCampaignExecutions: ({ offset }) => {
        const shared = { campaignId: "run", serverId: "ct1-b", artifactState: "READY" };
        return {
          offset,
          total: 3,
          executions:
            offset === 0
              ? [
                  { ...shared, taskId: "conditioning", phaseKind: "CONDITIONING" },
                  { ...shared, taskId: "first", phaseKind: "POWER_TRIAL", state: "COMPLETED" },
                ]
              : [{ ...shared, taskId: "second", phaseKind: "POWER_TRIAL", state: "CANCELED", temperatureIndex: 1 }],
        };
      },
    });
    const { runs } = await service.list(target.serial, signal);
    expect(await service.points(runs[0], signal)).toMatchObject([
      { taskId: "first", serverId: "ct1-b", ready: true, targetWatts: 900, targetC: 30, state: "" },
      { taskId: "second", serverId: "ct1-b", ready: true, targetWatts: 900, targetC: 35, state: "Point canceled." },
    ]);
  });

  it.each([
    { label: "excessive total", totals: [2147483647], rows: 1, reads: 1, error: "too large" },
    { label: "negative total", totals: [-1], rows: 0, reads: 1, error: "incomplete result list" },
    { label: "oversized page", totals: [501], rows: 501, reads: 1, error: "incomplete result list" },
    { label: "changing total", totals: [2, 3], rows: 1, reads: 2, error: "incomplete result list" },
    { label: "too many short pages", totals: [100], rows: 1, reads: 16, error: "too many result pages" },
  ])("stops reading results with $label", async ({ totals, rows, reads, error }) => {
    let calls = 0;
    const definition = { ...boardSettings, id: "definition" };
    const service = adapter({
      getRunInCampaign: () => ({ campaign: { id: "run", definition } }),
      listRunInCampaignExecutions: ({ offset }) => ({
        offset,
        total: totals[Math.min(calls++, totals.length - 1)],
        executions: Array.from({ length: rows }, () => ({ campaignId: "run" })),
      }),
    });
    const run = await service.getRun(target.serial, "run", signal);
    await expect(service.points(run, signal)).rejects.toThrow(error);
    expect(calls).toBe(reads);
  });

  it("stops a result download that only returns tiny chunks", async () => {
    let calls = 0;
    const service = adapter({
      readHashboardRunInResultChunk() {
        calls++;
        return { taskId: "task", serverId: "ct1-b", totalSize: 100n, data: new Uint8Array(1) };
      },
    });
    await expect(
      service.read(
        { taskId: "task", serverId: "ct1-b", ready: true, size: 100, databaseSize: 8192, digest: "", state: "" },
        signal,
      ),
    ).rejects.toThrow("too many result chunks");
    expect(calls).toBe(4);
  });

  it("rejects a corrupt retained file before opening the measurements", async () => {
    const service = adapter({
      readHashboardRunInResultChunk(request) {
        expect(request).toMatchObject({ taskId: "task", serverId: "ct1-b", offset: 0n, maxBytes: 2 });
        return { taskId: "task", serverId: "ct1-b", totalSize: 2n, data: new Uint8Array([1, 2]), done: true };
      },
    });
    await expect(
      service.read(
        { taskId: "task", serverId: "ct1-b", ready: true, size: 2, databaseSize: 20, digest: "bad", state: "" },
        signal,
      ),
    ).rejects.toThrow("integrity check");
  });
});
