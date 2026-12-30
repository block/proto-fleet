import { durationFromMs, type Timestamp, timestampDate } from "@bufbuild/protobuf/wkt";
import { type Client, Code, ConnectError } from "@connectrpc/connect";
import {
  INLET_TARGET_CELSIUS,
  isValidTarget,
  isValidTestDuration,
  type PerformancePoint,
  type PerformanceTest,
  type PerformanceTests,
  type PerformanceTestTarget,
  POWER_TARGET_WATTS,
  targetCountError,
} from "../performanceTests";
import type { AdapterRequestOptions } from "../types";
import { createSha256 } from "./firmwareDigest";
import {
  type RunInCampaign,
  type RunInCampaignExecution,
  RunInCampaignStatus,
  type RunInDefinition,
  type RunInService,
} from "./generated/proto/mdk/v2/runin_pb";

import { readSummaryInWorker } from "./readSummaryInWorker";
import { newUUID } from "@/shared/utils/uuid";

const DESCRIPTION = "ProtoOS hashboard performance test";
const HISTORY_LIMIT = 1000;
const EXECUTION_PAGE_SIZE = 500;
// Allow the 1,024 requested points plus conditioning and repeated attempts.
const MAX_EXECUTION_PAGES = 16;
const MAX_EXECUTION_ROWS = MAX_EXECUTION_PAGES * EXECUTION_PAGE_SIZE;
const RESULT_LIST_TIMEOUT_MS = 60000;
const RESULT_DOWNLOAD_TIMEOUT_MS = 120000;
const ORIGINAL_DEFINITION_REVISION = 1n;
const MAX_CAMPAIGN_MINUTES = 30 * 24 * 60;
const STABILIZATION_TIMEOUT_MINUTES = 90;
const CHUNK_BYTES = 1024 * 1024;
const MAX_COMPRESSED_BYTES = 32 * CHUNK_BYTES;
const MAX_DATABASE_BYTES = 96 * CHUNK_BYTES;
const UPGRADE_MESSAGE = "Update the controller software to start a performance test.";

const runStates: Record<RunInCampaignStatus, string> = {
  [RunInCampaignStatus.UNSPECIFIED]: "Unknown",
  [RunInCampaignStatus.QUEUED]: "Queued",
  [RunInCampaignStatus.RUNNING]: "Running",
  [RunInCampaignStatus.COMPLETED]: "Complete",
  [RunInCampaignStatus.COMPLETED_WITH_WARNINGS]: "Complete with warnings",
  [RunInCampaignStatus.FAILED]: "Failed",
  [RunInCampaignStatus.CANCELED]: "Canceled",
};

const forBoard = ({ description, boards }: RunInDefinition, serial: string) =>
  description === DESCRIPTION &&
  boards !== undefined &&
  !boards.all &&
  boards.moduleIds.length === 0 &&
  boards.serials.length === 1 &&
  boards.serials[0].toLowerCase() === serial.trim().toLowerCase();

const isAfter = (a: Timestamp, b: Timestamp) => a.seconds > b.seconds || (a.seconds === b.seconds && a.nanos > b.nanos);

const isActive = (status: RunInCampaignStatus) =>
  status === RunInCampaignStatus.QUEUED || status === RunInCampaignStatus.RUNNING;

function readRun(run: RunInCampaign, serial: string): PerformanceTest | undefined {
  const { definition } = run;
  if (!run.id || !definition || !forBoard(definition, serial)) return undefined;
  const phase = run.status === RunInCampaignStatus.RUNNING ? run.phase.replace(/_/g, " ").toLowerCase() : "";
  return {
    id: run.id,
    definitionId: run.definitionId,
    name: run.definitionName,
    state: runStates[run.status] ?? "Unknown",
    progress: [phase, run.reason || run.warning].filter(Boolean).join(" · "),
    active: isActive(run.status),
    cancelRequested: run.cancelRequested,
    requestedAt: run.requestedAt && timestampDate(run.requestedAt),
    watts: definition.trials.map((trial) => trial.watts),
    temperatures: definition.temperaturesC,
  };
}

function describePoint({ artifactState, terminalReason, state }: RunInCampaignExecution) {
  if (artifactState === "EXPIRED") return "Result expired.";
  if (terminalReason) return terminalReason;
  if (state === "FAILED") return "Point failed.";
  if (state === "CANCELED") return "Point canceled.";
  if (state === "COMPLETED_WITH_WARNINGS") return "Point completed with warnings.";
  return artifactState === "READY" ? "" : "No measurements available.";
}

function describeSettings({ trials, temperaturesC }: RunInDefinition) {
  const parts = [trials.map((trial) => trial.watts).join(", ") + " W"];
  if (temperaturesC.length) parts.push(temperaturesC.join(", ") + " °C");
  const duration = trials[0]?.duration;
  if (duration) parts.push(Number(duration.seconds) / 60 + " min per point");
  return parts.join(" · ");
}

export function createPerformanceTests(
  client: Client<typeof RunInService>,
  decorate: (p: AdapterRequestOptions) => AdapterRequestOptions,
  verifyTarget: (target: PerformanceTestTarget) => Promise<void>,
): PerformanceTests {
  const options = (signal?: AbortSignal) => ({ headers: decorate({}).headers, signal, timeoutMs: 15000 });
  const getStartUnavailable = async (signal?: AbortSignal) => {
    try {
      const capabilities = await client.getRunInCapabilities({}, options(signal));
      if (capabilities.ownerAwareReads && capabilities.artifactIntegrityMetadata) return undefined;
      return UPGRADE_MESSAGE;
    } catch (error) {
      const { code } = ConnectError.from(error);
      if (code === Code.Unimplemented) return UPGRADE_MESSAGE;
      if (code === Code.Unauthenticated || code === Code.PermissionDenied)
        return "The controller did not authorize the performance test check.";
      return "Could not check performance test support. Try again.";
    }
  };
  const requireSupport = async () => {
    const unavailable = await getStartUnavailable();
    if (unavailable) throw new Error(unavailable);
  };
  const checkDefinition = async (id: string, serial: string) => {
    const { definition } = await client.getRunInDefinition({ id }, options());
    if (definition?.id !== id || definition.revision !== ORIGINAL_DEFINITION_REVISION || !forBoard(definition, serial))
      throw new Error("The saved test changed. Review your settings and start a new test.");
  };
  return {
    async list(serial, signal) {
      const startUnavailable = getStartUnavailable(signal);
      let definitions: RunInDefinition[];
      let campaigns: RunInCampaign[];
      try {
        ({ definitions } = await client.listRunInDefinitions({}, options(signal)));
        // Read campaigns second so an already-started test cannot appear ready.
        ({ campaigns } = await client.listRunInCampaigns({ limit: HISTORY_LIMIT }, options(signal)));
      } catch (error) {
        if (ConnectError.from(error).code === Code.Unimplemented)
          return { runs: [], prepared: [], startUnavailable: UPGRADE_MESSAGE };
        throw error;
      }
      const runs: PerformanceTest[] = [];
      for (const campaign of campaigns) {
        const run = readRun(campaign, serial);
        if (run) runs.push(run);
      }
      const started = new Set(campaigns.map((run) => run.definitionId));
      // Active tests come first, then the newest finished tests. Older definitions
      // can already have a run outside this controller-wide history window.
      const last = campaigns[campaigns.length - 1];
      const oldestFinishedAt = last && !isActive(last.status) ? last.requestedAt : undefined;
      const completeHistory = campaigns.length < HISTORY_LIMIT;
      const prepared = definitions
        .filter((d) => d.revision === ORIGINAL_DEFINITION_REVISION && forBoard(d, serial) && !started.has(d.id))
        .filter((d) => completeHistory || (oldestFinishedAt && d.createdAt && isAfter(d.createdAt, oldestFinishedAt)))
        .map((d) => ({
          id: d.id,
          changesCooling: d.temperaturesC.length > 0,
          name: describeSettings(d),
        }));
      return { runs, prepared, historyAtLimit: !completeHistory, startUnavailable: await startUnavailable };
    },
    async getRun(serial, id, signal) {
      const { campaign } = await client.getRunInCampaign({ id }, options(signal));
      const run = campaign ? readRun(campaign, serial) : undefined;
      if (!run || run.id !== id) throw new Error("The controller did not return a test for this hashboard.");
      return run;
    },
    async prepare({ mac, serial, watts, temperatures, minutes }) {
      const boardSerial = serial.trim();
      const points = watts.length * Math.max(1, temperatures.length);
      const countError = targetCountError(watts, temperatures);
      if (countError) throw new Error(countError.message);
      if (
        !boardSerial ||
        !watts.length ||
        watts.some((w) => !isValidTarget(w, POWER_TARGET_WATTS)) ||
        temperatures.some((t) => !isValidTarget(t, INLET_TARGET_CELSIUS)) ||
        !isValidTestDuration(minutes)
      ) {
        throw new Error("Check the test settings.");
      }
      if (points * minutes + temperatures.length * STABILIZATION_TIMEOUT_MINUTES > MAX_CAMPAIGN_MINUTES) {
        throw new Error("Use fewer points or shorter measurements. A test can take up to 30 days, including cooling.");
      }
      await requireSupport();
      await verifyTarget({ mac, serial: boardSerial });
      const { definition } = await client.createRunInDefinition(
        {
          definition: {
            name: `ProtoOS performance test ${newUUID()}`,
            description: DESCRIPTION,
            boards: { serials: [boardSerial] },
            temperaturesC: temperatures,
            ...(temperatures.length && {
              stabilization: { timeout: durationFromMs(STABILIZATION_TIMEOUT_MINUTES * 60000) },
            }),
            trials: watts.map((w) => ({ watts: w, duration: durationFromMs(minutes * 60000) })),
          },
        },
        options(),
      );
      if (!definition?.id) throw new Error("The controller did not return a test ID.");
      return definition.id;
    },
    async discard(id, serial) {
      try {
        await checkDefinition(id, serial);
        await client.deleteRunInDefinition({ id, expectedRevision: ORIGINAL_DEFINITION_REVISION }, options());
      } catch (error) {
        if (ConnectError.from(error).code !== Code.NotFound) throw error;
      }
    },
    async start(definitionId, target) {
      await requireSupport();
      await verifyTarget(target);
      await checkDefinition(definitionId, target.serial);
      // The controller deduplicates this key even if the first reply was lost.
      const { campaign } = await client.enqueueRunInCampaign({ definitionId, idempotencyKey: definitionId }, options());
      const run = campaign && readRun(campaign, target.serial);
      if (!run || run.definitionId !== definitionId) throw new Error("The controller did not confirm the test.");
      return run;
    },
    async cancel(id) {
      await client.cancelRunInCampaign({ id }, options());
    },
    async points(run, signal) {
      const readSignal = AbortSignal.any([signal, AbortSignal.timeout(RESULT_LIST_TIMEOUT_MS)]);
      const points: PerformancePoint[] = [];
      let offset = 0;
      let total: number | undefined;
      for (let pageNumber = 0; pageNumber < MAX_EXECUTION_PAGES; pageNumber++) {
        readSignal.throwIfAborted();
        const page = await client.listRunInCampaignExecutions(
          { campaignId: run.id, limit: EXECUTION_PAGE_SIZE, offset },
          options(readSignal),
        );
        if (page.total > MAX_EXECUTION_ROWS) throw new Error("This result list is too large to open in the browser.");
        total ??= page.total;
        if (
          page.total < 0 ||
          page.total !== total ||
          page.executions.length > EXECUTION_PAGE_SIZE ||
          page.offset !== offset ||
          offset + page.executions.length > page.total ||
          (!page.executions.length && offset < page.total) ||
          page.executions.some((row) => row.campaignId !== run.id)
        )
          throw new Error("The controller returned an incomplete result list.");
        for (const row of page.executions) {
          if (row.phaseKind !== "POWER_TRIAL") continue;
          points.push({
            taskId: row.taskId,
            serverId: row.serverId,
            targetWatts: run.watts[row.workloadIndex],
            targetC: run.temperatures[row.temperatureIndex],
            state: describePoint(row),
            ready: row.artifactState === "READY",
            size: Number(row.artifactCompressedSize),
            databaseSize: Number(row.artifactUncompressedSize),
            digest: row.artifactSha256,
          });
        }
        offset += page.executions.length;
        readSignal.throwIfAborted();
        if (offset >= page.total) return points;
      }
      throw new Error("The controller returned too many result pages.");
    },
    async read(point, signal) {
      if (!point.ready || !point.taskId || !point.serverId || point.size <= 0 || point.databaseSize <= 0)
        throw new Error("The controller has no retained measurements for this point.");
      if (point.size > MAX_COMPRESSED_BYTES || point.databaseSize > MAX_DATABASE_BYTES)
        throw new Error("This result is too large to open in the browser.");
      const bytes = new Uint8Array(point.size);
      const hash = createSha256();
      const downloadSignal = AbortSignal.any([signal, AbortSignal.timeout(RESULT_DOWNLOAD_TIMEOUT_MS)]);
      let chunks = 0;
      for (let offset = 0; offset < bytes.length;) {
        downloadSignal.throwIfAborted();
        // Allow smaller chunks while bounding requests for a stalled transfer.
        if (++chunks > 4 * Math.ceil(bytes.length / CHUNK_BYTES))
          throw new Error("The controller returned too many result chunks.");
        const maxBytes = Math.min(CHUNK_BYTES, bytes.length - offset);
        const part = await client.readHashboardRunInResultChunk(
          { taskId: point.taskId, serverId: point.serverId, offset: BigInt(offset), maxBytes },
          options(downloadSignal),
        );
        if (
          part.taskId !== point.taskId ||
          part.serverId !== point.serverId ||
          Number(part.totalSize) !== bytes.length ||
          !part.data.length ||
          part.data.length > maxBytes ||
          part.done !== (offset + part.data.length === bytes.length)
        )
          throw new Error("The controller returned an incomplete result file.");
        bytes.set(part.data, offset);
        hash.update(part.data);
        offset += part.data.length;
      }
      if (hash.digest() !== point.digest.toLowerCase()) throw new Error("The result file failed its integrity check.");
      return readSummaryInWorker(bytes, point.databaseSize, signal);
    },
  };
}
