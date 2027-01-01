package middleware

import (
	"github.com/block/proto-fleet/server/generated/grpc/activity/v1/activityv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/alerts/v1/alertsv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/apikey/v1/apikeyv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/auth/v1/authv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/authz/v1/authzv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/buildings/v1/buildingsv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/collection/v1/collectionv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/containers/v1/containersv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/curtailment/v1/curtailmentv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/device_set/v1/device_setv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/devicewrite/v1/devicewritev1connect"
	"github.com/block/proto-fleet/server/generated/grpc/errors/v1/errorsv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/fleetinventory/v1/fleetinventoryv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/fleetmanagement/v1/fleetmanagementv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/fleetnodeadmin/v1/fleetnodeadminv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/foremanimport/v1/foremanimportv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/frigateupdate/v1/frigateupdatev1connect"
	"github.com/block/proto-fleet/server/generated/grpc/hosted/v1/hostedv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/infrastructure/v1/infrastructurev1connect"
	"github.com/block/proto-fleet/server/generated/grpc/instance/v1/instancev1connect"
	"github.com/block/proto-fleet/server/generated/grpc/inventory/v1/inventoryv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/invitation/v1/invitationv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/maintenance/v1/maintenancev1connect"
	"github.com/block/proto-fleet/server/generated/grpc/marketdata/v1/marketdatav1connect"
	"github.com/block/proto-fleet/server/generated/grpc/minercommand/v1/minercommandv1connect"
	mininggroupsv1connect "github.com/block/proto-fleet/server/generated/grpc/mininggroups/v1/mininggroupsv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/networkinfo/v1/networkinfov1connect"
	"github.com/block/proto-fleet/server/generated/grpc/onboarding/v1/onboardingv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/pairing/v1/pairingv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/poolconfigurations/v1/poolconfigurationsv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/rollout/v1/rolloutv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/schedule/v1/schedulev1connect"
	"github.com/block/proto-fleet/server/generated/grpc/serverlog/v1/serverlogv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/sitemap/v1/sitemapv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/sites/v1/sitesv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/telemetry/v1/telemetryv1connect"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
)

// ProcedurePermissions maps gated Connect procedures to the catalog
// permission key their handler enforces via RequirePermission. The
// contract test in rpc_permissions_test.go enumerates every procedure
// registered on the production Connect server via reflection on the
// generated *ServiceHandler interfaces, and asserts each appears in
// exactly one of:
//
//   - interceptors.UnauthenticatedProcedures
//   - interceptors.FleetNodeAuthenticatedProcedures
//   - ProcedurePermissions          (gated by catalog key)
//   - AccountProcedureCapabilities (separate live account authority)
//   - ProceduresPendingMigration    (declared but not yet enforced via RequirePermission)
//
// Adding a new RPC without registering it fails the contract test
// loudly. Handlers move from ProceduresPendingMigration to
// ProcedurePermissions as they swap from RequireAdmin to
// RequirePermission.
//
// The two maps are split so the migration's progress is visible at a
// glance: shrinking ProceduresPendingMigration to zero is the exit
// criterion for retiring the legacy RequireAdmin middleware.
var ProcedurePermissions = map[string]string{
	// Shared pool operations resolve operator permission or selected-account
	// capability inside a transaction through AuthorizePoolConfiguration.
	poolconfigurationsv1connect.PoolConfigurationServiceGetHashboardPoolStatusProcedure:     authz.PermPoolRead,
	poolconfigurationsv1connect.PoolConfigurationServiceCreateConfigurationProcedure:        authz.PermPoolManage,
	poolconfigurationsv1connect.PoolConfigurationServiceGetConfigurationProcedure:           authz.PermPoolRead,
	poolconfigurationsv1connect.PoolConfigurationServiceListConfigurationsProcedure:         authz.PermPoolRead,
	poolconfigurationsv1connect.PoolConfigurationServiceDuplicateConfigurationProcedure:     authz.PermPoolManage,
	poolconfigurationsv1connect.PoolConfigurationServiceSetDefaultConfigurationProcedure:    authz.PermPoolManage,
	poolconfigurationsv1connect.PoolConfigurationServiceArchiveConfigurationProcedure:       authz.PermPoolManage,
	poolconfigurationsv1connect.PoolConfigurationServiceReviewEditProcedure:                 authz.PermPoolManage,
	poolconfigurationsv1connect.PoolConfigurationServiceTestConnectionProcedure:             authz.PermPoolManage,
	poolconfigurationsv1connect.PoolConfigurationServiceAuthorizeWorkerNameReviewsProcedure: authz.PermMinerUpdateWorkerName,
	poolconfigurationsv1connect.PoolConfigurationServiceAuthorizeReviewsProcedure:           authz.PermPoolRead,
	poolconfigurationsv1connect.PoolConfigurationServiceConfirmReviewProcedure:              authz.PermPoolRead,
	poolconfigurationsv1connect.PoolConfigurationServiceReviewAssignmentProcedure:           authz.PermPoolRead,
	poolconfigurationsv1connect.PoolConfigurationServiceGetOperationProcedure:               authz.PermPoolRead,
	poolconfigurationsv1connect.PoolConfigurationServiceGetAssignmentsProcedure:             authz.PermPoolRead,
	poolconfigurationsv1connect.PoolConfigurationServiceCheckConfigurationProcedure:         authz.PermPoolRead,
	poolconfigurationsv1connect.PoolConfigurationServiceReadDevicePoolsProcedure:            authz.PermPoolRead,
	poolconfigurationsv1connect.PoolConfigurationServiceReviewRetryProcedure:                authz.PermPoolRead,
	poolconfigurationsv1connect.PoolConfigurationServiceListOperationsProcedure:             authz.PermPoolRead,
	// Removal entry points require pool visibility; the domain service also
	// checks live equipment authority and credentials for the reviewed targets.

	maintenancev1connect.MaintenanceServiceListTicketAssetOptionsProcedure:     authz.PermMaintenanceRead,
	maintenancev1connect.MaintenanceServiceShareRepairTicketProcedure:          authz.PermMaintenanceManage,
	maintenancev1connect.MaintenanceServiceSetTicketCommentVisibilityProcedure: authz.PermMaintenanceManage,
	maintenancev1connect.MaintenanceServiceUpdateTicketTargetProcedure:         authz.PermMaintenanceManage,
	marketdatav1connect.MarketDataServiceGetMarketDataProcedure:                authz.PermFleetRead,
	// Activity log — read-only audit trail. Export is the CSV variant of
	// the same query; filter options is the lookup endpoint that drives
	// the UI's filter panel. All three sit on activity:read.
	activityv1connect.ActivityServiceListActivitiesProcedure:            authz.PermActivityRead,
	activityv1connect.ActivityServiceExportActivitiesProcedure:          authz.PermActivityRead,
	activityv1connect.ActivityServiceListActivityFilterOptionsProcedure: authz.PermActivityRead,

	maintenancev1connect.MaintenanceServiceListRepairTicketsProcedure:       authz.PermMaintenanceRead,
	maintenancev1connect.MaintenanceServiceGetRepairTicketProcedure:         authz.PermMaintenanceRead,
	maintenancev1connect.MaintenanceServiceListTicketCommentsProcedure:      authz.PermMaintenanceRead,
	maintenancev1connect.MaintenanceServiceListCompletedTicketsProcedure:    authz.PermMaintenanceRead,
	maintenancev1connect.MaintenanceServiceListAssigneesProcedure:           authz.PermMaintenanceRead,
	maintenancev1connect.MaintenanceServiceGetTicketStatsProcedure:          authz.PermMaintenanceRead,
	maintenancev1connect.MaintenanceServiceCreateRepairTicketProcedure:      authz.PermMaintenanceManage,
	maintenancev1connect.MaintenanceServiceUpdateRepairTicketProcedure:      authz.PermMaintenanceManage,
	maintenancev1connect.MaintenanceServiceBulkUpdateRepairTicketsProcedure: authz.PermMaintenanceManage,
	maintenancev1connect.MaintenanceServiceCreateTicketCommentProcedure:     authz.PermMaintenanceManage,
	maintenancev1connect.MaintenanceServiceDeleteTicketCommentProcedure:     authz.PermMaintenanceManage,

	inventoryv1connect.InventoryServiceListInventoryPartsProcedure:     authz.PermMaintenanceRead,
	inventoryv1connect.InventoryServiceGetInventoryPartProcedure:       authz.PermMaintenanceRead,
	inventoryv1connect.InventoryServiceGetInventoryInsightsProcedure:   authz.PermMaintenanceRead,
	inventoryv1connect.InventoryServiceListPartsBySiteProcedure:        authz.PermMaintenanceRead,
	inventoryv1connect.InventoryServiceCreateInventoryPartProcedure:    authz.PermMaintenanceManage,
	inventoryv1connect.InventoryServiceUpdateInventoryPartProcedure:    authz.PermMaintenanceManage,
	inventoryv1connect.InventoryServiceDeleteInventoryPartProcedure:    authz.PermMaintenanceManage,
	inventoryv1connect.InventoryServiceImportInventoryCsvProcedure:     authz.PermMaintenanceManage,
	inventoryv1connect.InventoryServiceConfirmInventoryImportProcedure: authz.PermMaintenanceManage,

	// API key management — gated by RequirePermission(PermAPIKeyManage).
	apikeyv1connect.ApiKeyServiceCreateApiKeyProcedure: authz.PermAPIKeyManage,
	apikeyv1connect.ApiKeyServiceListApiKeysProcedure:  authz.PermAPIKeyManage,
	apikeyv1connect.ApiKeyServiceRevokeApiKeyProcedure: authz.PermAPIKeyManage,

	// AuthzService — role management. Mutations gate on role:manage.
	// ListPermissions returns the catalog (no PII / no org data) but is
	// gated all the same because the catalog picker is only useful inside
	// the role editor, which itself requires role:manage; widening this
	// surface adds no UX and gives away less than zero.
	//
	// ListRoles is the exception: its handler calls
	// middleware.RequireAnyPermission with [role:manage, user:manage] so
	// the AddTeamMember modal works for the built-in ADMIN role (which
	// holds user:manage but intentionally lacks role:manage). The map
	// value below records the primary gate for classification; the
	// secondary alternate is enforced in the handler.
	authzv1connect.AuthzServiceListPermissionsProcedure:  authz.PermRoleManage,
	authzv1connect.AuthzServiceListRolesProcedure:        authz.PermRoleManage,
	authzv1connect.AuthzServiceCreateCustomRoleProcedure: authz.PermRoleManage,
	authzv1connect.AuthzServiceUpdateCustomRoleProcedure: authz.PermRoleManage,
	authzv1connect.AuthzServiceDeleteCustomRoleProcedure: authz.PermRoleManage,

	// Auth user management — gated at the handler layer via
	// RequirePermission. ListUsers previously had no role check at all;
	// it is now gated by PermUserRead (ADMIN + SUPER_ADMIN). Mutations
	// require PermUserManage; the auth domain layer additionally enforces
	// a role-hierarchy check so an ADMIN cannot create, reset, or
	// deactivate an elevated (ADMIN/SUPER_ADMIN) target.
	authv1connect.AuthServiceCreateUserProcedure:        authz.PermUserManage,
	authv1connect.AuthServiceDeactivateUserProcedure:    authz.PermUserManage,
	authv1connect.AuthServiceResetUserPasswordProcedure: authz.PermUserManage,
	authv1connect.AuthServiceUpdateUserRoleProcedure:    authz.PermUserManage,
	authv1connect.AuthServiceListUsersProcedure:         authz.PermUserRead,

	// Team invitations — user:manage at the handler; the domain layer applies
	// the same role-hierarchy check at issuance and again at acceptance.
	invitationv1connect.InvitationServiceCreateTeamInvitationProcedure: authz.PermUserManage,
	invitationv1connect.InvitationServiceListTeamInvitationsProcedure:  authz.PermUserManage,
	invitationv1connect.InvitationServiceRevokeTeamInvitationProcedure: authz.PermUserManage,
	invitationv1connect.InvitationServiceDeleteTeamInvitationProcedure: authz.PermUserManage,

	// Buildings CRUD — site:read for reads, site:manage for writes.
	// ListBuildingRacks is a building-scoped read; AssignRacksToBuilding
	// mutates the rack's building/site/zone/grid placement.
	buildingsv1connect.BuildingServiceListBuildingsProcedure:     authz.PermSiteRead,
	buildingsv1connect.BuildingServiceGetBuildingProcedure:       authz.PermSiteRead,
	buildingsv1connect.BuildingServiceListBuildingRacksProcedure: authz.PermSiteRead,
	// Placement metadata requires management at each current site, without telemetry permissions.
	containersv1connect.ContainerServiceListContainerPlacementsProcedure: authz.PermSiteManage,
	// Container lists filter each row by current-site permissions. The handler
	// also checks fleet:read and miner:read before exposing telemetry.
	containersv1connect.ContainerServiceListContainersProcedure:                authz.PermSiteRead,
	fleetinventoryv1connect.FleetInventoryServiceListInventoryProcedure:        authz.PermSiteRead,
	fleetinventoryv1connect.FleetInventoryServiceListTankOptionsProcedure:      authz.PermSiteRead,
	fleetinventoryv1connect.FleetInventoryServiceListModuleHistoryProcedure:    authz.PermSiteRead,
	fleetinventoryv1connect.FleetInventoryServiceGetModuleHashboardsProcedure:  authz.PermSiteRead,
	fleetinventoryv1connect.FleetInventoryServiceListHashboardHistoryProcedure: authz.PermSiteRead,
	containersv1connect.ContainerServiceGetMiningStatusProcedure:               authz.PermSiteRead,
	containersv1connect.ContainerServiceGetPowerTargetProcedure:                authz.PermSiteRead,
	containersv1connect.ContainerServiceSetMiningProcedure:                     authz.PermSiteRead,
	containersv1connect.ContainerServiceResumeMiningProcedure:                  authz.PermSiteRead,
	containersv1connect.ContainerServiceSetPowerTargetProcedure:                authz.PermMinerSetPowerTarget,
	containersv1connect.ContainerServiceGetContainerProcedure:                  authz.PermSiteRead,
	fleetinventoryv1connect.FleetInventoryServiceGetTankHistoryProcedure:       authz.PermSiteRead,
	// Equipment results enforce the same current-site read permissions as the
	// container. Writes also require power-target authority and all three read
	// permissions; cooling-mode is the primary classification recorded here.
	containersv1connect.ContainerServiceGetEquipmentCommandResultProcedure: authz.PermSiteRead,
	containersv1connect.ContainerServiceGetTankMiningOptionsProcedure:      authz.PermSiteRead,
	containersv1connect.ContainerServiceGetModuleMiningOptionsProcedure:    authz.PermSiteRead,
	// Handler resolves the module and enforces site, fleet and miner reads at its current site.
	containersv1connect.ContainerServiceGetModulePowerFeedProcedure: authz.PermSiteRead,
	// Handler enforces container:power_feed and the site, fleet and miner reads at the module's current site.
	containersv1connect.ContainerServiceControlModulePowerFeedProcedure: authz.PermContainerPowerFeed,
	// Handler resolves every board and enforces miner:blink_led at its current site.
	containersv1connect.ContainerServiceGetBoardIdentifyOptionsProcedure: authz.PermSiteRead,
	containersv1connect.ContainerServiceSetBoardIdentifyProcedure:        authz.PermSiteRead,
	// Handler resolves the board and enforces fleet:read and miner:read at its current site.
	// Selected accounts use GetAccountBoardASICReadings instead of this host-only stream.
	containersv1connect.ContainerServiceStreamBoardASICReadingsProcedure: authz.PermSiteRead,
	// Handler enforces miner:download_logs and the container read permissions at its current site.
	containersv1connect.ContainerServiceGetControllerLogsProcedure:         authz.PermSiteRead,
	containersv1connect.ContainerServiceListControllerAuditEventsProcedure: authz.PermSiteRead,
	// Handler enforces the same permissions at the site where the container was
	// when each snapshot was captured.
	containersv1connect.ContainerServiceListBoardRecoveryEvidenceProcedure: authz.PermSiteRead,
	containersv1connect.ContainerServiceGetBoardRecoveryEvidenceProcedure:  authz.PermSiteRead,
	// Handler enforces miner:rename and the container read permissions at its current site.
	containersv1connect.ContainerServiceRenameContainerProcedure: authz.PermMinerRename,
	// Handler enforces miner:rename and the module read permissions at its current site.
	containersv1connect.ContainerServiceRenameModuleProcedure: authz.PermMinerRename,
	// Handler resolves every tank/module and enforces the requested mining permission at its current site.
	containersv1connect.ContainerServiceSetTankMiningProcedure:             authz.PermSiteRead,
	mininggroupsv1connect.MiningGroupServiceReviewMiningProcedure:          authz.PermSiteRead,
	mininggroupsv1connect.MiningGroupServiceSetMiningProcedure:             authz.PermSiteRead,
	mininggroupsv1connect.MiningGroupServiceGetStateProcedure:              authz.PermSiteRead,
	mininggroupsv1connect.MiningGroupServiceActivateProcedure:              authz.PermSiteRead,
	mininggroupsv1connect.MiningGroupServiceDeactivateProcedure:            authz.PermSiteRead,
	mininggroupsv1connect.MiningGroupServiceReviewReturnToDefaultProcedure: authz.PermSiteRead,
	mininggroupsv1connect.MiningGroupServiceReturnToDefaultProcedure:       authz.PermSiteRead,

	// Frigate software updates. Every method enforces controller:software_update:
	// container methods at the container's site, package listing and upload at any
	// site, and package deletion organization-wide.
	frigateupdatev1connect.FrigateUpdateServiceGetSupportProcedure:    authz.PermControllerSoftwareUpdate,
	frigateupdatev1connect.FrigateUpdateServiceListPackagesProcedure:  authz.PermControllerSoftwareUpdate,
	frigateupdatev1connect.FrigateUpdateServiceDeletePackageProcedure: authz.PermControllerSoftwareUpdate,
	frigateupdatev1connect.FrigateUpdateServiceStartUpdateProcedure:   authz.PermControllerSoftwareUpdate,
	frigateupdatev1connect.FrigateUpdateServiceGetUpdateProcedure:     authz.PermControllerSoftwareUpdate,
	frigateupdatev1connect.FrigateUpdateServiceListUpdatesProcedure:   authz.PermControllerSoftwareUpdate,
	frigateupdatev1connect.FrigateUpdateServiceRetryUpdateProcedure:   authz.PermControllerSoftwareUpdate,
	frigateupdatev1connect.FrigateUpdateServiceCancelUpdateProcedure:  authz.PermControllerSoftwareUpdate,

	containersv1connect.ContainerServiceSetModuleMiningProcedure:         authz.PermSiteRead,
	containersv1connect.ContainerServiceSetEquipmentControlProcedure:     authz.PermMinerSetCoolingMode,
	containersv1connect.ContainerServiceRunDryCoolerFanReversalProcedure: authz.PermMinerSetCoolingMode,
	containersv1connect.ContainerServiceRunPlantAlarmActionProcedure:     authz.PermMinerSetCoolingMode,
	// CreateBuilding optionally seeds racks + devices atomically (#559). This
	// site:manage entry is the primary gate; when the caller opts into
	// force_clear_conflicting_rack_membership the handler adds an inline
	// rack:manage check (mirrors AssignDevicesToBuilding).
	buildingsv1connect.BuildingServiceCreateBuildingProcedure: authz.PermSiteManage,
	// CreateBuildings takes no rack/device seed, so unlike CreateBuilding
	// there is no rack:manage escalation to gate. The handler authorizes
	// against the request's target site (ResourceContext{SiteID}), which
	// site_id always carries for bulk create.
	buildingsv1connect.BuildingServiceCreateBuildingsProcedure:       authz.PermSiteManage,
	buildingsv1connect.BuildingServiceUpdateBuildingProcedure:        authz.PermSiteManage,
	buildingsv1connect.BuildingServiceDeleteBuildingProcedure:        authz.PermSiteManage,
	buildingsv1connect.BuildingServiceAssignRacksToBuildingProcedure: authz.PermSiteManage,
	// AssignDevicesToBuilding mirrors AssignDevicesToSite's gating: the
	// map entry covers the site:manage primary check; the handler
	// itself adds an inline rack:manage check when the caller opts
	// into force_clear_conflicting_rack_membership, so site-only
	// operators can't bypass rack auth via the force flag.
	buildingsv1connect.BuildingServiceAssignDevicesToBuildingProcedure: authz.PermSiteManage,
	// GetBuildingStats also calls RequirePermission(PermFleetRead) and
	// RequirePermission(PermMinerRead) inline — those gate the telemetry
	// rollup and the device_identifiers surface respectively. The map
	// entry is the primary gate (site:read = "can see this building").
	buildingsv1connect.BuildingServiceGetBuildingStatsProcedure: authz.PermSiteRead,

	// Infrastructure devices (facility fans / fan groups) — site:read
	// for reads, site:manage for writes. The handler additionally redacts
	// rack names without rack:read and requires rack:read for rack assignments
	// and site moves.
	// Unlike buildings, the handler enforces these against the device's site
	// (ResourceContext{SiteID}): Create checks the request's site,
	// Get/Update/Delete resolve the device then authorize its site
	// (Update additionally checks the target site on a move), and List
	// filters results to sites the caller can read.
	infrastructurev1connect.InfrastructureServiceListInfrastructureDevicesProcedure:  authz.PermSiteRead,
	infrastructurev1connect.InfrastructureServiceGetInfrastructureDeviceProcedure:    authz.PermSiteRead,
	infrastructurev1connect.InfrastructureServiceCreateInfrastructureDeviceProcedure: authz.PermSiteManage,
	infrastructurev1connect.InfrastructureServiceUpdateInfrastructureDeviceProcedure: authz.PermSiteManage,
	infrastructurev1connect.InfrastructureServiceDeleteInfrastructureDeviceProcedure: authz.PermSiteManage,

	// CurtailmentService — reads use curtailment:read; user-facing preview
	// and mutation flows use curtailment:manage; MQTT source settings reads are
	// also manage-gated because broker/user config and runtime health are
	// sensitive operational controls. External signal ingest uses
	// curtailment:ingest.
	curtailmentv1connect.CurtailmentServiceListCurtailmentEventsProcedure:               authz.PermCurtailmentRead,
	curtailmentv1connect.CurtailmentServiceGetCurtailmentEventProcedure:                 authz.PermCurtailmentRead,
	curtailmentv1connect.CurtailmentServiceListActiveCurtailmentsProcedure:              authz.PermCurtailmentRead,
	curtailmentv1connect.CurtailmentServicePreviewCurtailmentPlanProcedure:              authz.PermCurtailmentManage,
	curtailmentv1connect.CurtailmentServiceStartCurtailmentProcedure:                    authz.PermCurtailmentManage,
	curtailmentv1connect.CurtailmentServiceStopCurtailmentProcedure:                     authz.PermCurtailmentManage,
	curtailmentv1connect.CurtailmentServiceUpdateCurtailmentEventProcedure:              authz.PermCurtailmentManage,
	curtailmentv1connect.CurtailmentServiceAdminTerminateEventProcedure:                 authz.PermCurtailmentManage,
	curtailmentv1connect.CurtailmentServiceForceReleaseCurtailmentOwnershipProcedure:    authz.PermCurtailmentManage,
	curtailmentv1connect.CurtailmentServiceListMqttCurtailmentSourcesProcedure:          authz.PermCurtailmentManage,
	curtailmentv1connect.CurtailmentServiceGetMqttCurtailmentSourceProcedure:            authz.PermCurtailmentManage,
	curtailmentv1connect.CurtailmentServiceCreateMqttCurtailmentSourceProcedure:         authz.PermCurtailmentManage,
	curtailmentv1connect.CurtailmentServiceUpdateMqttCurtailmentSourceProcedure:         authz.PermCurtailmentManage,
	curtailmentv1connect.CurtailmentServiceTestMqttCurtailmentSourceConnectionProcedure: authz.PermCurtailmentManage,
	curtailmentv1connect.CurtailmentServiceSetMqttCurtailmentSourceEnabledProcedure:     authz.PermCurtailmentManage,
	curtailmentv1connect.CurtailmentServiceDeleteMqttCurtailmentSourceProcedure:         authz.PermCurtailmentManage,
	curtailmentv1connect.CurtailmentServiceListCurtailmentResponseProfilesProcedure:     authz.PermCurtailmentManage,
	curtailmentv1connect.CurtailmentServiceGetCurtailmentResponseProfileProcedure:       authz.PermCurtailmentManage,
	curtailmentv1connect.CurtailmentServiceCreateCurtailmentResponseProfileProcedure:    authz.PermCurtailmentManage,
	curtailmentv1connect.CurtailmentServiceUpdateCurtailmentResponseProfileProcedure:    authz.PermCurtailmentManage,
	curtailmentv1connect.CurtailmentServiceDeleteCurtailmentResponseProfileProcedure:    authz.PermCurtailmentManage,
	curtailmentv1connect.CurtailmentServiceListCurtailmentAutomationRulesProcedure:      authz.PermCurtailmentManage,
	curtailmentv1connect.CurtailmentServiceGetCurtailmentAutomationRuleProcedure:        authz.PermCurtailmentManage,
	curtailmentv1connect.CurtailmentServiceCreateCurtailmentAutomationRuleProcedure:     authz.PermCurtailmentManage,
	curtailmentv1connect.CurtailmentServiceUpdateCurtailmentAutomationRuleProcedure:     authz.PermCurtailmentManage,
	curtailmentv1connect.CurtailmentServiceSetCurtailmentAutomationRuleEnabledProcedure: authz.PermCurtailmentManage,
	curtailmentv1connect.CurtailmentServiceDeleteCurtailmentAutomationRuleProcedure:     authz.PermCurtailmentManage,
	curtailmentv1connect.CurtailmentServiceIngestCurtailmentSignalProcedure:             authz.PermCurtailmentIngest,

	// DeviceCollectionService — rack:read for reads, rack:manage for writes.
	// Collections are the legacy name for racks; the wire surface still
	// carries Collection-prefixed names while the domain has been
	// renamed.
	collectionv1connect.DeviceCollectionServiceGetCollectionProcedure:         authz.PermRackRead,
	collectionv1connect.DeviceCollectionServiceGetCollectionStatsProcedure:    authz.PermRackRead,
	collectionv1connect.DeviceCollectionServiceListCollectionsProcedure:       authz.PermRackRead,
	collectionv1connect.DeviceCollectionServiceListCollectionMembersProcedure: authz.PermRackRead,
	collectionv1connect.DeviceCollectionServiceGetDeviceCollectionsProcedure:  authz.PermRackRead,
	collectionv1connect.DeviceCollectionServiceListRackTypesProcedure:         authz.PermRackRead,
	collectionv1connect.DeviceCollectionServiceListRackZonesProcedure:         authz.PermRackRead,
	collectionv1connect.DeviceCollectionServiceGetRackSlotsProcedure:          authz.PermRackRead,
	collectionv1connect.DeviceCollectionServiceCreateCollectionProcedure:      authz.PermRackManage,
	collectionv1connect.DeviceCollectionServiceUpdateCollectionProcedure:      authz.PermRackManage,
	collectionv1connect.DeviceCollectionServiceDeleteCollectionProcedure:      authz.PermRackManage,
	collectionv1connect.DeviceCollectionServiceSaveRackProcedure:              authz.PermRackManage,
	collectionv1connect.DeviceCollectionServiceSetRackSlotPositionProcedure:   authz.PermRackManage,
	collectionv1connect.DeviceCollectionServiceClearRackSlotPositionProcedure: authz.PermRackManage,

	// DeviceSetService (racks via the new wire surface) — same mapping
	// as DeviceCollectionService; the handler is a proto-adapter shim.
	device_setv1connect.DeviceSetServiceGetDeviceSetProcedure:           authz.PermRackRead,
	device_setv1connect.DeviceSetServiceGetDeviceSetStatsProcedure:      authz.PermRackRead,
	device_setv1connect.DeviceSetServiceListDeviceSetsProcedure:         authz.PermRackRead,
	device_setv1connect.DeviceSetServiceListDeviceSetMembersProcedure:   authz.PermRackRead,
	device_setv1connect.DeviceSetServiceGetDeviceDeviceSetsProcedure:    authz.PermRackRead,
	device_setv1connect.DeviceSetServiceListRackTypesProcedure:          authz.PermRackRead,
	device_setv1connect.DeviceSetServiceListRackZonesProcedure:          authz.PermRackRead,
	device_setv1connect.DeviceSetServiceListRackZoneRefsProcedure:       authz.PermRackRead,
	device_setv1connect.DeviceSetServiceGetRackSlotsProcedure:           authz.PermRackRead,
	device_setv1connect.DeviceSetServiceCreateDeviceSetProcedure:        authz.PermRackManage,
	device_setv1connect.DeviceSetServiceUpdateDeviceSetProcedure:        authz.PermRackManage,
	device_setv1connect.DeviceSetServiceDeleteDeviceSetProcedure:        authz.PermRackManage,
	device_setv1connect.DeviceSetServiceAddDevicesToGroupProcedure:      authz.PermRackManage,
	device_setv1connect.DeviceSetServiceRemoveDevicesFromGroupProcedure: authz.PermRackManage,
	device_setv1connect.DeviceSetServiceSaveRackProcedure:               authz.PermRackManage,
	device_setv1connect.DeviceSetServiceCreateRacksProcedure:            authz.PermRackManage,
	device_setv1connect.DeviceSetServiceAssignDevicesToRackProcedure:    authz.PermRackManage,
	device_setv1connect.DeviceSetServiceSetRackSlotPositionProcedure:    authz.PermRackManage,
	device_setv1connect.DeviceSetServiceClearRackSlotPositionProcedure:  authz.PermRackManage,

	// ErrorQueryService — fleet:read; diagnostics are scoped to the org
	// and live alongside the fleet dashboard.
	errorsv1connect.ErrorQueryServiceGetErrorProcedure:        authz.PermFleetRead,
	errorsv1connect.ErrorQueryServiceQueryProcedure:           authz.PermFleetRead,
	errorsv1connect.ErrorQueryServiceListMinerErrorsProcedure: authz.PermFleetRead,
	errorsv1connect.ErrorQueryServiceWatchProcedure:           authz.PermFleetRead,

	// FleetManagementService — list/read against fleet/miner reads,
	// mutations against matching miner action keys.
	fleetmanagementv1connect.FleetManagementServiceListMinerStateSnapshotsProcedure: authz.PermMinerRead,
	fleetmanagementv1connect.FleetManagementServiceRefreshMinersProcedure:           authz.PermMinerRead,
	fleetmanagementv1connect.FleetManagementServiceGetMinerCoolingModeProcedure:     authz.PermMinerRead,
	// LookupMinerByIdentifier resolves a scanned MAC/serial to a miner for
	// the rack-assignment QR flow; handler gates on miner:read.
	fleetmanagementv1connect.FleetManagementServiceLookupMinerByIdentifierProcedure: authz.PermMinerRead,
	fleetmanagementv1connect.FleetManagementServiceGetMinerStateCountsProcedure:     authz.PermFleetRead,
	fleetmanagementv1connect.FleetManagementServiceGetMinerModelGroupsProcedure:     authz.PermFleetRead,
	fleetmanagementv1connect.FleetManagementServiceReviewWorkerNamesProcedure:       authz.PermMinerUpdateWorkerName,
	fleetmanagementv1connect.FleetManagementServiceRenameMinersProcedure:            authz.PermMinerRename,
	fleetmanagementv1connect.FleetManagementServiceDeleteMinersProcedure:            authz.PermMinerDelete,
	fleetmanagementv1connect.FleetManagementServiceExportMinerListCsvProcedure:      authz.PermMinerExportCSV,

	// FleetNodeAdminService — fully migrated. Read for the list endpoints,
	// manage for everything that mutates fleet-node state or triggers a scan.
	// ListFleetNodes also permits fleetnode:manage and miner:pair because Add
	// Miners uses a redacted projection to report degraded remote coverage.
	fleetnodeadminv1connect.FleetNodeAdminServiceCreateEnrollmentCodeProcedure:           authz.PermFleetnodeManage,
	fleetnodeadminv1connect.FleetNodeAdminServiceListFleetNodesProcedure:                 authz.PermFleetnodeRead,
	fleetnodeadminv1connect.FleetNodeAdminServiceConfirmFleetNodeProcedure:               authz.PermFleetnodeManage,
	fleetnodeadminv1connect.FleetNodeAdminServiceRevokeFleetNodeProcedure:                authz.PermFleetnodeManage,
	fleetnodeadminv1connect.FleetNodeAdminServicePairDeviceToFleetNodeProcedure:          authz.PermFleetnodeManage,
	fleetnodeadminv1connect.FleetNodeAdminServiceUnpairDeviceProcedure:                   authz.PermFleetnodeManage,
	fleetnodeadminv1connect.FleetNodeAdminServiceListFleetNodeDevicesProcedure:           authz.PermFleetnodeRead,
	fleetnodeadminv1connect.FleetNodeAdminServiceDiscoverOnFleetNodeProcedure:            authz.PermFleetnodeManage,
	fleetnodeadminv1connect.FleetNodeAdminServiceListFleetNodeDiscoveredDevicesProcedure: authz.PermFleetnodeRead,
	// Pairing through the Fleet Node admin flow requires miner:pair here and
	// fleetnode:manage in the handler.
	fleetnodeadminv1connect.FleetNodeAdminServicePairDiscoveredDevicesOnFleetNodeProcedure: authz.PermMinerPair,

	// ForemanImportService — bulk miner import flow. Gated on
	// miner:pair, the same key as the per-miner pairing endpoints —
	// Foreman import is "pair N miners we found out-of-band."
	foremanimportv1connect.ForemanImportServiceImportFromForemanProcedure: authz.PermMinerPair,
	foremanimportv1connect.ForemanImportServiceCompleteImportProcedure:    authz.PermMinerPair,
	// Customer import — creates customer accounts and allocates miners.
	// Gated on account:manage, the same permission as the Clients page.
	// The hosted accounts service does the account authorization.
	foremanimportv1connect.ForemanImportServiceListForemanClientsProcedure:    authz.PermAccountManage,
	foremanimportv1connect.ForemanImportServicePreviewCustomerImportProcedure: authz.PermAccountManage,
	foremanimportv1connect.ForemanImportServiceImportCustomersProcedure:       authz.PermAccountManage,

	// MinerCommandService — each action gates on its matching catalog
	// key. Stream/batch endpoints gate on fleet:read since they're
	// status surfaces.
	minercommandv1connect.MinerCommandServiceBlinkLEDProcedure:       authz.PermMinerBlinkLED,
	minercommandv1connect.MinerCommandServiceRebootProcedure:         authz.PermMinerReboot,
	minercommandv1connect.MinerCommandServiceStartMiningProcedure:    authz.PermMinerStartMining,
	minercommandv1connect.MinerCommandServiceStopMiningProcedure:     authz.PermMinerStopMining,
	minercommandv1connect.MinerCommandServiceSetCoolingModeProcedure: authz.PermMinerSetCoolingMode,
	minercommandv1connect.MinerCommandServiceSetPowerTargetProcedure: authz.PermMinerSetPowerTarget,
	// Primary procedure gate remains miner:firmware_update; the handler
	// also requires miner:reboot because successful installs now reboot.
	minercommandv1connect.MinerCommandServiceFirmwareUpdateProcedure:               authz.PermMinerFirmwareUpdate,
	minercommandv1connect.MinerCommandServiceDownloadLogsProcedure:                 authz.PermMinerDownloadLogs,
	minercommandv1connect.MinerCommandServiceUpdateMinerPasswordProcedure:          authz.PermMinerUpdatePassword,
	minercommandv1connect.MinerCommandServiceUnpairProcedure:                       authz.PermMinerUnpair,
	minercommandv1connect.MinerCommandServiceCheckCommandCapabilitiesProcedure:     authz.PermMinerRead,
	minercommandv1connect.MinerCommandServiceGetCommandBatchDeviceResultsProcedure: authz.PermFleetRead,
	minercommandv1connect.MinerCommandServiceGetCommandBatchLogBundleProcedure:     authz.PermMinerDownloadLogs,
	minercommandv1connect.MinerCommandServiceStreamCommandBatchUpdatesProcedure:    authz.PermFleetRead,

	// NetworkInfoService — GetNetworkInfo returns the device's own
	// IP/gateway/subnet (shown on Settings → General to every user with
	// fleet:read, including FIELD_TECH). UpdateNetworkNickname mutates the
	// site's network identity and stays on site:manage.
	networkinfov1connect.NetworkInfoServiceGetNetworkInfoProcedure:        authz.PermFleetRead,
	networkinfov1connect.NetworkInfoServiceUpdateNetworkNicknameProcedure: authz.PermSiteManage,

	alertsv1connect.ChannelServiceListChannelsProcedure:                      authz.PermAlertRead,
	alertsv1connect.ChannelServiceCreateChannelProcedure:                     authz.PermAlertManage,
	alertsv1connect.ChannelServiceUpdateChannelProcedure:                     authz.PermAlertManage,
	alertsv1connect.ChannelServiceDeleteChannelProcedure:                     authz.PermAlertManage,
	alertsv1connect.ChannelServiceTestChannelProcedure:                       authz.PermAlertManage,
	alertsv1connect.RuleServiceListRulesProcedure:                            authz.PermAlertRead,
	alertsv1connect.RuleServicePauseRuleProcedure:                            authz.PermAlertManage,
	alertsv1connect.RuleServiceResumeRuleProcedure:                           authz.PermAlertManage,
	alertsv1connect.RuleServiceCreateRuleProcedure:                           authz.PermAlertManage,
	alertsv1connect.RuleServiceUpdateRuleProcedure:                           authz.PermAlertManage,
	alertsv1connect.RuleServiceDeleteRuleProcedure:                           authz.PermAlertManage,
	alertsv1connect.RuleServiceSetRuleRoutingProcedure:                       authz.PermAlertManage,
	alertsv1connect.MaintenanceWindowServiceListMaintenanceWindowsProcedure:  authz.PermAlertRead,
	alertsv1connect.MaintenanceWindowServiceCreateMaintenanceWindowProcedure: authz.PermAlertManage,
	alertsv1connect.MaintenanceWindowServiceUpdateMaintenanceWindowProcedure: authz.PermAlertManage,
	alertsv1connect.MaintenanceWindowServiceDeleteMaintenanceWindowProcedure: authz.PermAlertManage,
	alertsv1connect.HistoryServiceListAlertsProcedure:                        authz.PermAlertRead,
	alertsv1connect.HistoryServiceListActiveAlertGroupsProcedure:             authz.PermAlertRead,

	// OnboardingService — fleet-init status. Other onboarding procedures
	// are unauthenticated (covered by UnauthenticatedProcedures).
	onboardingv1connect.OnboardingServiceGetFleetOnboardingStatusProcedure: authz.PermFleetRead,

	// PairingService — discovery + pair.
	pairingv1connect.PairingServiceDiscoverProcedure: authz.PermMinerPair,
	pairingv1connect.PairingServicePairProcedure:     authz.PermMinerPair,

	rolloutv1connect.RolloutServiceListReleaseChannelsProcedure:                   authz.PermMinerFirmwareUpdate,
	rolloutv1connect.RolloutServiceGetReleaseChannelProcedure:                     authz.PermMinerFirmwareUpdate,
	rolloutv1connect.RolloutServiceListReleaseChannelMinersProcedure:              authz.PermMinerFirmwareUpdate,
	rolloutv1connect.RolloutServiceCreateReleaseChannelProcedure:                  authz.PermMinerFirmwareUpdate,
	rolloutv1connect.RolloutServiceUpdateReleaseChannelProcedure:                  authz.PermMinerFirmwareUpdate,
	rolloutv1connect.RolloutServiceDeleteReleaseChannelProcedure:                  authz.PermMinerFirmwareUpdate,
	rolloutv1connect.RolloutServicePreviewReleaseChannelScopeProcedure:            authz.PermMinerFirmwareUpdate,
	rolloutv1connect.RolloutServiceApplyReleaseChannelFirmwareProcedure:           authz.PermMinerFirmwareUpdate,
	rolloutv1connect.RolloutServiceRollbackReleaseChannelFirmwareProcedure:        authz.PermMinerFirmwareUpdate,
	rolloutv1connect.RolloutServiceListRolloutsProcedure:                          authz.PermMinerFirmwareUpdate,
	rolloutv1connect.RolloutServiceGetRolloutProcedure:                            authz.PermMinerFirmwareUpdate,
	rolloutv1connect.RolloutServiceListRolloutDevicesProcedure:                    authz.PermMinerFirmwareUpdate,
	rolloutv1connect.RolloutServiceListMinerFirmwareHistoryProcedure:              authz.PermMinerFirmwareUpdate,
	rolloutv1connect.RolloutServiceContinueRolloutProcedure:                       authz.PermMinerFirmwareUpdate,
	rolloutv1connect.RolloutServicePauseRolloutProcedure:                          authz.PermMinerFirmwareUpdate,
	rolloutv1connect.RolloutServiceResumeRolloutProcedure:                         authz.PermMinerFirmwareUpdate,
	rolloutv1connect.RolloutServiceCancelRolloutProcedure:                         authz.PermMinerFirmwareUpdate,
	rolloutv1connect.RolloutServiceRetryFailedRolloutDevicesProcedure:             authz.PermMinerFirmwareUpdate,
	rolloutv1connect.RolloutServiceListReleaseChannelModelGroupsProcedure:         authz.PermMinerFirmwareUpdate,
	rolloutv1connect.RolloutServiceListReleaseChannelMembershipConflictsProcedure: authz.PermMinerFirmwareUpdate,
	rolloutv1connect.RolloutServicePreviewReleaseChannelFirmwareProcedure:         authz.PermMinerFirmwareUpdate,
	rolloutv1connect.RolloutServiceAdvanceRolloutProcedure:                        authz.PermMinerFirmwareUpdate,
	rolloutv1connect.RolloutServiceSkipRolloutDevicesProcedure:                    authz.PermMinerFirmwareUpdate,
	rolloutv1connect.RolloutServiceCompleteRolloutProcedure:                       authz.PermMinerFirmwareUpdate,
	rolloutv1connect.RolloutServiceListRolloutEventsProcedure:                     authz.PermMinerFirmwareUpdate,
	// SetReleaseChannelControllerSoftware additionally requires
	// controller:software_update inside the handler.
	rolloutv1connect.RolloutServiceListReleaseChannelContainersProcedure:         authz.PermMinerFirmwareUpdate,
	rolloutv1connect.RolloutServiceListReleaseChannelControllerSoftwareProcedure: authz.PermMinerFirmwareUpdate,
	rolloutv1connect.RolloutServiceSetReleaseChannelControllerSoftwareProcedure:  authz.PermMinerFirmwareUpdate,

	// ScheduleService — recurring miner actions. CreateSchedule and
	// UpdateSchedule additionally re-check the underlying miner action
	// permission (reboot / stop_mining / set_power_target) inside the
	// handler so a schedule:manage holder cannot smuggle a privileged
	// action through the scheduler.
	schedulev1connect.ScheduleServiceListSchedulesProcedure:    authz.PermScheduleRead,
	schedulev1connect.ScheduleServiceCreateScheduleProcedure:   authz.PermScheduleManage,
	schedulev1connect.ScheduleServiceUpdateScheduleProcedure:   authz.PermScheduleManage,
	schedulev1connect.ScheduleServiceDeleteScheduleProcedure:   authz.PermScheduleManage,
	schedulev1connect.ScheduleServicePauseScheduleProcedure:    authz.PermScheduleManage,
	schedulev1connect.ScheduleServiceResumeScheduleProcedure:   authz.PermScheduleManage,
	schedulev1connect.ScheduleServiceReorderSchedulesProcedure: authz.PermScheduleManage,

	// ServerLogService — gated by PermServerlogRead.
	serverlogv1connect.ServerLogServiceListServerLogsProcedure: authz.PermServerlogRead,

	// SiteMapService — full-fleet topology CSV. Export is classified
	// by miner:export_csv as the primary CSV-export gate; the handler
	// also requires org-wide site:read and rack:read because the file
	// includes site/building/rack placement across the organization.
	// Import is classified by site:manage; the handler also requires
	// org-wide rack:manage because it previews and applies full-fleet
	// placement mutations.
	sitemapv1connect.SiteMapServiceExportSiteMapCsvProcedure: authz.PermMinerExportCSV,
	sitemapv1connect.SiteMapServiceImportSiteMapCsvProcedure: authz.PermSiteManage,

	// Sites CRUD — site:read for List, site:manage for everything else.
	// ListSites also accepts maintenance:read inline because maintenance forms
	// need site IDs and names; this entry records the endpoint's primary gate.
	sitesv1connect.SiteServiceListSitesProcedure: authz.PermSiteRead,
	// CreateSite optionally seeds buildings + racks + devices atomically (#559).
	// This site:manage entry is the primary gate; when the caller opts into
	// force_clear_conflicting_rack_membership the handler adds an inline
	// rack:manage check (mirrors AssignDevicesToSite).
	sitesv1connect.SiteServiceCreateSiteProcedure:             authz.PermSiteManage,
	sitesv1connect.SiteServiceUpdateSiteProcedure:             authz.PermSiteManage,
	sitesv1connect.SiteServiceDeleteSiteProcedure:             authz.PermSiteManage,
	sitesv1connect.SiteServiceAssignDevicesToSiteProcedure:    authz.PermSiteManage,
	sitesv1connect.SiteServiceAssignBuildingsToSiteProcedure:  authz.PermSiteManage,
	sitesv1connect.SiteServiceAssignContainersToSiteProcedure: authz.PermSiteManage,
	sitesv1connect.SiteServiceAssignRacksToSiteProcedure:      authz.PermSiteManage,
	// Dedicated OT commissioning reads/writes require org-wide site:manage;
	// handlers additionally require ADMIN/SUPER_ADMIN.
	sitesv1connect.SiteServiceGetInfrastructureControlSubnetsProcedure: authz.PermSiteManage,
	sitesv1connect.SiteServiceSetInfrastructureControlSubnetsProcedure: authz.PermSiteManage,
	// GetSiteStats also calls RequirePermission(PermFleetRead) inline to
	// cover the aggregate telemetry surface (matching the gate on
	// telemetry.GetCombinedMetrics). The map entry is the primary gate.
	sitesv1connect.SiteServiceGetSiteStatsProcedure: authz.PermSiteRead,

	// TelemetryService — fleet:read for combined-metrics surfaces.
	telemetryv1connect.TelemetryServiceGetCombinedMetricsProcedure:          authz.PermFleetRead,
	telemetryv1connect.TelemetryServiceStreamCombinedMetricUpdatesProcedure: authz.PermFleetRead,

	// Device recovery also requires an interactive session in the handler.
	devicewritev1connect.DeviceWriteRecoveryServiceListBlockingOperationsProcedure: authz.PermDeviceWriteRecover,
	devicewritev1connect.DeviceWriteRecoveryServicePreviewClearProcedure:           authz.PermDeviceWriteRecover,
	devicewritev1connect.DeviceWriteRecoveryServiceClearBlockingOperationProcedure: authz.PermDeviceWriteRecover,

	// InstanceUpdateService — release visibility, channel selection, and host upgrade
	// control share one instance-administration key.
	instancev1connect.InstanceUpdateServiceGetUpdateStatusProcedure:    authz.PermInstanceUpdate,
	instancev1connect.InstanceUpdateServiceSetReleaseChannelProcedure:  authz.PermInstanceUpdate,
	instancev1connect.InstanceUpdateServiceTriggerUpgradeProcedure:     authz.PermInstanceUpdate,
	instancev1connect.InstanceUpdateServiceGetUpgradeStatusProcedure:   authz.PermInstanceUpdate,
	instancev1connect.InstanceUpdateServiceAcknowledgeUpgradeProcedure: authz.PermInstanceUpdate,
}

// ProceduresPendingMigration lists authenticated Connect procedures that
// have not yet migrated to RequirePermission. The map value is a
// brief note about the procedure's current gate — the legacy
// RequireAdmin middleware, an inline role-string check, or no gate
// at all.
//
// Adding entries to this map is a regression: every new RPC SHOULD
// declare its catalog key in ProcedurePermissions from the moment it
// ships. The contract test prevents new procedures from being added
// without classification, but it cannot tell the difference between
// "intentional pending entry" and "shipped without thinking about
// authz." Reviewers should treat any growth here as a red flag.
var ProceduresPendingMigration = map[string]string{
	authv1connect.AuthServiceGetSessionPermissionsProcedure: "session-only self-read; SessionClientPermissions",
	// Auth self-service and session procedures — caller acts on own
	// session/identity, no separate role check needed.
	authv1connect.AuthServiceGetUserAuditInfoProcedure:  "authenticated self-read, no role check",
	authv1connect.AuthServiceUpdatePasswordProcedure:    "authenticated self-write, no role check",
	authv1connect.AuthServiceUpdateUsernameProcedure:    "authenticated self-write, no role check",
	authv1connect.AuthServiceVerifyCredentialsProcedure: "authenticated self-read, no role check",
	authv1connect.AuthServiceLogoutProcedure:            "session-only; FailedPrecondition guard in handler",

	// AuthzService — assignment trio is not implemented yet. The Roles
	// management surface (Settings → Roles) does not need these; they
	// land alongside the Team-page assignment flow in a follow-up. The
	// other five RPCs are gated in ProcedurePermissions above.
	authzv1connect.AuthzServiceAssignRoleProcedure:          "UNIMPLEMENTED: lands with Team-page assignment flow",
	authzv1connect.AuthzServiceUnassignRoleProcedure:        "UNIMPLEMENTED: lands with Team-page assignment flow",
	authzv1connect.AuthzServiceListUserAssignmentsProcedure: "UNIMPLEMENTED: lands with Team-page assignment flow",

	// Sites scoped-route resolver — handler looks up the slug inside
	// the caller's org, then checks site:read against the resolved
	// site_id. Putting it in ProcedurePermissions would force the
	// same org-scoped site:read gate that this endpoint avoids.
	sitesv1connect.SiteServiceResolveSiteBySlugProcedure: "inline site:read after slug resolves to site_id",
}

// AccountProcedureCapabilities records dedicated account authorization paths.
// Zero marks workspace discovery or invitation consumption, whose authority is
// established by the live identity/token rather than a body account. Hierarchy
// operations also support explicit host account:manage; grants and site policy
// have narrowly checked host recovery or direct-parent alternatives.
var AccountProcedureCapabilities = map[string]hostedaccounts.Capabilities{
	hostedv1connect.HostedAccountServiceListAccountReportsProcedure:      hostedaccounts.View,
	hostedv1connect.HostedAccountServiceGetAccountReportProcedure:        hostedaccounts.View,
	hostedv1connect.HostedAccountServiceGenerateAccountAnalysisProcedure: hostedaccounts.GenerateReports,
	hostedv1connect.HostedAccountServiceDeleteAccountAnalysisProcedure:   hostedaccounts.ManageMembers,
	hostedv1connect.HostedAccountServiceListAccountAnalysesProcedure:     hostedaccounts.View,
	hostedv1connect.HostedAccountServiceGetAccountAnalysisProcedure:      hostedaccounts.View,
	hostedv1connect.HostedAccountServiceExportAccountAnalysisProcedure:   hostedaccounts.View,
	hostedv1connect.HostedAccountServiceExportAccountReportProcedure:     hostedaccounts.View,
	// Host reporting has its own explicit per-account preparation/publication grants.
	hostedv1connect.HostedAccountServiceListHostReportingAccountsProcedure:          0,
	hostedv1connect.HostedAccountServiceGetHostReportingSetupProcedure:              0,
	hostedv1connect.HostedAccountServiceSetHostReportingAuthorityProcedure:          0,
	hostedv1connect.HostedAccountServiceMutateHostReportingInputsProcedure:          0,
	hostedv1connect.HostedAccountServiceListHostReportingFactsProcedure:             0,
	hostedv1connect.HostedAccountServicePrepareHostReportProcedure:                  0,
	hostedv1connect.HostedAccountServicePublishHostReportProcedure:                  0,
	hostedv1connect.HostedAccountServiceListHostReportsProcedure:                    0,
	hostedv1connect.HostedAccountServiceGetHostReportProcedure:                      0,
	hostedv1connect.HostedAccountServiceRecordHostReportDeliveryProcedure:           0,
	hostedv1connect.HostedAccountServiceExportHostReportProcedure:                   0,
	hostedv1connect.HostedAccountServiceCreateHostReportRequestProcedure:            0,
	hostedv1connect.HostedAccountServiceRecordHostReportRequestFulfillmentProcedure: 0,
	hostedv1connect.HostedAccountServiceListHostReportRequestsProcedure:             0,
	hostedv1connect.HostedAccountServiceListHostReportQueueProcedure:                0,
	hostedv1connect.HostedAccountServiceAcknowledgeHostReportQueueProcedure:         0,
	hostedv1connect.HostedAccountServiceRetryHostReportQueueNotificationProcedure:   0,
	hostedv1connect.HostedAccountServiceListAccountTicketsProcedure:                 hostedaccounts.View,
	hostedv1connect.HostedAccountServiceGetAccountTicketProcedure:                   hostedaccounts.View,
	hostedv1connect.HostedAccountServiceCreateAccountTicketProcedure:                hostedaccounts.View,
	hostedv1connect.HostedAccountServiceCommentAccountTicketProcedure:               hostedaccounts.View,
	hostedv1connect.HostedAccountServiceChangeAccountTicketStatusProcedure:          hostedaccounts.View,
	hostedv1connect.HostedAccountServiceListAccountTicketAssetsProcedure:            hostedaccounts.View,
	hostedv1connect.HostedAccountServiceListAccountActivitiesProcedure:              hostedaccounts.View,
	hostedv1connect.HostedAccountServiceExportAccountActivitiesProcedure:            hostedaccounts.View,
	hostedv1connect.HostedAccountServiceGetAccountDashboardProcedure:                hostedaccounts.View,
	hostedv1connect.HostedAccountServiceGetAccountAssetDetailProcedure:              hostedaccounts.View,
	hostedv1connect.HostedAccountServiceGetAccountModuleViewProcedure:               hostedaccounts.View,
	hostedv1connect.HostedAccountServiceGetAccountBoardASICReadingsProcedure:        hostedaccounts.View,
	hostedv1connect.HostedAccountServiceGetAccountMiningSummaryProcedure:            hostedaccounts.View,
	hostedv1connect.HostedAccountServiceListAccountAssetsProcedure:                  hostedaccounts.View,
	hostedv1connect.HostedAccountServiceListAccountAssetDiscrepanciesProcedure:      hostedaccounts.Delegate,
	hostedv1connect.HostedAccountServiceAssignAccountAssetsProcedure:                hostedaccounts.Delegate,
	hostedv1connect.HostedAccountServiceCreateAccountKeyProcedure:                   hostedaccounts.View,
	hostedv1connect.HostedAccountServiceListAccountKeysProcedure:                    hostedaccounts.View,
	hostedv1connect.HostedAccountServiceRevokeAccountKeyProcedure:                   hostedaccounts.View,
	hostedv1connect.HostedAccountServiceListAccountsProcedure:                       0,
	hostedv1connect.HostedAccountServiceGetAccountProcedure:                         hostedaccounts.View,
	hostedv1connect.HostedAccountServiceListChildrenProcedure:                       hostedaccounts.Delegate,
	hostedv1connect.HostedAccountServiceCreateAccountProcedure:                      hostedaccounts.Delegate,
	hostedv1connect.HostedAccountServiceConfigureAccountProcedure:                   hostedaccounts.Delegate,
	hostedv1connect.HostedAccountServiceRenameAccountProcedure:                      hostedaccounts.ManageMembers,
	hostedv1connect.HostedAccountServiceListMembersProcedure:                        hostedaccounts.ManageMembers,
	hostedv1connect.HostedAccountServiceSetMemberRoleProcedure:                      hostedaccounts.ManageMembers,
	hostedv1connect.HostedAccountServiceRevokeMemberProcedure:                       hostedaccounts.ManageMembers,
	hostedv1connect.HostedAccountServiceListAncestorGrantsProcedure:                 hostedaccounts.ManageMembers,
	hostedv1connect.HostedAccountServiceSetAncestorGrantProcedure:                   hostedaccounts.ManageMembers,
	hostedv1connect.HostedAccountServiceRevokeAncestorGrantProcedure:                hostedaccounts.ManageMembers,
	hostedv1connect.HostedAccountServiceSetSitePolicyProcedure:                      hostedaccounts.ManageMembers,
	hostedv1connect.HostedAccountServiceGetSitePolicyProcedure:                      hostedaccounts.View,
	hostedv1connect.HostedAccountServiceListInvitationsProcedure:                    hostedaccounts.ManageMembers,
	hostedv1connect.HostedAccountServiceCreateInvitationProcedure:                   hostedaccounts.ManageMembers,
	hostedv1connect.HostedAccountServiceRevokeInvitationProcedure:                   hostedaccounts.ManageMembers,
	invitationv1connect.InvitationServiceAcceptInvitationProcedure:                  0,
	hostedv1connect.HostedAccountServiceReplaceAccountHashboardProcedure:            hostedaccounts.Delegate,
}
