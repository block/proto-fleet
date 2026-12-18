import { describe, expect, it, vi } from "vitest";
import {
  type DescMethod,
  type DescMethodServerStreaming,
  type DescMethodUnary,
  type JsonValue,
  toJson,
} from "@bufbuild/protobuf";
import { Code, ConnectError, createRouterTransport } from "@connectrpc/connect";

import {
  createMdkV2Client,
  LOG_TAIL_DEADLINE_MS,
  LOG_TAIL_IDLE_MS,
  LOG_TAIL_OPEN_MS,
  type MdkV2Client,
} from "./connectClient";
import { V2HashboardIdentifyLEDMode, V2PerformanceMode } from "./generated/generatedApi";
import { BucketSize, LogLevel, TimeSeriesMetric } from "./generated/proto/mdk/v2/common_pb";
import { FeedMappingService } from "./generated/proto/mdk/v2/feed_mapping_pb";
import { FirmwareService } from "./generated/proto/mdk/v2/firmware_pb";
import { HashboardErrorCause, HashboardService } from "./generated/proto/mdk/v2/hashboard_pb";
import { MiningGroupService } from "./generated/proto/mdk/v2/mining_group_pb";
import { MiningService, PerformanceMode } from "./generated/proto/mdk/v2/mining_pb";
import { PoolService } from "./generated/proto/mdk/v2/pool_pb";
import { PowerService } from "./generated/proto/mdk/v2/power_pb";
import { RunInService } from "./generated/proto/mdk/v2/runin_pb";
import { SystemService } from "./generated/proto/mdk/v2/system_pb";
import { HistorySource, TelemetryService } from "./generated/proto/mdk/v2/telemetry_pb";
import { MdkV2Adapter } from "./MdkV2Adapter";
import { isAbortError } from "@/shared/utils/abort";

const containerMapWithBoardError = (cause: HashboardErrorCause) => ({
  containerMap: {
    tanks: [
      {
        id: 1,
        modules: [
          {
            id: 1,
            slots: [
              {
                hashboard: {
                  macAddress: "02:00:00:00:00:01",
                  location: { hashboardPosition: 1 },
                  health: { errors: [{ cause }] },
                },
              },
            ],
          },
        ],
      },
    ],
  },
});

const collect = async <T>(items: AsyncIterable<T>) => {
  const out: T[] = [];
  for await (const item of items) out.push(item);
  return out;
};

const isUnary = (method: DescMethod): method is DescMethodUnary => method.methodKind === "unary";
const isServerStreaming = (method: DescMethod): method is DescMethodServerStreaming =>
  method.methodKind === "server_streaming";

const recordingClient = () => {
  const calls: { rpc: string; request: JsonValue }[] = [];
  const transport = createRouterTransport((router) => {
    for (const service of [
      FeedMappingService,
      FirmwareService,
      SystemService,
      MiningService,
      MiningGroupService,
      HashboardService,
      PoolService,
      PowerService,
      RunInService,
      TelemetryService,
    ]) {
      for (const method of service.methods.filter(isUnary)) {
        router.rpc(method, (request) => {
          calls.push({ rpc: `${service.typeName}/${method.name}`, request: toJson(method.input, request) });
          return {};
        });
      }
      for (const method of service.methods.filter(isServerStreaming)) {
        // eslint-disable-next-line require-yield -- records the request; the stream sends nothing
        router.rpc(method, async function* (request) {
          calls.push({ rpc: `${service.typeName}/${method.name}`, request: toJson(method.input, request) });
        });
      }
    }
  });
  return { calls, client: createMdkV2Client(transport) };
};

const range = { "range.start": "2026-09-16T00:00:00Z", "range.end": "2026-09-16T01:00:00Z" };

it("distinguishes an empty resource message from an idle controller on the Connect path", async () => {
  const observedAt = { seconds: 1_800_000_000n, nanos: 0 };
  const samples = [{}, { observedAt }, { observedAt, hostLogicalCpuCount: 4, hostCpuUsagePercent: 0 }];
  const transport = createRouterTransport((router) => {
    router.rpc(SystemService.method.getSystemInfo, () => ({ info: { id: "ct1-a", resources: samples.shift() } }));
  });
  const adapter = new MdkV2Adapter(createMdkV2Client(transport));
  expect((await adapter.getSystemInfo()).controllerResources).toBeUndefined();
  expect((await adapter.getSystemInfo()).controllerResources).toBeUndefined();
  expect((await adapter.getSystemInfo()).controllerResources?.hostCpuPercent).toBe(0);
});

const scope = { modules: [{ tank: 1, module: 2 }] };

const rpcTable: [
  method: keyof MdkV2Client,
  rpc: string,
  request: JsonValue,
  call: (client: MdkV2Client) => Promise<unknown>,
][] = [
  ["feedMappingClient", "mdk.v2.FeedMappingService/GetFeedMappingReport", {}, (c) => c.feedMappingClient!().report()],
  [
    "miningGroupServiceCreateMiningGroup",
    "mdk.v2.MiningGroupService/CreateMiningGroup",
    { metadata: { name: "Local pools", externalRef: "proto-os:pools:opaque-id" }, idempotencyKey: "create" },
    (c) =>
      c.miningGroupServiceCreateMiningGroup({
        metadata: { name: "Local pools", externalRef: "proto-os:pools:opaque-id" },
        idempotencyKey: "create",
      }),
  ],
  [
    "miningGroupServiceActivateMiningGroups",
    "mdk.v2.MiningGroupService/ActivateMiningGroups",
    { expectedStateRevision: "9007199254740993", idempotencyKey: "activate" },
    (c) =>
      c.miningGroupServiceActivateMiningGroups({
        expectedStateRevision: "9007199254740993",
        idempotencyKey: "activate",
      }),
  ],
  [
    "miningGroupServiceCopyMiningGroupPools",
    "mdk.v2.MiningGroupService/CopyMiningGroupPools",
    {
      groupId: "local",
      expectedRevision: "9007199254740993",
      sourceGroupId: "default",
      sourceExpectedRevision: "2",
      idempotencyKey: "copy",
      pools: [{ source: { id: 1, username: "account.old", enabled: true }, username: "account.new" }],
    },
    (c) =>
      c.miningGroupServiceCopyMiningGroupPools(
        { groupId: "local" },
        {
          expectedRevision: "9007199254740993",
          sourceGroupId: "default",
          sourceExpectedRevision: "2",
          idempotencyKey: "copy",
          pools: [{ source: { id: 1, username: "account.old", enabled: true }, username: "account.new" }],
        },
      ),
  ],
  [
    "miningGroupServiceUpdateDefaultMiningGroupWorkerNames",
    "mdk.v2.MiningGroupService/UpdateDefaultMiningGroupWorkerNames",
    {
      expectedRevision: "9007199254740993",
      expectedDefaultPoolRevision: "9007199254740994",
      idempotencyKey: "default-worker-names",
      updates: [{ poolId: "1", username: "account.new" }],
    },
    (c) =>
      c.miningGroupServiceUpdateDefaultMiningGroupWorkerNames({
        expectedRevision: "9007199254740993",
        expectedDefaultPoolRevision: "9007199254740994",
        idempotencyKey: "default-worker-names",
        updates: [{ poolId: "1", username: "account.new" }],
      }),
  ],
  [
    "miningGroupServiceReplaceMiningGroupPools",
    "mdk.v2.MiningGroupService/ReplaceMiningGroupPools",
    {
      groupId: "local",
      expectedRevision: "9007199254740993",
      idempotencyKey: "pools",
      pools: [
        {
          pool: { id: 1, url: "stratum+tcp://pool:3333", username: "account.region.worker", enabled: true },
          password: "secret",
        },
      ],
    },
    (c) =>
      c.miningGroupServiceReplaceMiningGroupPools(
        { groupId: "local" },
        {
          expectedRevision: "9007199254740993",
          idempotencyKey: "pools",
          pools: [
            {
              pool: { id: 1, url: "stratum+tcp://pool:3333", username: "account.region.worker", enabled: true },
              password: "secret",
            },
          ],
        },
      ),
  ],
  [
    "miningGroupServiceUpdateMiningGroup",
    "mdk.v2.MiningGroupService/UpdateMiningGroup",
    {
      id: "local",
      expectedRevision: "9007199254740993",
      metadata: { name: "Renamed" },
      updateMask: "name",
      idempotencyKey: "rename",
    },
    (c) =>
      c.miningGroupServiceUpdateMiningGroup(
        { id: "local" },
        {
          expectedRevision: "9007199254740993",
          metadata: { name: "Renamed" },
          updateMask: "name",
          idempotencyKey: "rename",
        },
      ),
  ],
  [
    "miningGroupServiceDeleteMiningGroup",
    "mdk.v2.MiningGroupService/DeleteMiningGroup",
    { id: "local", expectedRevision: "9007199254740993", idempotencyKey: "delete" },
    (c) =>
      c.miningGroupServiceDeleteMiningGroup({
        id: "local",
        expectedRevision: "9007199254740993",
        idempotencyKey: "delete",
      }),
  ],
  [
    "miningGroupServiceUpdateMiningGroupIntent",
    "mdk.v2.MiningGroupService/UpdateMiningGroupIntent",
    { id: "local", expectedRevision: "4", desiredMining: true, updateMask: "desiredMining", idempotencyKey: "intent" },
    (c) =>
      c.miningGroupServiceUpdateMiningGroupIntent(
        { id: "local" },
        { expectedRevision: "4", desiredMining: true, updateMask: "desiredMining", idempotencyKey: "intent" },
      ),
  ],
  [
    "miningGroupServiceRequestMiningGroupTransfer",
    "mdk.v2.MiningGroupService/RequestMiningGroupTransfer",
    {
      sourceGroupId: "default",
      destinationGroupId: "local",
      sourceExpectedRevision: "4",
      destinationExpectedRevision: "5",
      macAddresses: ["aa:bb:cc:00:00:01"],
      idempotencyKey: "transfer",
    },
    (c) =>
      c.miningGroupServiceRequestMiningGroupTransfer({
        sourceGroupId: "default",
        destinationGroupId: "local",
        sourceExpectedRevision: "4",
        destinationExpectedRevision: "5",
        macAddresses: ["aa:bb:cc:00:00:01"],
        idempotencyKey: "transfer",
      }),
  ],
  [
    "miningGroupServiceGetMiningGroupOperation",
    "mdk.v2.MiningGroupService/GetMiningGroupOperation",
    { id: "operation" },
    (c) => c.miningGroupServiceGetMiningGroupOperation({ id: "operation" }),
  ],
  [
    "miningGroupServiceGetMiningGroupCapability",
    "mdk.v2.MiningGroupService/GetMiningGroupCapability",
    {},
    (c) => c.miningGroupServiceGetMiningGroupCapability(),
  ],
  [
    "miningGroupServiceListMiningGroups",
    "mdk.v2.MiningGroupService/ListMiningGroups",
    {},
    (c) => c.miningGroupServiceListMiningGroups(),
  ],
  [
    "miningGroupServiceListMiningGroupMemberships",
    "mdk.v2.MiningGroupService/ListMiningGroupMemberships",
    { groupId: "client-a" },
    (c) => c.miningGroupServiceListMiningGroupMemberships({ groupId: "client-a" }),
  ],
  [
    "miningGroupServiceListMiningGroupPools",
    "mdk.v2.MiningGroupService/ListMiningGroupPools",
    { groupId: "client-a" },
    (c) => c.miningGroupServiceListMiningGroupPools({ groupId: "client-a" }),
  ],
  [
    "miningGroupServiceGetMiningGroupPoolDiagnostics",
    "mdk.v2.MiningGroupService/GetMiningGroupPoolDiagnostics",
    { groupId: "customer" },
    (c) => c.miningGroupServiceGetMiningGroupPoolDiagnostics({ groupId: "customer" }),
  ],
  [
    "miningGroupServiceGetMiningGroup",
    "mdk.v2.MiningGroupService/GetMiningGroup",
    { id: "client-a" },
    (c) => c.miningGroupServiceGetMiningGroup({ id: "client-a" }),
  ],
  [
    "firmwareServiceBeginFirmwareArtifactUpload",
    "mdk.v2.FirmwareService/BeginFirmwareArtifactUpload",
    {},
    (c) => c.firmwareServiceBeginFirmwareArtifactUpload({}),
  ],
  [
    "firmwareServiceWriteFirmwareArtifactUploadChunk",
    "mdk.v2.FirmwareService/WriteFirmwareArtifactUploadChunk",
    { uploadId: "session", imageIndex: 1, offset: "1024", data: "AQID" },
    (c) =>
      c.firmwareServiceWriteFirmwareArtifactUploadChunk(
        { uploadId: "session" },
        { imageIndex: 1, offset: "1024", data: "AQID" },
      ),
  ],
  [
    "firmwareServiceCommitFirmwareArtifactUpload",
    "mdk.v2.FirmwareService/CommitFirmwareArtifactUpload",
    { uploadId: "session" },
    (c) => c.firmwareServiceCommitFirmwareArtifactUpload({ uploadId: "session" }),
  ],
  [
    "firmwareServiceAbortFirmwareArtifactUpload",
    "mdk.v2.FirmwareService/AbortFirmwareArtifactUpload",
    { uploadId: "session" },
    (c) => c.firmwareServiceAbortFirmwareArtifactUpload({ uploadId: "session" }),
  ],
  [
    "firmwareServiceStartFirmwareUpdate",
    "mdk.v2.FirmwareService/StartFirmwareUpdate",
    { taskId: "task", scope: { identifiers: ["mac"] }, options: { force: true, build: "prod" } },
    (c) =>
      c.firmwareServiceStartFirmwareUpdate({
        taskId: "task",
        scope: { identifiers: ["mac"] },
        options: { force: true, build: "prod" },
      }),
  ],
  [
    "firmwareServiceGetFirmwareUpdate",
    "mdk.v2.FirmwareService/GetFirmwareUpdate",
    { taskId: "task", serverId: "owner" },
    (c) => c.firmwareServiceGetFirmwareUpdate({ taskId: "task", serverId: "owner" }),
  ],
  [
    "firmwareServiceListFirmwareUpdates",
    "mdk.v2.FirmwareService/ListFirmwareUpdates",
    { localOnly: true },
    (c) => c.firmwareServiceListFirmwareUpdates({ localOnly: true }),
  ],
  [
    "firmwareServiceCancelFirmwareUpdate",
    "mdk.v2.FirmwareService/CancelFirmwareUpdate",
    { taskId: "task", serverId: "owner" },
    (c) => c.firmwareServiceCancelFirmwareUpdate({ taskId: "task", serverId: "owner" }),
  ],
  ["systemServiceGetSystemInfo", "mdk.v2.SystemService/GetSystemInfo", {}, (c) => c.systemServiceGetSystemInfo()],
  ["systemServiceGetSystemStatus", "mdk.v2.SystemService/GetSystemStatus", {}, (c) => c.systemServiceGetSystemStatus()],
  ["systemServiceGetHaStatus", "mdk.v2.SystemService/GetHAStatus", {}, (c) => c.systemServiceGetHaStatus()],
  [
    "systemServiceReadLogTail",
    "mdk.v2.SystemService/GetLogs",
    { level: "LOG_LEVEL_WARNING", component: "pool", tail: 50 },
    (c) => c.systemServiceReadLogTail!({ level: "LOG_LEVEL_WARNING", component: "pool", tail: 50 }),
  ],
  [
    "systemServiceListAuditEvents",
    "mdk.v2.SystemService/ListAuditEvents",
    { range: { start: "2026-09-16T00:00:00Z", end: "2026-09-16T01:00:00Z" }, limit: 100, result: "error" },
    (c) => c.systemServiceListAuditEvents!({ ...range, limit: 100, result: "error" }),
  ],
  ["miningServiceListIsolation", "mdk.v2.MiningService/ListIsolation", {}, (c) => c.miningServiceListIsolation()],
  ["miningServiceGetMiningStatus", "mdk.v2.MiningService/GetMiningStatus", {}, (c) => c.miningServiceGetMiningStatus()],
  ["miningServiceGetTargetPower", "mdk.v2.MiningService/GetTargetPower", {}, (c) => c.miningServiceGetTargetPower()],
  [
    "miningServiceSetTargetPower",
    "mdk.v2.MiningService/SetTargetPower",
    { watts: 900, performanceMode: "PERFORMANCE_MODE_EFFICIENCY", balanceBays: false },
    (c) =>
      c.miningServiceSetTargetPower({
        watts: 900,
        performanceMode: V2PerformanceMode.PERFORMANCE_MODE_EFFICIENCY,
        balanceBays: false,
      }),
  ],
  [
    "miningServiceSetPowerTargetScoped",
    "mdk.v2.MiningService/SetPowerTargetScoped",
    { scope, watts: 850 },
    (c) => c.miningServiceSetPowerTargetScoped({ scope, watts: 850 }),
  ],
  [
    "miningServiceClearPowerTargetScoped",
    "mdk.v2.MiningService/ClearPowerTargetScoped",
    { scope: { identifiers: ["02:00:00:00:00:01"] } },
    (c) => c.miningServiceClearPowerTargetScoped({ scope: { identifiers: ["02:00:00:00:00:01"] } }),
  ],
  [
    "miningServiceStartMiningScoped",
    "mdk.v2.MiningService/StartMiningScoped",
    { scope },
    (c) => c.miningServiceStartMiningScoped({ scope }),
  ],
  [
    "miningServiceStopMiningScoped",
    "mdk.v2.MiningService/StopMiningScoped",
    { scope },
    (c) => c.miningServiceStopMiningScoped({ scope }),
  ],
  [
    "miningServiceSetIsolation",
    "mdk.v2.MiningService/SetIsolation",
    { scope, isolated: true },
    (c) => c.miningServiceSetIsolation({ scope, isolated: true }),
  ],
  [
    "miningServiceListModuleVoltageSettings",
    "mdk.v2.MiningService/ListModuleVoltageSettings",
    {},
    (c) => c.miningServiceListModuleVoltageSettings(),
  ],
  [
    "miningServiceSetModuleFixedVoltage",
    "mdk.v2.MiningService/SetModuleFixedVoltage",
    { moduleId: "T1-M02", millivolts: 28000 },
    (c) => c.miningServiceSetModuleFixedVoltage({ moduleId: "T1-M02" }, { millivolts: 28000 }),
  ],
  [
    "miningServiceClearModuleFixedVoltage",
    "mdk.v2.MiningService/ClearModuleFixedVoltage",
    { moduleId: "T1-M02" },
    (c) => c.miningServiceClearModuleFixedVoltage({ moduleId: "T1-M02" }),
  ],
  ["miningServiceStartMining", "mdk.v2.MiningService/StartMining", {}, (c) => c.miningServiceStartMining()],
  ["miningServiceStopMining", "mdk.v2.MiningService/StopMining", {}, (c) => c.miningServiceStopMining()],
  [
    "hashboardServiceGetContainerMap",
    "mdk.v2.HashboardService/GetContainerMap",
    {},
    (c) => c.hashboardServiceGetContainerMap(),
  ],
  [
    "hashboardServiceSetIdentifyLed",
    "mdk.v2.HashboardService/SetIdentifyLED",
    { scope, mode: "HASHBOARD_IDENTIFY_LED_MODE_BLINK" },
    (c) =>
      c.hashboardServiceSetIdentifyLed({ scope, mode: V2HashboardIdentifyLEDMode.HASHBOARD_IDENTIFY_LED_MODE_BLINK }),
  ],
  [
    "hashboardServiceGetHashboard",
    "mdk.v2.HashboardService/GetHashboard",
    { identifier: "02:00:00:00:00:01" },
    (c) => c.hashboardServiceGetHashboard({ identifier: "02:00:00:00:00:01" }),
  ],
  [
    "hashboardServiceGetHashboardAsiCs",
    "mdk.v2.HashboardService/GetHashboardASICs",
    { identifier: "02:00:00:00:00:01" },
    (c) => c.hashboardServiceGetHashboardAsiCs({ identifier: "02:00:00:00:00:01" }),
  ],
  [
    "hashboardServiceGetHashboardEvents",
    "mdk.v2.HashboardService/GetHashboardEvents",
    { identifier: "02:00:00:00:00:01", window: { start: "2026-09-16T00:00:00Z", end: "2026-09-16T01:00:00Z" } },
    (c) =>
      c.hashboardServiceGetHashboardEvents!({
        identifier: "02:00:00:00:00:01",
        "window.start": "2026-09-16T00:00:00Z",
        "window.end": "2026-09-16T01:00:00Z",
      }),
  ],
  [
    "hashboardServiceListRecoveryEvidence",
    "mdk.v2.HashboardService/ListRecoveryEvidence",
    { identifier: "02:00:00:00:00:01", limit: 20 },
    (c) => c.hashboardServiceListRecoveryEvidence!({ identifier: "02:00:00:00:00:01", limit: 20 }),
  ],
  [
    "hashboardServiceGetRecoveryEvidence",
    "mdk.v2.HashboardService/GetRecoveryEvidence",
    { evidenceId: "evidence-1" },
    (c) => c.hashboardServiceGetRecoveryEvidence!({ evidenceId: "evidence-1" }),
  ],
  ["poolServiceListPools", "mdk.v2.PoolService/ListPools", {}, (c) => c.poolServiceListPools()],
  [
    "poolServiceGetPoolDiagnostics",
    "mdk.v2.PoolService/GetPoolDiagnostics",
    { includeLastRecordedShares: true },
    (c) => c.poolServiceGetPoolDiagnostics({ includeLastRecordedShares: true }),
  ],
  [
    "poolServiceCreatePool",
    "mdk.v2.PoolService/CreatePool",
    { pool: { name: "Backup", url: "stratum+tcp://pool.test:3333", priority: 2 }, password: "secret" },
    (c) =>
      c.poolServiceCreatePool({
        pool: { name: "Backup", url: "stratum+tcp://pool.test:3333", priority: 2 },
        password: "secret",
      }),
  ],
  [
    "poolServiceUpdatePool",
    "mdk.v2.PoolService/UpdatePool",
    { pool: { id: "7", priority: 3 }, updateMask: "priority" },
    (c) => c.poolServiceUpdatePool({ poolId: "7" }, { pool: { priority: 3 }, updateMask: "priority" }),
  ],
  ["poolServiceDeletePool", "mdk.v2.PoolService/DeletePool", { id: "7" }, (c) => c.poolServiceDeletePool({ id: "7" })],
  [
    "powerServiceGetContainerControls",
    "mdk.v2.PowerService/GetContainerControls",
    {},
    (c) => c.powerServiceGetContainerControls(),
  ],
  ["powerServiceListPowerFeeds", "mdk.v2.PowerService/ListPowerFeeds", {}, (c) => c.powerServiceListPowerFeeds()],
  [
    "powerServiceGetActivePowerRecoveryCycle",
    "mdk.v2.PowerService/GetActivePowerRecoveryCycle",
    {},
    (c) => c.powerServiceGetActivePowerRecoveryCycle(),
  ],
  [
    "powerServiceSetContainerControl",
    "mdk.v2.PowerService/SetContainerControl",
    { name: "dry_cooler_auto", enabled: true },
    (c) => c.powerServiceSetContainerControl({ name: "dry_cooler_auto" }, { enabled: true }),
  ],
  [
    "powerServiceSetContainerSetpoint",
    "mdk.v2.PowerService/SetContainerSetpoint",
    { name: "dry_cooler_auto_temp_c", value: 31.5 },
    (c) => c.powerServiceSetContainerSetpoint({ name: "dry_cooler_auto_temp_c" }, { value: 31.5 }),
  ],
  [
    "powerServiceSetPowerFeedState",
    "mdk.v2.PowerService/SetPowerFeedState",
    { powerFeedId: "pdu-1-outlet-03", disabled: true },
    (c) => c.powerServiceSetPowerFeedState({ powerFeedId: "pdu-1-outlet-03" }, { disabled: true }),
  ],
  [
    "powerServiceSetMainCircuitBreakerState",
    "mdk.v2.PowerService/SetMainCircuitBreakerState",
    { closed: true },
    (c) => c.powerServiceSetMainCircuitBreakerState({ closed: true }),
  ],
  [
    "powerServiceMuteContainerAlarm",
    "mdk.v2.PowerService/MuteContainerAlarm",
    {},
    (c) => c.powerServiceMuteContainerAlarm({}),
  ],
  [
    "powerServiceResetContainerAlarm",
    "mdk.v2.PowerService/ResetContainerAlarm",
    {},
    (c) => c.powerServiceResetContainerAlarm({}),
  ],
  [
    "powerServiceRunDryCoolerFanReverse",
    "mdk.v2.PowerService/RunDryCoolerFanReverse",
    { durationMinutes: 4 },
    (c) => c.powerServiceRunDryCoolerFanReverse({ durationMinutes: 4 }),
  ],
  [
    "runInServiceStartModuleRunIn",
    "mdk.v2.RunInService/StartModuleRunIn",
    { moduleId: "T1-M02", taskId: "0123456789abcdef", config: { stopMiningOnFinish: true } },
    (c) =>
      c.runInServiceStartModuleRunIn({ moduleId: "T1-M02", taskId: "0123456789abcdef" }, { stopMiningOnFinish: true }),
  ],
  [
    "telemetryServiceFollowAsicHealth",
    "mdk.v2.TelemetryService/StreamASICHealth",
    { identifier: "02:00:00:00:00:01" },
    (c) => collect(c.telemetryServiceFollowAsicHealth!({ identifier: "02:00:00:00:00:01" })),
  ],
  [
    "telemetryServiceGetContainerHealth",
    "mdk.v2.TelemetryService/GetContainerHealth",
    { includeModuleDistribution: true },
    (c) => c.telemetryServiceGetContainerHealth({ includeModuleDistribution: true }),
  ],
  [
    "telemetryServiceListContainerPlantAlarmEpisodes",
    "mdk.v2.TelemetryService/ListContainerPlantAlarmEpisodes",
    { limit: 50, pageToken: "older" },
    (c) => c.telemetryServiceListContainerPlantAlarmEpisodes({ limit: 50, pageToken: "older" }),
  ],
  [
    "telemetryServiceListContainerPlantEvents",
    "mdk.v2.TelemetryService/ListContainerPlantEvents",
    { limit: 51, category: "fault" },
    (c) => c.telemetryServiceListContainerPlantEvents({ limit: 51, category: "fault" }),
  ],
  [
    "telemetryServiceQueryTimeSeries",
    "mdk.v2.TelemetryService/QueryTimeSeries",
    {
      metric: "TIME_SERIES_METRIC_HASHRATE",
      identifier: "02:00:00:00:00:01",
      bucketSize: "BUCKET_SIZE_5M",
      range: { start: "2026-09-16T00:00:00Z", end: "2026-09-16T01:00:00Z" },
    },
    (c) =>
      c.telemetryServiceQueryTimeSeries({
        metric: "TIME_SERIES_METRIC_HASHRATE",
        identifier: "02:00:00:00:00:01",
        bucketSize: "BUCKET_SIZE_5M",
        ...range,
      }),
  ],
  [
    "telemetryServiceQueryShareQualityHistory",
    "mdk.v2.TelemetryService/QueryShareQualityHistory",
    {
      poolId: 2,
      grouping: "SHARE_QUALITY_HISTORY_GROUPING_TOTAL",
      bucketSize: "BUCKET_SIZE_1H",
      range: { start: "2026-09-16T00:00:00Z", end: "2026-09-16T01:00:00Z" },
    },
    (c) =>
      c.telemetryServiceQueryShareQualityHistory({
        poolId: 2,
        grouping: "SHARE_QUALITY_HISTORY_GROUPING_TOTAL",
        bucketSize: "BUCKET_SIZE_1H",
        ...range,
      }),
  ],
];

describe("MDK v2 Connect client", () => {
  it.each(rpcTable)("%s calls %s", async (_method, rpc, request, call) => {
    const { calls, client } = recordingClient();
    await call(client);
    expect(calls).toEqual([{ rpc, request }]);
  });

  it("has an RPC table row for every client method", () => {
    expect(Object.keys(recordingClient().client).sort()).toEqual(rpcTable.map(([method]) => method).sort());
  });

  it("sends module run-in settings as the request config", async () => {
    let received: unknown;
    const client = createMdkV2Client(
      createRouterTransport(({ service }) =>
        service(RunInService, {
          startModuleRunIn: (request) => {
            received = request;
            return { taskId: request.taskId, moduleId: request.moduleId };
          },
        }),
      ),
    );

    const { data } = await client.runInServiceStartModuleRunIn(
      { moduleId: "T1-M01", taskId: "0123456789abcdef" },
      {
        stopMiningOnFinish: true,
        sampleInterval: "30s",
        tuningSweep: {
          dwellDuration: "3600s",
          powerTarget: { startPowerTargetWatts: 900, endPowerTargetWatts: 900, stepPowerTargetWatts: 1 },
        },
      },
    );

    expect(received).toMatchObject({
      moduleId: "T1-M01",
      taskId: "0123456789abcdef",
      config: {
        stopMiningOnFinish: true,
        sampleInterval: { seconds: 30n },
        tuningSweep: {
          dwellDuration: { seconds: 3600n },
          powerTarget: { startPowerTargetWatts: 900, endPowerTargetWatts: 900, stepPowerTargetWatts: 1 },
        },
      },
    });
    expect(data).toMatchObject({ taskId: "0123456789abcdef", moduleId: "T1-M01" });
  });

  it("merges REST path parameters into the request message", async () => {
    const received: Record<string, unknown> = {};
    const client = createMdkV2Client(
      createRouterTransport(({ service }) => {
        service(PoolService, {
          updatePool: (request) => {
            received.updatePool = request;
            return {};
          },
        });
        service(PowerService, {
          setContainerSetpoint: (request) => {
            received.setContainerSetpoint = request;
            return {};
          },
        });
        service(MiningService, {
          setModuleFixedVoltage: (request) => {
            received.setModuleFixedVoltage = request;
            return {};
          },
        });
      }),
    );

    await client.poolServiceUpdatePool(
      { poolId: "9007199254740993" },
      { pool: { priority: 2 }, password: undefined, updateMask: "priority" },
    );
    await client.powerServiceSetContainerSetpoint({ name: "dry_cooler_auto_temp_c" }, { value: 31.5 });
    await client.miningServiceSetModuleFixedVoltage({ moduleId: "T1-M01" }, { millivolts: 28000 });

    expect(received.updatePool).toMatchObject({
      pool: { id: 9007199254740993n, priority: 2 },
      password: "",
      updateMask: { paths: ["priority"] },
    });
    expect(received.setContainerSetpoint).toMatchObject({ name: "dry_cooler_auto_temp_c", value: 31.5 });
    expect(received.setModuleFixedVoltage).toMatchObject({ moduleId: "T1-M01", millivolts: 28000 });
  });

  it("maps REST time-range query fields and returns REST-shaped JSON", async () => {
    let received: unknown;
    let actor: string | null = null;
    const client = createMdkV2Client(
      createRouterTransport(({ service }) =>
        service(TelemetryService, {
          queryTimeSeries: (request, context) => {
            received = request;
            actor = context.requestHeader.get("X-Frigate-Actor");
            return { metric: request.metric, unit: "TH/s", buckets: [{ count: 9007199254740993n, avg: 0 }] };
          },
        }),
      ),
    );

    const { data } = await client.telemetryServiceQueryTimeSeries(
      {
        metric: "TIME_SERIES_METRIC_HASHRATE",
        bucketSize: "BUCKET_SIZE_5M",
        "range.start": "2026-09-16T00:00:00Z",
        "range.end": "2026-09-16T01:00:00Z",
      },
      { headers: { "X-Frigate-Actor": "proto-os" } },
    );

    expect(received).toMatchObject({
      metric: TimeSeriesMetric.HASHRATE,
      bucketSize: BucketSize.BUCKET_SIZE_5M,
      range: { start: { seconds: 1789516800n }, end: { seconds: 1789520400n } },
    });
    expect(actor).toBe("proto-os");
    expect(data).toMatchObject({
      metric: "TIME_SERIES_METRIC_HASHRATE",
      unit: "TH/s",
      buckets: [{ count: "9007199254740993", avg: 0 }],
    });
  });

  it("rejects request fields the RPC does not define", async () => {
    const client = createMdkV2Client(
      createRouterTransport(({ service }) =>
        service(MiningService, { setTargetPower: () => ({ performanceMode: PerformanceMode.EFFICIENCY }) }),
      ),
    );
    const body = { watts: 900, wattsPerBoard: 1 };

    await expect(client.miningServiceSetTargetPower(body)).rejects.toThrow(/wattsPerBoard/);
  });

  it("keeps the exact event timestamps in Connect requests and responses", async () => {
    const before = "2026-11-25T18:00:00.123456789Z";
    let received: unknown;
    const transport = createRouterTransport(({ service }) =>
      service(TelemetryService, {
        listContainerPlantEvents: (request) => {
          received = request;
          return { events: [{ id: 12n, observedAt: { seconds: request.range?.end?.seconds, nanos: 123456788 } }] };
        },
      }),
    );
    const adapter = new MdkV2Adapter(createMdkV2Client(transport));

    const page = await adapter.getPlantHistory({ view: "faults", before });

    expect(received).toMatchObject({
      limit: 51,
      category: "fault",
      range: { start: { seconds: -62_135_596_800n, nanos: 0 }, end: { nanos: 123456789 } },
    });
    expect(page).toEqual({
      events: [expect.objectContaining({ id: "12", observedAt: "2026-11-25T18:00:00.123456788Z" })],
    });
  });

  it("names enum values the bundled schema does not define", async () => {
    const client = createMdkV2Client(
      createRouterTransport(({ service }) => {
        service(MiningService, { getTargetPower: () => ({ watts: 900, performanceMode: 4242 as PerformanceMode }) });
        service(TelemetryService, {
          queryTimeSeries: () => ({ unit: "TH/s", buckets: [{ count: 1n, source: 77 as HistorySource }] }),
        });
      }),
    );

    const { data: target } = await client.miningServiceGetTargetPower();
    const { data: series } = await client.telemetryServiceQueryTimeSeries({
      metric: "TIME_SERIES_METRIC_HASHRATE",
      bucketSize: "BUCKET_SIZE_5M",
      "range.start": "2026-09-16T00:00:00Z",
      "range.end": "2026-09-16T01:00:00Z",
    });

    expect(target.performanceMode).toBe("PERFORMANCE_MODE_4242");
    expect(series.buckets?.[0]?.source).toBe("HISTORY_SOURCE_77");
  });

  it("keeps listing hashboard errors whose cause the bundled schema does not define", async () => {
    const adapter = new MdkV2Adapter(
      createMdkV2Client(
        createRouterTransport(({ service }) => {
          service(HashboardService, { getContainerMap: () => containerMapWithBoardError(4242 as HashboardErrorCause) });
          service(TelemetryService, { getContainerHealth: () => ({}) });
        }),
      ),
    );

    await expect(adapter.getErrors()).resolves.toContainEqual(
      expect.objectContaining({ code: "HASHBOARD_ERROR_CAUSE_4242", message: "4242", severity: "critical" }),
    );
  });

  it("keeps listing hashboard errors when the CT1 does not implement plant health", async () => {
    const adapter = new MdkV2Adapter(
      createMdkV2Client(
        createRouterTransport(({ service }) =>
          service(HashboardService, {
            getContainerMap: () => containerMapWithBoardError(HashboardErrorCause.BOARD_OVER_TEMPERATURE),
          }),
        ),
      ),
    );

    await expect(adapter.getErrors()).resolves.toContainEqual(
      expect.objectContaining({ code: "HASHBOARD_ERROR_CAUSE_BOARD_OVER_TEMPERATURE", severity: "critical" }),
    );
  });

  it.each([
    [Code.InvalidArgument, 400],
    [Code.FailedPrecondition, 400],
    [Code.Unauthenticated, 401],
    [Code.PermissionDenied, 403],
    [Code.NotFound, 404],
    [Code.AlreadyExists, 409],
    [Code.Unimplemented, 501],
    [Code.Unavailable, 503],
  ])("rejects RPC code %s with HTTP %s and the gateway error body", async (code, status) => {
    const client = createMdkV2Client(
      createRouterTransport(({ service }) =>
        service(MiningService, {
          getMiningStatus: () => {
            throw new ConnectError("Rejected by the controller", code);
          },
        }),
      ),
    );

    await expect(client.miningServiceGetMiningStatus()).rejects.toMatchObject({
      status,
      message: "Rejected by the controller",
      error: { code, message: "Rejected by the controller" },
    });
  });

  it("rejects with the abort reason when the caller cancels", async () => {
    const controller = new AbortController();
    const client = createMdkV2Client(
      createRouterTransport(({ service }) =>
        service(MiningService, {
          getMiningStatus: (_request, context) =>
            new Promise((_, reject) => context.signal.addEventListener("abort", () => reject(context.signal.reason))),
        }),
      ),
    );

    const pending = client.miningServiceGetMiningStatus({ signal: controller.signal });
    const reason = new DOMException("The operation was aborted.", "AbortError");
    controller.abort(reason);

    const error = await pending.catch((rejection: unknown) => rejection);
    expect(error).toBe(reason);
    expect(isAbortError(error)).toBe(true);
  });
});

describe("MDK v2 Connect ASIC health stream", () => {
  const asicClient = (
    streamASICHealth: (signal: AbortSignal) => AsyncIterable<{
      macAddress: string;
      asics: { index: number }[];
      timestamp?: { seconds: bigint; nanos: number };
    }>,
  ) =>
    createMdkV2Client(
      createRouterTransport(({ service }) =>
        service(TelemetryService, { streamASICHealth: (_request, context) => streamASICHealth(context.signal) }),
      ),
    );

  it("yields each frame in the REST JSON shape", async () => {
    const client = asicClient(async function* () {
      yield { macAddress: "02:00:00:00:00:01", asics: [{ index: 0 }] };
      yield { macAddress: "02:00:00:00:00:01", asics: [{ index: 1 }] };
    });

    const frames = await collect(client.telemetryServiceFollowAsicHealth!({ identifier: "02:00:00:00:00:01" }));

    expect(frames).toHaveLength(2);
    expect(frames[0]).toMatchObject({ macAddress: "02:00:00:00:00:01", asics: [{ index: 0, voltageMv: 0 }] });
    expect(frames[1].asics?.[0].index).toBe(1);
  });

  it("gives the time of a frame as a string, as the REST gateway does", async () => {
    const observedAt = "2026-11-14T12:00:00Z";
    const client = asicClient(async function* () {
      yield {
        macAddress: "02:00:00:00:00:01",
        asics: [],
        timestamp: { seconds: BigInt(Date.parse(observedAt) / 1000), nanos: 0 },
      };
    });

    const [frame] = await collect(client.telemetryServiceFollowAsicHealth!({ identifier: "02:00:00:00:00:01" }));

    expect(frame.timestamp).toBe(observedAt);
  });

  it("rejects with the gateway error shape when the stream fails", async () => {
    const client = asicClient(async function* () {
      yield { macAddress: "02:00:00:00:00:01", asics: [] };
      throw new ConnectError("unknown hashboard", Code.NotFound);
    });
    const frames: unknown[] = [];

    const error = await (async () => {
      for await (const frame of client.telemetryServiceFollowAsicHealth!({ identifier: "02:00:00:00:00:01" })) {
        frames.push(frame);
      }
    })().catch((rejection: unknown) => rejection);

    expect(frames).toHaveLength(1);
    expect(error).toMatchObject({ status: 404, error: { code: Code.NotFound, message: "unknown hashboard" } });
  });

  it("closes the stream when the caller stops reading or aborts", async () => {
    const signals: AbortSignal[] = [];
    const client = asicClient(async function* (signal) {
      signals.push(signal);
      while (!signal.aborted) {
        yield { macAddress: "02:00:00:00:00:01", asics: [] };
        await new Promise((resolve) => setTimeout(resolve, 1));
      }
    });

    for await (const _frame of client.telemetryServiceFollowAsicHealth!({ identifier: "02:00:00:00:00:01" })) break;
    await vi.waitFor(() => expect(signals[0].aborted).toBe(true));

    const controller = new AbortController();
    const reason = new DOMException("The operation was aborted.", "AbortError");
    const read = (async () => {
      for await (const _frame of client.telemetryServiceFollowAsicHealth!(
        { identifier: "02:00:00:00:00:01" },
        { signal: controller.signal },
      )) {
        controller.abort(reason);
      }
    })();

    await expect(read).rejects.toBe(reason);
    await vi.waitFor(() => expect(signals[1].aborted).toBe(true));
  });
});

describe("MDK v2 Connect log tail read", () => {
  const entry = (message: string, level = LogLevel.INFO) => ({ level, component: "pool", message });
  const untilAborted = (signal: AbortSignal) =>
    new Promise<void>((resolve) => signal.addEventListener("abort", () => resolve(), { once: true }));
  const logClient = (getLogs: (signal: AbortSignal, tail: number) => AsyncIterable<ReturnType<typeof entry>>) =>
    createMdkV2Client(
      createRouterTransport(({ service }) =>
        service(SystemService, { getLogs: (request, context) => getLogs(context.signal, request.tail) }),
      ),
    );

  it("stops at the requested tail and ends the following stream", async () => {
    let serverSignal: AbortSignal | undefined;
    const client = logClient(async function* (signal) {
      serverSignal = signal;
      yield entry("one", LogLevel.WARNING);
      yield entry("two");
      yield entry("three");
      await untilAborted(signal);
    });

    const read = await client.systemServiceReadLogTail!({ tail: 2 });

    expect(read).toEqual({
      entries: [
        { level: "LOG_LEVEL_WARNING", component: "pool", message: "one" },
        { level: "LOG_LEVEL_INFO", component: "pool", message: "two" },
      ],
    });
    await expect.poll(() => serverSignal?.aborted).toBe(true);
  });

  it("returns the retained tail once the pause is confirmed by the controller's newest entry", async () => {
    const tails: number[] = [];
    const client = logClient(async function* (signal, tail) {
      tails.push(tail);
      if (tail !== 1) yield entry("one");
      yield entry("two");
      await untilAborted(signal);
    });

    const read = await client.systemServiceReadLogTail!({ tail: 10 });

    expect(read.entries.map((wire) => wire.message)).toEqual(["one", "two"]);
    expect(read.interruption).toBeUndefined();
    expect(tails).toEqual([10, 1]);
  });

  it("reads the tail again after a stall mid-tail and returns it once it reaches the newest entry", async () => {
    vi.useFakeTimers();
    try {
      const tails: number[] = [];
      const client = logClient(async function* (signal, tail) {
        tails.push(tail);
        if (tail !== 1) yield entry("older");
        // The first stream stalls longer than the idle gap while the tail is still arriving.
        if (tails.length === 1) await untilAborted(signal);
        yield entry("newer error", LogLevel.ERROR);
        await untilAborted(signal);
      });

      const pending = client.systemServiceReadLogTail!({ tail: 10 });
      await vi.advanceTimersByTimeAsync(2 * LOG_TAIL_IDLE_MS);
      const read = await pending;

      expect(read.entries.map((wire) => wire.message)).toEqual(["older", "newer error"]);
      expect(read.interruption).toBeUndefined();
      expect(tails).toEqual([10, 1, 10]);
    } finally {
      vi.useRealTimers();
    }
  });

  it("marks a read that stalls before the newest entry every time as interrupted rather than complete", async () => {
    vi.useFakeTimers();
    try {
      const client = logClient(async function* (signal, tail) {
        yield tail === 1 ? entry("newer error", LogLevel.ERROR) : entry("older");
        await untilAborted(signal);
      });

      const pending = client.systemServiceReadLogTail!({ tail: 10 });
      await vi.advanceTimersByTimeAsync(2 * LOG_TAIL_IDLE_MS);
      const read = await pending;

      expect(read.entries.map((wire) => wire.message)).toEqual(["older"]);
      expect(read.interruption).toBe("the controller's newest matching entry was not received");
    } finally {
      vi.useRealTimers();
    }
  });

  it("keeps the entries received before the stream fails and reports the interruption", async () => {
    const client = logClient(async function* () {
      yield entry("one");
      yield entry("two");
      throw new ConnectError("log stream reset by controller", Code.Unavailable);
    });

    const read = await client.systemServiceReadLogTail!({ tail: 10 });

    expect(read.entries.map((wire) => wire.message)).toEqual(["one", "two"]);
    expect(read.interruption).toBe("log stream reset by controller");
  });

  it("rejects as unavailable when the stream fails before any entry", async () => {
    // eslint-disable-next-line require-yield -- the controller fails before sending anything
    const client = logClient(async function* () {
      throw new ConnectError("process log stream is not configured", Code.Unavailable);
    });

    await expect(client.systemServiceReadLogTail!({ tail: 10 })).rejects.toMatchObject({
      status: 503,
      message: "process log stream is not configured",
    });
  });

  it("reports a stream that never opens as no response rather than an empty tail", async () => {
    vi.useFakeTimers();
    try {
      // eslint-disable-next-line require-yield -- the controller never sends anything
      const client = logClient(async function* (signal) {
        await untilAborted(signal);
      });

      const pending = client.systemServiceReadLogTail!({ tail: 10 });
      await vi.advanceTimersByTimeAsync(LOG_TAIL_OPEN_MS);

      await expect(pending).resolves.toEqual({ entries: [], noResponse: true });
    } finally {
      vi.useRealTimers();
    }
  });

  it("marks a read cut off by the deadline as interrupted", async () => {
    vi.useFakeTimers();
    try {
      const client = logClient(async function* (signal) {
        while (!signal.aborted) {
          yield entry("busy");
          await new Promise((resolve) => setTimeout(resolve, LOG_TAIL_IDLE_MS / 2));
        }
      });

      const pending = client.systemServiceReadLogTail!({ tail: 1000 });
      await vi.advanceTimersByTimeAsync(LOG_TAIL_DEADLINE_MS + LOG_TAIL_IDLE_MS);
      const read = await pending;

      expect(read.entries.length).toBeGreaterThan(1);
      expect(read.interruption).toBe("the controller was still sending after 5 seconds");
    } finally {
      vi.useRealTimers();
    }
  });

  it("rejects with the abort reason when the caller cancels mid-read", async () => {
    const controller = new AbortController();
    const reason = new DOMException("The operation was aborted.", "AbortError");
    const client = logClient(async function* (signal) {
      yield entry("one");
      controller.abort(reason);
      await untilAborted(signal);
    });

    await expect(client.systemServiceReadLogTail!({ tail: 10 }, { signal: controller.signal })).rejects.toBe(reason);
  });
});

it("offers local pool assignment only on the direct Connect adapter", () => {
  expect(MdkV2Adapter.fromConfig({ baseUrl: "http://ct1.example", protocol: "rest" }).poolAssignment).toBeUndefined();
  expect(MdkV2Adapter.fromConfig({ baseUrl: "http://ct1.example", protocol: "connect" }).poolAssignment).toBeDefined();
});
