import { createClient } from "@connectrpc/connect";
import { ContainerService } from "./generated/containers/v1/containers_pb";
import { DeviceWriteRecoveryService } from "./generated/devicewrite/v1/recovery_pb";
import { MiningGroupService } from "./generated/mininggroups/v1/mininggroups_pb";
import { transport } from "./transport";
import { ActivityService } from "@/protoFleet/api/generated/activity/v1/activity_pb";
import {
  ChannelService as AlertChannelService,
  HistoryService as AlertHistoryService,
  MaintenanceWindowService as AlertMaintenanceWindowService,
  RuleService as AlertRuleService,
} from "@/protoFleet/api/generated/alerts/v1/alerts_pb";
import { ApiKeyService } from "@/protoFleet/api/generated/apikey/v1/apikey_pb";
import { AuthService } from "@/protoFleet/api/generated/auth/v1/auth_pb";
import { AuthzService } from "@/protoFleet/api/generated/authz/v1/authz_pb";
import { BuildingService } from "@/protoFleet/api/generated/buildings/v1/buildings_pb";
import { CurtailmentService } from "@/protoFleet/api/generated/curtailment/v1/curtailment_pb";
import { DeviceSetService } from "@/protoFleet/api/generated/device_set/v1/device_set_pb";
import { ErrorQueryService } from "@/protoFleet/api/generated/errors/v1/errors_pb";
import { FleetInventoryService } from "@/protoFleet/api/generated/fleetinventory/v1/fleetinventory_pb";
import { FleetManagementService } from "@/protoFleet/api/generated/fleetmanagement/v1/fleetmanagement_pb";
import { FleetNodeAdminService } from "@/protoFleet/api/generated/fleetnodeadmin/v1/fleetnodeadmin_pb";
import { ForemanImportService } from "@/protoFleet/api/generated/foremanimport/v1/foremanimport_pb";
import { FrigateUpdateService } from "@/protoFleet/api/generated/frigateupdate/v1/frigateupdate_pb";
import { InfrastructureService } from "@/protoFleet/api/generated/infrastructure/v1/infrastructure_pb";
import { InstanceUpdateService } from "@/protoFleet/api/generated/instance/v1/updates_pb";
import { InventoryService } from "@/protoFleet/api/generated/inventory/v1/inventory_pb";
import { InvitationService } from "@/protoFleet/api/generated/invitation/v1/invitation_pb";
import { MaintenanceService } from "@/protoFleet/api/generated/maintenance/v1/maintenance_pb";
import { MarketDataService } from "@/protoFleet/api/generated/marketdata/v1/marketdata_pb";
import { MinerCommandService } from "@/protoFleet/api/generated/minercommand/v1/command_pb";
import { NetworkInfoService } from "@/protoFleet/api/generated/networkinfo/v1/networkinfo_pb";
import { OnboardingService } from "@/protoFleet/api/generated/onboarding/v1/onboarding_pb";
import { PairingService } from "@/protoFleet/api/generated/pairing/v1/pairing_pb";
import { RolloutService } from "@/protoFleet/api/generated/rollout/v1/rollout_pb";
import { ScheduleService } from "@/protoFleet/api/generated/schedule/v1/schedule_pb";
import { ServerLogService } from "@/protoFleet/api/generated/serverlog/v1/serverlog_pb";
import { SiteMapService } from "@/protoFleet/api/generated/sitemap/v1/sitemap_pb";
import { SiteService } from "@/protoFleet/api/generated/sites/v1/sites_pb";
import { TelemetryService } from "@/protoFleet/api/generated/telemetry/v1/telemetry_pb";

const activityClient = createClient(ActivityService, transport);
const apiKeyClient = createClient(ApiKeyService, transport);
const authClient = createClient(AuthService, transport);
const authzClient = createClient(AuthzService, transport);
const curtailmentClient = createClient(CurtailmentService, transport);
const errorQueryClient = createClient(ErrorQueryService, transport);
const networkInfoClient = createClient(NetworkInfoService, transport);
const pairingClient = createClient(PairingService, transport);
const fleetInventoryClient = createClient(FleetInventoryService, transport);
const fleetManagementClient = createClient(FleetManagementService, transport);
const fleetNodeAdminClient = createClient(FleetNodeAdminService, transport);
const onboardingClient = createClient(OnboardingService, transport);
const minerCommandClient = createClient(MinerCommandService, transport);
const scheduleClient = createClient(ScheduleService, transport);
const serverLogClient = createClient(ServerLogService, transport);
const siteMapClient = createClient(SiteMapService, transport);
const deviceSetClient = createClient(DeviceSetService, transport);
const telemetryClient = createClient(TelemetryService, transport);
const foremanImportClient = createClient(ForemanImportService, transport);
const frigateUpdateClient = createClient(FrigateUpdateService, transport);
const infrastructureClient = createClient(InfrastructureService, transport);
const sitesClient = createClient(SiteService, transport);
const buildingsClient = createClient(BuildingService, transport);
const alertChannelClient = createClient(AlertChannelService, transport);
const alertRuleClient = createClient(AlertRuleService, transport);
const alertMaintenanceWindowClient = createClient(AlertMaintenanceWindowService, transport);
const alertHistoryClient = createClient(AlertHistoryService, transport);
const instanceUpdateClient = createClient(InstanceUpdateService, transport);
const inventoryClient = createClient(InventoryService, transport);
const invitationClient = createClient(InvitationService, transport);
const maintenanceClient = createClient(MaintenanceService, transport);
const marketDataClient = createClient(MarketDataService, transport);
const rolloutClient = createClient(RolloutService, transport);

export {
  alertChannelClient,
  alertRuleClient,
  alertMaintenanceWindowClient,
  alertHistoryClient,
  activityClient,
  apiKeyClient,
  authClient,
  authzClient,
  buildingsClient,
  curtailmentClient,
  deviceSetClient,
  errorQueryClient,
  networkInfoClient,
  pairingClient,
  fleetInventoryClient,
  fleetManagementClient,
  fleetNodeAdminClient,
  infrastructureClient,
  inventoryClient,
  invitationClient,
  maintenanceClient,
  marketDataClient,
  onboardingClient,
  minerCommandClient,
  scheduleClient,
  serverLogClient,
  siteMapClient,
  sitesClient,
  telemetryClient,
  instanceUpdateClient,
  rolloutClient,
  foremanImportClient,
  frigateUpdateClient,
};

export const containersClient = createClient(ContainerService, transport);

export const miningGroupsClient = createClient(MiningGroupService, transport);

export const deviceWriteRecoveryClient = createClient(DeviceWriteRecoveryService, transport);
