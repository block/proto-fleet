export { default as useMinerStore } from "./useMinerStore";

export type {
  Measurement,
  DisplayMetricUnit,
  AsicHardwareData,
  HashboardHardwareData,
  MinerHardwareData,
  ControlBoardHardwareData,
  AsicData,
  HashboardData,
  MinerData,
  PsuHardwareData,
  FanHardwareData,
  FanData,
} from "./types";

export type { MetricTimeSeries, MetricTelemetry } from "./contract";

export {
  convertValueUnits,
  formatValue,
  convertAndFormatMeasurement,
  temperatureDisplayUnit,
} from "./utils/telemetryUtils";

export { getAsicId } from "./utils/getAsicId";
export { getFanId, getHashboardId, getPsuId } from "./utils/entityIds";
export { getAsicName } from "./utils/getAsicName";
export {
  getContainerAsicLabel,
  CONTAINER_HASHBOARD_COLUMNS,
  CONTAINER_HASHBOARD_ROWS,
  CONTAINER_HASHBOARD_ROW_LETTERS,
} from "./utils/containerHashboardLayout";

export {
  useMiner,
  useMinerHashboard,
  useMinerHashboardAsics,
  useMinerFan,
  useChartDataForMetric,
  useAsicDataTransform,
} from "./hooks/useMiner";
export type { KpiChartSeries, KpiMetricName } from "./hooks/kpiChartData";

export { useHashboardTelemetry, useFansTelemetry, useCoolingMode } from "./hooks/useTelemetry";

export {
  useDuration,
  useSetDuration,
  useActiveChartLines,
  useSetActiveChartLines,
  useTheme,
  useDeviceTheme,
  useSetTheme,
  useSetDeviceTheme,
  useTemperatureUnit,
  useSetTemperatureUnit,
  useFlowUnit,
  useSetFlowUnit,
  useShowLoginModal,
  useDismissedLoginModal,
  usePausedAuthAction,
  useSetShowLoginModal,
  useSetDismissedLoginModal,
  useSetPausedAuthAction,
} from "./hooks/useUI";

export type { Theme, ThemeColor, TemperatureUnit } from "./types";

export {
  useMinerHardware,
  useHashboardsHardware,
  useHashboardSerialsByBay,
  useHashboardHardware,
  useBayCount,
  useSlotsPerBay,
  useHashboardSlot,
  useControlBoard,
  usePsuIds,
  useFanIds,
} from "./hooks/useHardware";

export {
  useMiningStatus,
  useIsWarmingUp,
  useIsSleeping,
  useIsMining,
  useIsAwake,
  useMinerErrors,
  useOnboarded,
  usePasswordSet,
  useDefaultPasswordActive,
  useWakeDialog,
  useSetMiningStatus,
  useSetErrors,
  useSetOnboarded,
  useSetPasswordSet,
  useSetDefaultPasswordActive,
  useShowWakeDialog,
  useHideWakeDialog,
  useGroupedErrors,
  useErrorsByComponent,
  useErrors,
  useHasIssues,
} from "./hooks/useMinerStatus";

export { usePoolsInfo, useSetPoolsInfo } from "./hooks/usePools";

export {
  useSystemInfo,
  useProductName,
  useOSVersion,
  useFwUpdateStatus,
  useSystemTagValue,
  useSystemInfoPending,
  useSystemInfoError,
  useIsProtoRig,
  useDeviceType,
  useReportedDeviceType,
  useModuleModel,
  useIsWebServerRunning,
  useIsMiningDriverRunning,
  useFirmwareUpdateInstalling,
  useSetSystemInfo,
  useSetSystemTag,
  useSetSystemInfoError,
  useSetSystemInfoPending,
} from "./hooks/useSystemInfo";

export {
  useNetworkInfo,
  useIpAddress,
  useMacAddress,
  useNetworkInfoPending,
  useNetworkInfoError,
  useSetNetworkInfo,
  useSetNetworkInfoError,
  useSetNetworkInfoPending,
} from "./hooks/useNetworkInfo";

export type { MiningStatus } from "./contract";
export type { MinerError, ErrorSource } from "./types";

export { useSetAuthTokens, useAuthErrors, useAccessToken } from "./hooks/useAuth";

export { useAuthRetry } from "./hooks/useAuthRetry";

export { AUTH_ACTIONS } from "./types";
export type { AuthAction } from "./types";

export {
  useMiningTargetValue,
  useMiningTargetDefault,
  useMiningTargetPerformanceMode,
  useMiningTargetBounds,
  useMiningTargetStatus,
  useMiningTargetPending,
  useMiningTargetError,
  useSetMiningTargetPending,
  useSetMiningTargetError,
  useSetMiningTargetFromResponse,
} from "./hooks/useMiningTarget";
