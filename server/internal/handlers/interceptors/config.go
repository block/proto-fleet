package interceptors

import (
	"github.com/block/proto-fleet/server/generated/grpc/alerts/v1/alertsv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/apikey/v1/apikeyv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/auth/v1/authv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/authz/v1/authzv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/containers/v1/containersv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/curtailment/v1/curtailmentv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/devicewrite/v1/devicewritev1connect"
	"github.com/block/proto-fleet/server/generated/grpc/fleetmanagement/v1/fleetmanagementv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/fleetnodeadmin/v1/fleetnodeadminv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1/fleetnodegatewayv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/foremanimport/v1/foremanimportv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/hosted/v1/hostedv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/infrastructure/v1/infrastructurev1connect"
	"github.com/block/proto-fleet/server/generated/grpc/instance/v1/instancev1connect"
	"github.com/block/proto-fleet/server/generated/grpc/invitation/v1/invitationv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/minercommand/v1/minercommandv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/onboarding/v1/onboardingv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/pairing/v1/pairingv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/poolconfigurations/v1/poolconfigurationsv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/serverlog/v1/serverlogv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/sitemap/v1/sitemapv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/sites/v1/sitesv1connect"
)

// RedactedRequestProcedures lists procedures whose requests contain secrets
// (passwords, pool credentials, provider attestations) and must not be
// logged at debug level. Errors can echo request input, so error logs record
// only the RPC code for these procedures.
var RedactedRequestProcedures = []string{
	pairingv1connect.PairingServicePairProcedure,
	poolconfigurationsv1connect.PoolConfigurationServiceAuthorizeReviewsProcedure,
	poolconfigurationsv1connect.PoolConfigurationServiceAuthorizeWorkerNameReviewsProcedure,
	poolconfigurationsv1connect.PoolConfigurationServiceConfirmReviewProcedure,
	poolconfigurationsv1connect.PoolConfigurationServiceCreateConfigurationProcedure,
	poolconfigurationsv1connect.PoolConfigurationServiceReviewEditProcedure,
	poolconfigurationsv1connect.PoolConfigurationServiceTestConnectionProcedure,

	invitationv1connect.InvitationServicePreviewInvitationProcedure,
	invitationv1connect.InvitationServiceRegisterInvitedUserProcedure,
	invitationv1connect.InvitationServiceAcceptInvitationProcedure,
	authv1connect.AuthServiceAuthenticateProcedure,
	authv1connect.AuthServiceUpdatePasswordProcedure,
	authv1connect.AuthServiceVerifyCredentialsProcedure,
	curtailmentv1connect.CurtailmentServiceCreateMqttCurtailmentSourceProcedure,
	curtailmentv1connect.CurtailmentServiceUpdateMqttCurtailmentSourceProcedure,
	curtailmentv1connect.CurtailmentServiceTestMqttCurtailmentSourceConnectionProcedure,
	curtailmentv1connect.CurtailmentServiceIngestCurtailmentSignalProcedure,
	fleetmanagementv1connect.FleetManagementServiceReviewWorkerNamesProcedure,
	onboardingv1connect.OnboardingServiceCreateAdminLoginProcedure,
	minercommandv1connect.MinerCommandServiceUpdateMinerPasswordProcedure,
	fleetnodegatewayv1connect.FleetNodeGatewayServiceRegisterProcedure,
	fleetnodegatewayv1connect.FleetNodeGatewayServiceBeginAuthHandshakeProcedure,
	fleetnodegatewayv1connect.FleetNodeGatewayServiceCompleteAuthHandshakeProcedure,
	fleetnodegatewayv1connect.FleetNodeGatewayServiceUploadHeartbeatProcedure,
	// PairDiscoveredDevicesOnFleetNode carries miner credentials (username/password)
	// in the request body.
	fleetnodeadminv1connect.FleetNodeAdminServicePairDiscoveredDevicesOnFleetNodeProcedure,
	// ImportSiteMapCsv carries fleet topology plus miner identifiers, IPs, and
	// MAC addresses in the request body.
	sitemapv1connect.SiteMapServiceImportSiteMapCsvProcedure,
	foremanimportv1connect.ForemanImportServiceImportFromForemanProcedure,
	foremanimportv1connect.ForemanImportServiceCompleteImportProcedure,
	foremanimportv1connect.ForemanImportServiceListForemanClientsProcedure,
	foremanimportv1connect.ForemanImportServicePreviewCustomerImportProcedure,
	foremanimportv1connect.ForemanImportServiceImportCustomersProcedure,
	alertsv1connect.ChannelServiceCreateChannelProcedure,
	alertsv1connect.ChannelServiceUpdateChannelProcedure,
	alertsv1connect.ChannelServiceTestChannelProcedure,
	// Site control-subnet commissioning carries OT topology.
	sitesv1connect.SiteServiceSetInfrastructureControlSubnetsProcedure,
}

// RedactedResponseProcedures lists procedures whose responses contain secrets
// (API keys, temporary passwords) and must not be logged at debug level.
var RedactedResponseProcedures = []string{
	hostedv1connect.HostedAccountServiceCreateAccountKeyProcedure,
	hostedv1connect.HostedAccountServiceCreateInvitationProcedure,
	invitationv1connect.InvitationServiceCreateTeamInvitationProcedure,
	apikeyv1connect.ApiKeyServiceCreateApiKeyProcedure,
	authv1connect.AuthServiceCreateUserProcedure,
	authv1connect.AuthServiceResetUserPasswordProcedure,
	fleetnodegatewayv1connect.FleetNodeGatewayServiceBeginAuthHandshakeProcedure,
	fleetnodegatewayv1connect.FleetNodeGatewayServiceCompleteAuthHandshakeProcedure,
	fleetnodeadminv1connect.FleetNodeAdminServiceCreateEnrollmentCodeProcedure,
	fleetnodeadminv1connect.FleetNodeAdminServiceConfirmFleetNodeProcedure,
	fleetnodeadminv1connect.FleetNodeAdminServiceListFleetNodesProcedure,
	serverlogv1connect.ServerLogServiceListServerLogsProcedure,
	// Update status exposes the instance patch level and a copy-paste host
	// command. Upgrade operations can additionally expose raw host errors,
	// recovery commands, and log paths. Keep that operational metadata out of
	// debug response logs.
	instancev1connect.InstanceUpdateServiceGetUpdateStatusProcedure,
	instancev1connect.InstanceUpdateServiceTriggerUpgradeProcedure,
	instancev1connect.InstanceUpdateServiceGetUpgradeStatusProcedure,
	instancev1connect.InstanceUpdateServiceAcknowledgeUpgradeProcedure,
}

// SessionOnlyProcedures lists procedures that require session-cookie auth and
// must reject API-key auth. This covers all credential and user management
// endpoints to prevent a leaked API key from escalating to interactive
// credentials or modifying user accounts.
var SessionOnlyProcedures = []string{
	authv1connect.AuthServiceGetSessionPermissionsProcedure,
	devicewritev1connect.DeviceWriteRecoveryServiceListBlockingOperationsProcedure,
	devicewritev1connect.DeviceWriteRecoveryServicePreviewClearProcedure,
	devicewritev1connect.DeviceWriteRecoveryServiceClearBlockingOperationProcedure,

	hostedv1connect.HostedAccountServiceListAccountReportsProcedure,
	hostedv1connect.HostedAccountServiceGetAccountReportProcedure,
	hostedv1connect.HostedAccountServiceGenerateAccountAnalysisProcedure,
	hostedv1connect.HostedAccountServiceDeleteAccountAnalysisProcedure,
	hostedv1connect.HostedAccountServiceListAccountAnalysesProcedure,
	hostedv1connect.HostedAccountServiceGetAccountAnalysisProcedure,
	hostedv1connect.HostedAccountServiceExportAccountAnalysisProcedure,
	hostedv1connect.HostedAccountServiceExportAccountReportProcedure,
	hostedv1connect.HostedAccountServiceListHostReportingAccountsProcedure,
	hostedv1connect.HostedAccountServiceGetHostReportingSetupProcedure,
	hostedv1connect.HostedAccountServiceSetHostReportingAuthorityProcedure,
	hostedv1connect.HostedAccountServiceMutateHostReportingInputsProcedure,
	hostedv1connect.HostedAccountServiceListHostReportingFactsProcedure,
	hostedv1connect.HostedAccountServicePrepareHostReportProcedure,
	hostedv1connect.HostedAccountServicePublishHostReportProcedure,
	hostedv1connect.HostedAccountServiceListHostReportsProcedure,
	hostedv1connect.HostedAccountServiceGetHostReportProcedure,
	hostedv1connect.HostedAccountServiceRecordHostReportDeliveryProcedure,
	hostedv1connect.HostedAccountServiceExportHostReportProcedure,
	hostedv1connect.HostedAccountServiceCreateHostReportRequestProcedure,
	hostedv1connect.HostedAccountServiceRecordHostReportRequestFulfillmentProcedure,
	hostedv1connect.HostedAccountServiceListHostReportRequestsProcedure,
	hostedv1connect.HostedAccountServiceListHostReportQueueProcedure,
	hostedv1connect.HostedAccountServiceAcknowledgeHostReportQueueProcedure,
	hostedv1connect.HostedAccountServiceRetryHostReportQueueNotificationProcedure,
	poolconfigurationsv1connect.PoolConfigurationServiceAuthorizeWorkerNameReviewsProcedure,
	hostedv1connect.HostedAccountServiceListAccountActivitiesProcedure,
	hostedv1connect.HostedAccountServiceExportAccountActivitiesProcedure,
	hostedv1connect.HostedAccountServiceGetAccountDashboardProcedure,
	hostedv1connect.HostedAccountServiceGetAccountAssetDetailProcedure,
	hostedv1connect.HostedAccountServiceGetAccountModuleViewProcedure,
	hostedv1connect.HostedAccountServiceGetAccountBoardASICReadingsProcedure,
	hostedv1connect.HostedAccountServiceGetAccountMiningSummaryProcedure,
	hostedv1connect.HostedAccountServiceListAccountAssetDiscrepanciesProcedure,
	hostedv1connect.HostedAccountServiceAssignAccountAssetsProcedure,
	hostedv1connect.HostedAccountServiceReplaceAccountHashboardProcedure,
	hostedv1connect.HostedAccountServiceCreateAccountKeyProcedure,
	hostedv1connect.HostedAccountServiceListAccountKeysProcedure,
	hostedv1connect.HostedAccountServiceRevokeAccountKeyProcedure,
	// Account administration and key lifecycle require an interactive session.
	hostedv1connect.HostedAccountServiceListAccountsProcedure,
	hostedv1connect.HostedAccountServiceListChildrenProcedure,
	hostedv1connect.HostedAccountServiceCreateAccountProcedure,
	hostedv1connect.HostedAccountServiceConfigureAccountProcedure,
	hostedv1connect.HostedAccountServiceRenameAccountProcedure,
	hostedv1connect.HostedAccountServiceListMembersProcedure,
	hostedv1connect.HostedAccountServiceSetMemberRoleProcedure,
	hostedv1connect.HostedAccountServiceRevokeMemberProcedure,
	hostedv1connect.HostedAccountServiceListAncestorGrantsProcedure,
	hostedv1connect.HostedAccountServiceSetAncestorGrantProcedure,
	hostedv1connect.HostedAccountServiceRevokeAncestorGrantProcedure,
	hostedv1connect.HostedAccountServiceSetSitePolicyProcedure,
	hostedv1connect.HostedAccountServiceListInvitationsProcedure,
	hostedv1connect.HostedAccountServiceCreateInvitationProcedure,
	hostedv1connect.HostedAccountServiceRevokeInvitationProcedure,
	// Team invitations mint login access; acceptance binds the signed-in login.
	invitationv1connect.InvitationServiceCreateTeamInvitationProcedure,
	invitationv1connect.InvitationServiceListTeamInvitationsProcedure,
	invitationv1connect.InvitationServiceRevokeTeamInvitationProcedure,
	invitationv1connect.InvitationServiceDeleteTeamInvitationProcedure,
	invitationv1connect.InvitationServiceAcceptInvitationProcedure,
	// API key lifecycle — prevents self-replication from a leaked key
	apikeyv1connect.ApiKeyServiceCreateApiKeyProcedure,
	apikeyv1connect.ApiKeyServiceListApiKeysProcedure,
	apikeyv1connect.ApiKeyServiceRevokeApiKeyProcedure,
	// Auth and user management endpoints remain session-only to keep interactive
	// account management scoped to an authenticated browser session.
	// Note: Logout is NOT listed here — it has its own FailedPrecondition guard
	// in the handler that returns a more actionable error message.
	authv1connect.AuthServiceGetUserAuditInfoProcedure,
	authv1connect.AuthServiceUpdatePasswordProcedure,
	authv1connect.AuthServiceUpdateUsernameProcedure,
	authv1connect.AuthServiceCreateUserProcedure,
	authv1connect.AuthServiceListUsersProcedure,
	authv1connect.AuthServiceResetUserPasswordProcedure,
	authv1connect.AuthServiceDeactivateUserProcedure,
	authv1connect.AuthServiceUpdateUserRoleProcedure,
	authv1connect.AuthServiceVerifyCredentialsProcedure,
	// AuthzService role management mutates RBAC state — granting, editing,
	// or removing permission bundles assigned to users. A leaked API key
	// with role:manage would otherwise be able to persistently widen its
	// own (or others') effective permissions. Listing surfaces are
	// session-only too: the catalog + role list are only useful inside
	// the browser role editor, and keeping the surface uniform stops the
	// next reviewer from having to think about why mutations are
	// session-only but reads aren't.
	authzv1connect.AuthzServiceListPermissionsProcedure,
	authzv1connect.AuthzServiceListRolesProcedure,
	authzv1connect.AuthzServiceCreateCustomRoleProcedure,
	authzv1connect.AuthzServiceUpdateCustomRoleProcedure,
	authzv1connect.AuthzServiceDeleteCustomRoleProcedure,
	// FleetNodeAdminService mints credentials (enrollment codes, fleet node
	// api_keys) and exposes operator-only fleet metadata. Restrict to
	// interactive browser sessions so a leaked user api_key cannot bootstrap
	// rogue fleet nodes.
	fleetnodeadminv1connect.FleetNodeAdminServiceCreateEnrollmentCodeProcedure,
	fleetnodeadminv1connect.FleetNodeAdminServiceListFleetNodesProcedure,
	fleetnodeadminv1connect.FleetNodeAdminServiceConfirmFleetNodeProcedure,
	fleetnodeadminv1connect.FleetNodeAdminServiceRevokeFleetNodeProcedure,
	fleetnodeadminv1connect.FleetNodeAdminServicePairDeviceToFleetNodeProcedure,
	fleetnodeadminv1connect.FleetNodeAdminServiceUnpairDeviceProcedure,
	fleetnodeadminv1connect.FleetNodeAdminServiceListFleetNodeDevicesProcedure,
	fleetnodeadminv1connect.FleetNodeAdminServiceDiscoverOnFleetNodeProcedure,
	fleetnodeadminv1connect.FleetNodeAdminServiceListFleetNodeDiscoveredDevicesProcedure,
	fleetnodeadminv1connect.FleetNodeAdminServicePairDiscoveredDevicesOnFleetNodeProcedure,
	// AdminTerminateEvent forces a non-terminal event to a terminal state and
	// is session-only. Paired with handler-side requireAdminFromContext in
	// handlers/curtailment/handler.go; neither check alone is sufficient.
	curtailmentv1connect.CurtailmentServiceAdminTerminateEventProcedure,
	curtailmentv1connect.CurtailmentServiceForceReleaseCurtailmentOwnershipProcedure,
	// MQTT source credential RPCs carry or exercise broker passwords and should
	// only be reachable from interactive admin sessions, not API keys.
	curtailmentv1connect.CurtailmentServiceCreateMqttCurtailmentSourceProcedure,
	curtailmentv1connect.CurtailmentServiceUpdateMqttCurtailmentSourceProcedure,
	curtailmentv1connect.CurtailmentServiceTestMqttCurtailmentSourceConnectionProcedure,
	// Infrastructure devices are the OT control surface: writes change
	// which physical fans curtailment can drive, and manage-level reads
	// expose driver_config (the OT network map). Session-only across all
	// five procedures — uniform surface, same rationale as the authz
	// entries above; no API-key automation consumes this service (the
	// in-process reconciler bypasses the transport interceptors).
	infrastructurev1connect.InfrastructureServiceListInfrastructureDevicesProcedure,
	infrastructurev1connect.InfrastructureServiceGetInfrastructureDeviceProcedure,
	infrastructurev1connect.InfrastructureServiceCreateInfrastructureDeviceProcedure,
	infrastructurev1connect.InfrastructureServiceUpdateInfrastructureDeviceProcedure,
	infrastructurev1connect.InfrastructureServiceDeleteInfrastructureDeviceProcedure,
	// Per-site OT control-subnet commissioning is an interactive admin
	// operation. The read is equally sensitive and has no API-key consumer.
	sitesv1connect.SiteServiceGetInfrastructureControlSubnetsProcedure,
	sitesv1connect.SiteServiceSetInfrastructureControlSubnetsProcedure,
	serverlogv1connect.ServerLogServiceListServerLogsProcedure,
	alertsv1connect.ChannelServiceListChannelsProcedure,
	alertsv1connect.ChannelServiceCreateChannelProcedure,
	alertsv1connect.ChannelServiceUpdateChannelProcedure,
	alertsv1connect.ChannelServiceDeleteChannelProcedure,
	alertsv1connect.ChannelServiceTestChannelProcedure,
	alertsv1connect.RuleServiceListRulesProcedure,
	alertsv1connect.RuleServicePauseRuleProcedure,
	alertsv1connect.RuleServiceResumeRuleProcedure,
	alertsv1connect.RuleServiceCreateRuleProcedure,
	alertsv1connect.RuleServiceUpdateRuleProcedure,
	alertsv1connect.RuleServiceDeleteRuleProcedure,
	alertsv1connect.RuleServiceSetRuleRoutingProcedure,
	alertsv1connect.MaintenanceWindowServiceListMaintenanceWindowsProcedure,
	alertsv1connect.MaintenanceWindowServiceCreateMaintenanceWindowProcedure,
	alertsv1connect.MaintenanceWindowServiceUpdateMaintenanceWindowProcedure,
	alertsv1connect.MaintenanceWindowServiceDeleteMaintenanceWindowProcedure,
	alertsv1connect.HistoryServiceListAlertsProcedure,
	alertsv1connect.HistoryServiceListActiveAlertGroupsProcedure,
	// The updates surface is session-only across every procedure —
	// uniform surface, same rationale as the authz entries above. Update
	// status and the install command describe the instance's patch level,
	// SetReleaseChannel changes which builds every operator is offered,
	// and no API-key automation consumes this service.
	instancev1connect.InstanceUpdateServiceGetUpdateStatusProcedure,
	instancev1connect.InstanceUpdateServiceSetReleaseChannelProcedure,
	instancev1connect.InstanceUpdateServiceTriggerUpgradeProcedure,
	instancev1connect.InstanceUpdateServiceGetUpgradeStatusProcedure,
	instancev1connect.InstanceUpdateServiceAcknowledgeUpgradeProcedure,
	// The customer import creates customer accounts and allocates miners.
	// Account administration requires session authentication.
	foremanimportv1connect.ForemanImportServiceListForemanClientsProcedure,
	foremanimportv1connect.ForemanImportServicePreviewCustomerImportProcedure,
	foremanimportv1connect.ForemanImportServiceImportCustomersProcedure,
}

var UnauthenticatedProcedures = []string{
	// The bearer invitation token is validated by the dedicated handler.
	invitationv1connect.InvitationServicePreviewInvitationProcedure,
	invitationv1connect.InvitationServiceRegisterInvitedUserProcedure,
	"/health",
	"/grpc.reflection.v1alpha.ServerReflection/ServerReflectionInfo",
	authv1connect.AuthServiceAuthenticateProcedure,
	onboardingv1connect.OnboardingServiceCreateAdminLoginProcedure,
	onboardingv1connect.OnboardingServiceGetFleetInitStatusProcedure,
	// Bootstrap RPCs: the fleet node has no session_token yet. Register
	// validates an enrollment_token in the body; the handshake validates an
	// api_key.
	fleetnodegatewayv1connect.FleetNodeGatewayServiceRegisterProcedure,
	fleetnodegatewayv1connect.FleetNodeGatewayServiceBeginAuthHandshakeProcedure,
	fleetnodegatewayv1connect.FleetNodeGatewayServiceCompleteAuthHandshakeProcedure,
}

// FleetNodeAuthenticatedProcedures lists procedures gated by FleetNodeAuthInterceptor
// (Authorization: Bearer <session_token>). The user-session AuthInterceptor
// short-circuits these so the two interceptors don't fight over the same
// procedure.
var FleetNodeAuthenticatedProcedures = []string{
	fleetnodegatewayv1connect.FleetNodeGatewayServiceUploadTelemetryProcedure,
	fleetnodegatewayv1connect.FleetNodeGatewayServiceUploadEventsProcedure,
	fleetnodegatewayv1connect.FleetNodeGatewayServiceUploadHeartbeatProcedure,
	fleetnodegatewayv1connect.FleetNodeGatewayServiceControlStreamProcedure,
	fleetnodegatewayv1connect.FleetNodeGatewayServiceUploadCommandArtifactProcedure,
	fleetnodegatewayv1connect.FleetNodeGatewayServiceDownloadCommandArtifactProcedure,
	fleetnodegatewayv1connect.FleetNodeGatewayServiceReportDiscoveredDevicesProcedure,
	fleetnodegatewayv1connect.FleetNodeGatewayServiceReportPairedDevicesProcedure,
}

// SensitiveBodyProcedures lists RPCs whose request/response bodies must not be
// logged, even at debug level, because they contain secrets (e.g., API keys).
// For streaming RPCs, this also suppresses individual message bodies in
// loggingStreamingHandlerConn.
var SensitiveBodyProcedures = map[string]bool{
	devicewritev1connect.DeviceWriteRecoveryServiceListBlockingOperationsProcedure: true,
	devicewritev1connect.DeviceWriteRecoveryServicePreviewClearProcedure:           true,
	devicewritev1connect.DeviceWriteRecoveryServiceClearBlockingOperationProcedure: true,

	hostedv1connect.HostedAccountServiceListAccountReportsProcedure:                         true,
	hostedv1connect.HostedAccountServiceGetAccountReportProcedure:                           true,
	hostedv1connect.HostedAccountServiceGenerateAccountAnalysisProcedure:                    true,
	hostedv1connect.HostedAccountServiceDeleteAccountAnalysisProcedure:                      true,
	hostedv1connect.HostedAccountServiceListAccountAnalysesProcedure:                        true,
	hostedv1connect.HostedAccountServiceGetAccountAnalysisProcedure:                         true,
	hostedv1connect.HostedAccountServiceExportAccountAnalysisProcedure:                      true,
	hostedv1connect.HostedAccountServiceExportAccountReportProcedure:                        true,
	hostedv1connect.HostedAccountServiceListHostReportingAccountsProcedure:                  true,
	hostedv1connect.HostedAccountServiceGetHostReportingSetupProcedure:                      true,
	hostedv1connect.HostedAccountServiceSetHostReportingAuthorityProcedure:                  true,
	hostedv1connect.HostedAccountServiceMutateHostReportingInputsProcedure:                  true,
	hostedv1connect.HostedAccountServiceListHostReportingFactsProcedure:                     true,
	hostedv1connect.HostedAccountServicePrepareHostReportProcedure:                          true,
	hostedv1connect.HostedAccountServicePublishHostReportProcedure:                          true,
	hostedv1connect.HostedAccountServiceListHostReportsProcedure:                            true,
	hostedv1connect.HostedAccountServiceGetHostReportProcedure:                              true,
	hostedv1connect.HostedAccountServiceRecordHostReportDeliveryProcedure:                   true,
	hostedv1connect.HostedAccountServiceExportHostReportProcedure:                           true,
	hostedv1connect.HostedAccountServiceCreateHostReportRequestProcedure:                    true,
	hostedv1connect.HostedAccountServiceRecordHostReportRequestFulfillmentProcedure:         true,
	hostedv1connect.HostedAccountServiceListHostReportRequestsProcedure:                     true,
	hostedv1connect.HostedAccountServiceListHostReportQueueProcedure:                        true,
	hostedv1connect.HostedAccountServiceAcknowledgeHostReportQueueProcedure:                 true,
	hostedv1connect.HostedAccountServiceRetryHostReportQueueNotificationProcedure:           true,
	poolconfigurationsv1connect.PoolConfigurationServiceConfirmReviewProcedure:              true,
	poolconfigurationsv1connect.PoolConfigurationServiceCreateConfigurationProcedure:        true,
	poolconfigurationsv1connect.PoolConfigurationServiceReviewEditProcedure:                 true,
	poolconfigurationsv1connect.PoolConfigurationServiceTestConnectionProcedure:             true,
	poolconfigurationsv1connect.PoolConfigurationServiceAuthorizeWorkerNameReviewsProcedure: true,

	hostedv1connect.HostedAccountServiceListAccountActivitiesProcedure:         true,
	hostedv1connect.HostedAccountServiceExportAccountActivitiesProcedure:       true,
	hostedv1connect.HostedAccountServiceGetAccountDashboardProcedure:           true,
	hostedv1connect.HostedAccountServiceGetAccountAssetDetailProcedure:         true,
	hostedv1connect.HostedAccountServiceGetAccountModuleViewProcedure:          true,
	hostedv1connect.HostedAccountServiceGetAccountBoardASICReadingsProcedure:   true,
	hostedv1connect.HostedAccountServiceGetAccountMiningSummaryProcedure:       true,
	hostedv1connect.HostedAccountServiceListAccountAssetsProcedure:             true,
	hostedv1connect.HostedAccountServiceListAccountAssetDiscrepanciesProcedure: true,
	hostedv1connect.HostedAccountServiceAssignAccountAssetsProcedure:           true,
	hostedv1connect.HostedAccountServiceReplaceAccountHashboardProcedure:       true,
	hostedv1connect.HostedAccountServiceCreateAccountKeyProcedure:              true,
	hostedv1connect.HostedAccountServiceCreateInvitationProcedure:              true,
	invitationv1connect.InvitationServicePreviewInvitationProcedure:            true,
	invitationv1connect.InvitationServiceRegisterInvitedUserProcedure:          true,
	invitationv1connect.InvitationServiceAcceptInvitationProcedure:             true,
	invitationv1connect.InvitationServiceCreateTeamInvitationProcedure:         true,
	// Fleet topology (device IPs, site/rack placement) must not land in
	// debug logs on every bridge poll.
	fleetmanagementv1connect.FleetManagementServiceListMinerStateSnapshotsProcedure:   true,
	foremanimportv1connect.ForemanImportServiceImportFromForemanProcedure:             true,
	foremanimportv1connect.ForemanImportServiceCompleteImportProcedure:                true,
	foremanimportv1connect.ForemanImportServiceListForemanClientsProcedure:            true,
	foremanimportv1connect.ForemanImportServicePreviewCustomerImportProcedure:         true,
	foremanimportv1connect.ForemanImportServiceImportCustomersProcedure:               true,
	authv1connect.AuthServiceAuthenticateProcedure:                                    true,
	authv1connect.AuthServiceVerifyCredentialsProcedure:                               true,
	fleetmanagementv1connect.FleetManagementServiceReviewWorkerNamesProcedure:         true,
	fleetnodegatewayv1connect.FleetNodeGatewayServiceControlStreamProcedure:           true,
	fleetnodegatewayv1connect.FleetNodeGatewayServiceUploadTelemetryProcedure:         true,
	fleetnodegatewayv1connect.FleetNodeGatewayServiceUploadEventsProcedure:            true,
	fleetnodegatewayv1connect.FleetNodeGatewayServiceUploadCommandArtifactProcedure:   true,
	fleetnodegatewayv1connect.FleetNodeGatewayServiceDownloadCommandArtifactProcedure: true,
	fleetnodegatewayv1connect.FleetNodeGatewayServiceReportDiscoveredDevicesProcedure: true,
	fleetnodegatewayv1connect.FleetNodeGatewayServiceReportPairedDevicesProcedure:     true,
	fleetnodeadminv1connect.FleetNodeAdminServiceDiscoverOnFleetNodeProcedure:         true,
	// PairDiscoveredDevicesOnFleetNode: credentials in the request, plugin/node error
	// strings in responses that can echo secrets.
	fleetnodeadminv1connect.FleetNodeAdminServicePairDiscoveredDevicesOnFleetNodeProcedure: true,
	// Site-map CSV import/export bodies carry fleet topology plus miner
	// identifiers, serials, IPs, and MAC addresses.
	sitemapv1connect.SiteMapServiceExportSiteMapCsvProcedure: true,
	sitemapv1connect.SiteMapServiceImportSiteMapCsvProcedure: true,
	// Infrastructure device bodies carry driver_config — the OT control
	// network map (endpoint IPs, unit IDs, register addresses) — in
	// create/update requests and all read/write responses. Keep it out
	// of debug logs, same rationale as the fleet-topology entries above;
	// future driver types may also carry credentials in the blob.
	infrastructurev1connect.InfrastructureServiceListInfrastructureDevicesProcedure:  true,
	infrastructurev1connect.InfrastructureServiceGetInfrastructureDeviceProcedure:    true,
	infrastructurev1connect.InfrastructureServiceCreateInfrastructureDeviceProcedure: true,
	infrastructurev1connect.InfrastructureServiceUpdateInfrastructureDeviceProcedure: true,
	infrastructurev1connect.InfrastructureServiceDeleteInfrastructureDeviceProcedure: true,
	sitesv1connect.SiteServiceGetInfrastructureControlSubnetsProcedure:               true,
	sitesv1connect.SiteServiceSetInfrastructureControlSubnetsProcedure:               true,
	// Controller logs and audit events carry operator identities, client
	// addresses and free-form controller text; Fleet relays them without
	// keeping a copy, including in debug logs. Recovery snapshots contain
	// controller log lines too.
	containersv1connect.ContainerServiceGetControllerLogsProcedure:         true,
	containersv1connect.ContainerServiceListControllerAuditEventsProcedure: true,
	containersv1connect.ContainerServiceListBoardRecoveryEvidenceProcedure: true,
	containersv1connect.ContainerServiceGetBoardRecoveryEvidenceProcedure:  true,
}
