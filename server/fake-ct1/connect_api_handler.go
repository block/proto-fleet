package main

import (
	"context"
	"errors"
	"net/http"
	"time"

	"connectrpc.com/connect"
	mdk "github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2"
	"github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2/mdkv2connect"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type connectAPI struct {
	mdkv2connect.UnimplementedSystemServiceHandler
	mdkv2connect.UnimplementedHashboardServiceHandler
	mdkv2connect.UnimplementedMiningServiceHandler
	mdkv2connect.UnimplementedMiningGroupServiceHandler
	mdkv2connect.UnimplementedTelemetryServiceHandler
	mdkv2connect.UnimplementedPowerServiceHandler
	mdkv2connect.UnimplementedPoolServiceHandler
	mdkv2connect.UnimplementedRunInServiceHandler
	mdkv2connect.UnimplementedFirmwareServiceHandler
	mdkv2connect.UnimplementedFeedMappingServiceHandler
	native *grpcAPI
}

func registerConnectRoutes(mux *http.ServeMux, state *ContainerState) {
	api := &connectAPI{native: &grpcAPI{state: state}}
	options := connect.WithInterceptors(simulationInterceptor(state))
	mux.Handle(mdkv2connect.NewSystemServiceHandler(api, options))
	mux.Handle(mdkv2connect.NewHashboardServiceHandler(api, options))
	mux.Handle(mdkv2connect.NewMiningServiceHandler(api, options))
	mux.Handle(mdkv2connect.NewMiningGroupServiceHandler(api, options))
	mux.Handle(mdkv2connect.NewTelemetryServiceHandler(api, options))
	mux.Handle(mdkv2connect.NewPowerServiceHandler(api, options))
	mux.Handle(mdkv2connect.NewPoolServiceHandler(api, options))
	mux.Handle(mdkv2connect.NewRunInServiceHandler(api, options))
	mux.Handle(mdkv2connect.NewFirmwareServiceHandler(api, options))
	mux.Handle(mdkv2connect.NewFeedMappingServiceHandler(api, options))
	if state.ha != nil {
		// Like native gRPC, update calls bypass the simulation lifecycle.
		mux.Handle(mdkv2connect.NewServerUpdateServiceHandler(&connectServerUpdate{api: &serverUpdateAPI{sim: state.ha.sim, self: state.ha.self}}))
	}
}

// simulationInterceptor gives each Connect call the shared request lifecycle
// and reports native status codes as Connect codes.
func simulationInterceptor(state *ContainerState) connect.UnaryInterceptorFunc {
	return func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (res connect.AnyResponse, err error) {
			started := time.Now()
			defer func() { state.metrics.record(req.Spec().Procedure, started, err != nil) }()
			// While a rollout holds Frigate stopped, only the maintenance service answers.
			if state.ha != nil && state.ha.sim.inMaintenance() {
				return nil, connect.NewError(connect.CodeUnavailable, errors.New(maintenanceMessage))
			}
			if selfServed(req.Spec().Procedure) {
				res, err = next(ctx, req)
			} else if serveErr := state.serve(ctx, !boundToGET(req.Spec().Procedure), func() { res, err = next(ctx, req) }); serveErr != nil {
				err = status.FromContextError(serveErr).Err()
			}
			if err == nil {
				return res, nil
			}
			if st, ok := status.FromError(err); ok {
				return nil, connect.NewError(connect.Code(st.Code()), errors.New(st.Message()))
			}
			return nil, err
		}
	}
}

func connectResult[T any](msg *T, err error) (*connect.Response[T], error) {
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(msg), nil
}

func (a *connectAPI) GetSystemInfo(ctx context.Context, req *connect.Request[mdk.GetSystemInfoRequest]) (*connect.Response[mdk.GetSystemInfoResponse], error) {
	return connectResult(a.native.GetSystemInfo(ctx, req.Msg))
}

func (a *connectAPI) GetSystemStatus(ctx context.Context, req *connect.Request[mdk.GetSystemStatusRequest]) (*connect.Response[mdk.GetSystemStatusResponse], error) {
	return connectResult(a.native.GetSystemStatus(ctx, req.Msg))
}

func (a *connectAPI) GetHAStatus(ctx context.Context, req *connect.Request[mdk.GetHAStatusRequest]) (*connect.Response[mdk.GetHAStatusResponse], error) {
	return connectResult(a.native.GetHAStatus(ctx, req.Msg))
}

func (a *connectAPI) GetContainerMap(ctx context.Context, req *connect.Request[mdk.GetContainerMapRequest]) (*connect.Response[mdk.GetContainerMapResponse], error) {
	return connectResult(a.native.GetContainerMap(ctx, req.Msg))
}

func (a *connectAPI) GetHashboard(ctx context.Context, req *connect.Request[mdk.GetHashboardRequest]) (*connect.Response[mdk.GetHashboardResponse], error) {
	return connectResult(a.native.GetHashboard(ctx, req.Msg))
}

func (a *connectAPI) GetHashboardASICs(ctx context.Context, req *connect.Request[mdk.GetHashboardASICsRequest]) (*connect.Response[mdk.GetHashboardASICsResponse], error) {
	return connectResult(a.native.GetHashboardASICs(ctx, req.Msg))
}

func (a *connectAPI) SetIdentifyLED(ctx context.Context, req *connect.Request[mdk.SetIdentifyLEDRequest]) (*connect.Response[mdk.SetIdentifyLEDResponse], error) {
	return connectResult(a.native.SetIdentifyLED(ctx, req.Msg))
}

func (a *connectAPI) GetMiningStatus(ctx context.Context, req *connect.Request[mdk.GetMiningStatusRequest]) (*connect.Response[mdk.GetMiningStatusResponse], error) {
	return connectResult(a.native.GetMiningStatus(ctx, req.Msg))
}

func (a *connectAPI) GetMiningGroupCapability(ctx context.Context, req *connect.Request[mdk.GetMiningGroupCapabilityRequest]) (*connect.Response[mdk.GetMiningGroupCapabilityResponse], error) {
	return connectResult(a.native.GetMiningGroupCapability(ctx, req.Msg))
}

func (a *connectAPI) ListMiningGroups(ctx context.Context, req *connect.Request[mdk.ListMiningGroupsRequest]) (*connect.Response[mdk.ListMiningGroupsResponse], error) {
	return connectResult(a.native.ListMiningGroups(ctx, req.Msg))
}

func (a *connectAPI) ListMiningGroupMemberships(ctx context.Context, req *connect.Request[mdk.ListMiningGroupMembershipsRequest]) (*connect.Response[mdk.ListMiningGroupMembershipsResponse], error) {
	return connectResult(a.native.ListMiningGroupMemberships(ctx, req.Msg))
}

func (a *connectAPI) ListMiningGroupPools(ctx context.Context, req *connect.Request[mdk.ListMiningGroupPoolsRequest]) (*connect.Response[mdk.ListMiningGroupPoolsResponse], error) {
	return connectResult(a.native.ListMiningGroupPools(ctx, req.Msg))
}

func (a *connectAPI) GetMiningGroupPoolDiagnostics(ctx context.Context, req *connect.Request[mdk.GetMiningGroupPoolDiagnosticsRequest]) (*connect.Response[mdk.GetMiningGroupPoolDiagnosticsResponse], error) {
	return connectResult(a.native.GetMiningGroupPoolDiagnostics(ctx, req.Msg))
}

func (a *connectAPI) GetMiningGroup(ctx context.Context, req *connect.Request[mdk.GetMiningGroupRequest]) (*connect.Response[mdk.GetMiningGroupResponse], error) {
	return connectResult(a.native.GetMiningGroup(ctx, req.Msg))
}

func (a *connectAPI) UpdateMiningGroup(ctx context.Context, req *connect.Request[mdk.UpdateMiningGroupRequest]) (*connect.Response[mdk.UpdateMiningGroupResponse], error) {
	return connectResult(a.native.UpdateMiningGroup(ctx, req.Msg))
}

func (a *connectAPI) DeleteMiningGroup(ctx context.Context, req *connect.Request[mdk.DeleteMiningGroupRequest]) (*connect.Response[mdk.DeleteMiningGroupResponse], error) {
	return connectResult(a.native.DeleteMiningGroup(ctx, req.Msg))
}

func (a *connectAPI) CreateMiningGroup(ctx context.Context, req *connect.Request[mdk.CreateMiningGroupRequest]) (*connect.Response[mdk.CreateMiningGroupResponse], error) {
	return connectResult(a.native.CreateMiningGroup(ctx, req.Msg))
}

func (a *connectAPI) ActivateMiningGroups(ctx context.Context, req *connect.Request[mdk.ActivateMiningGroupsRequest]) (*connect.Response[mdk.ActivateMiningGroupsResponse], error) {
	return connectResult(a.native.ActivateMiningGroups(ctx, req.Msg))
}

func (a *connectAPI) ReplaceMiningGroupPools(ctx context.Context, req *connect.Request[mdk.ReplaceMiningGroupPoolsRequest]) (*connect.Response[mdk.ReplaceMiningGroupPoolsResponse], error) {
	return connectResult(a.native.ReplaceMiningGroupPools(ctx, req.Msg))
}

func (a *connectAPI) CopyMiningGroupPools(ctx context.Context, req *connect.Request[mdk.CopyMiningGroupPoolsRequest]) (*connect.Response[mdk.CopyMiningGroupPoolsResponse], error) {
	return connectResult(a.native.CopyMiningGroupPools(ctx, req.Msg))
}

func (a *connectAPI) UpdateDefaultMiningGroupWorkerNames(ctx context.Context, req *connect.Request[mdk.UpdateDefaultMiningGroupWorkerNamesRequest]) (*connect.Response[mdk.UpdateDefaultMiningGroupWorkerNamesResponse], error) {
	return connectResult(a.native.UpdateDefaultMiningGroupWorkerNames(ctx, req.Msg))
}

func (a *connectAPI) UpdateMiningGroupIntent(ctx context.Context, req *connect.Request[mdk.UpdateMiningGroupIntentRequest]) (*connect.Response[mdk.UpdateMiningGroupIntentResponse], error) {
	return connectResult(a.native.UpdateMiningGroupIntent(ctx, req.Msg))
}

func (a *connectAPI) RequestMiningGroupTransfer(ctx context.Context, req *connect.Request[mdk.RequestMiningGroupTransferRequest]) (*connect.Response[mdk.RequestMiningGroupTransferResponse], error) {
	return connectResult(a.native.RequestMiningGroupTransfer(ctx, req.Msg))
}

func (a *connectAPI) GetMiningGroupOperation(ctx context.Context, req *connect.Request[mdk.GetMiningGroupOperationRequest]) (*connect.Response[mdk.GetMiningGroupOperationResponse], error) {
	return connectResult(a.native.GetMiningGroupOperation(ctx, req.Msg))
}

func (a *connectAPI) GetTargetPower(ctx context.Context, req *connect.Request[mdk.GetTargetPowerRequest]) (*connect.Response[mdk.GetTargetPowerResponse], error) {
	return connectResult(a.native.GetTargetPower(ctx, req.Msg))
}

func (a *connectAPI) SetTargetPower(ctx context.Context, req *connect.Request[mdk.SetTargetPowerRequest]) (*connect.Response[mdk.SetTargetPowerResponse], error) {
	return connectResult(a.native.SetTargetPower(ctx, req.Msg))
}

func (a *connectAPI) StartMining(ctx context.Context, req *connect.Request[mdk.StartMiningRequest]) (*connect.Response[mdk.StartMiningResponse], error) {
	return connectResult(a.native.StartMining(ctx, req.Msg))
}

func (a *connectAPI) StopMining(ctx context.Context, req *connect.Request[mdk.StopMiningRequest]) (*connect.Response[mdk.StopMiningResponse], error) {
	return connectResult(a.native.StopMining(ctx, req.Msg))
}

func (a *connectAPI) StartMiningScoped(ctx context.Context, req *connect.Request[mdk.StartMiningScopedRequest]) (*connect.Response[mdk.StartMiningScopedResponse], error) {
	return connectResult(a.native.StartMiningScoped(ctx, req.Msg))
}

func (a *connectAPI) StopMiningScoped(ctx context.Context, req *connect.Request[mdk.StopMiningScopedRequest]) (*connect.Response[mdk.StopMiningScopedResponse], error) {
	return connectResult(a.native.StopMiningScoped(ctx, req.Msg))
}

func (a *connectAPI) SetPowerTargetScoped(ctx context.Context, req *connect.Request[mdk.SetPowerTargetScopedRequest]) (*connect.Response[mdk.SetPowerTargetScopedResponse], error) {
	return connectResult(a.native.SetPowerTargetScoped(ctx, req.Msg))
}

func (a *connectAPI) ClearPowerTargetScoped(ctx context.Context, req *connect.Request[mdk.ClearPowerTargetScopedRequest]) (*connect.Response[mdk.ClearPowerTargetScopedResponse], error) {
	return connectResult(a.native.ClearPowerTargetScoped(ctx, req.Msg))
}

func (a *connectAPI) SetIsolation(ctx context.Context, req *connect.Request[mdk.SetIsolationRequest]) (*connect.Response[mdk.SetIsolationResponse], error) {
	return connectResult(a.native.SetIsolation(ctx, req.Msg))
}

func (a *connectAPI) ListModuleVoltageSettings(ctx context.Context, req *connect.Request[mdk.ListModuleVoltageSettingsRequest]) (*connect.Response[mdk.ListModuleVoltageSettingsResponse], error) {
	return connectResult(a.native.ListModuleVoltageSettings(ctx, req.Msg))
}

// withActor carries the Connect caller's actor header to the native handler,
// which reads it from gRPC metadata.
func withActor(ctx context.Context, header http.Header) context.Context {
	if actor := header.Get(actorHeader); actor != "" {
		return metadata.NewIncomingContext(ctx, metadata.Pairs(actorHeader, actor))
	}
	return ctx
}

func (a *connectAPI) SetModuleFixedVoltage(ctx context.Context, req *connect.Request[mdk.SetModuleFixedVoltageRequest]) (*connect.Response[mdk.SetModuleFixedVoltageResponse], error) {
	return connectResult(a.native.SetModuleFixedVoltage(withActor(ctx, req.Header()), req.Msg))
}

func (a *connectAPI) ClearModuleFixedVoltage(ctx context.Context, req *connect.Request[mdk.ClearModuleFixedVoltageRequest]) (*connect.Response[mdk.ClearModuleFixedVoltageResponse], error) {
	return connectResult(a.native.ClearModuleFixedVoltage(withActor(ctx, req.Header()), req.Msg))
}

func (a *connectAPI) QueryTimeSeries(ctx context.Context, req *connect.Request[mdk.QueryTimeSeriesRequest]) (*connect.Response[mdk.QueryTimeSeriesResponse], error) {
	return connectResult(a.native.QueryTimeSeries(ctx, req.Msg))
}

func (a *connectAPI) QueryShareQualityHistory(ctx context.Context, req *connect.Request[mdk.QueryShareQualityHistoryRequest]) (*connect.Response[mdk.QueryShareQualityHistoryResponse], error) {
	return connectResult(a.native.QueryShareQualityHistory(ctx, req.Msg))
}

func (a *connectAPI) GetContainerHealth(ctx context.Context, req *connect.Request[mdk.GetContainerHealthRequest]) (*connect.Response[mdk.GetContainerHealthResponse], error) {
	return connectResult(a.native.GetContainerHealth(ctx, req.Msg))
}

func (a *connectAPI) ListContainerPlantEvents(ctx context.Context, req *connect.Request[mdk.ListContainerPlantEventsRequest]) (*connect.Response[mdk.ListContainerPlantEventsResponse], error) {
	return connectResult(a.native.ListContainerPlantEvents(ctx, req.Msg))
}

func (a *connectAPI) ListContainerPlantAlarmEpisodes(ctx context.Context, req *connect.Request[mdk.ListContainerPlantAlarmEpisodesRequest]) (*connect.Response[mdk.ListContainerPlantAlarmEpisodesResponse], error) {
	return connectResult(a.native.ListContainerPlantAlarmEpisodes(ctx, req.Msg))
}

func (a *connectAPI) GetContainerControls(ctx context.Context, req *connect.Request[mdk.GetContainerControlsRequest]) (*connect.Response[mdk.GetContainerControlsResponse], error) {
	return connectResult(a.native.GetContainerControls(ctx, req.Msg))
}

func (a *connectAPI) SetContainerControl(ctx context.Context, req *connect.Request[mdk.SetContainerControlRequest]) (*connect.Response[mdk.SetContainerControlResponse], error) {
	return connectResult(a.native.SetContainerControl(ctx, req.Msg))
}

func (a *connectAPI) SetContainerSetpoint(ctx context.Context, req *connect.Request[mdk.SetContainerSetpointRequest]) (*connect.Response[mdk.SetContainerSetpointResponse], error) {
	return connectResult(a.native.SetContainerSetpoint(ctx, req.Msg))
}

func (a *connectAPI) MuteContainerAlarm(ctx context.Context, req *connect.Request[mdk.MuteContainerAlarmRequest]) (*connect.Response[mdk.MuteContainerAlarmResponse], error) {
	return connectResult(a.native.MuteContainerAlarm(ctx, req.Msg))
}

func (a *connectAPI) ResetContainerAlarm(ctx context.Context, req *connect.Request[mdk.ResetContainerAlarmRequest]) (*connect.Response[mdk.ResetContainerAlarmResponse], error) {
	return connectResult(a.native.ResetContainerAlarm(ctx, req.Msg))
}

func (a *connectAPI) RunDryCoolerFanReverse(ctx context.Context, req *connect.Request[mdk.RunDryCoolerFanReverseRequest]) (*connect.Response[mdk.RunDryCoolerFanReverseResponse], error) {
	return connectResult(a.native.RunDryCoolerFanReverse(ctx, req.Msg))
}

func (a *connectAPI) ListPowerFeeds(ctx context.Context, req *connect.Request[mdk.ListPowerFeedsRequest]) (*connect.Response[mdk.ListPowerFeedsResponse], error) {
	return connectResult(a.native.ListPowerFeeds(ctx, req.Msg))
}

func (a *connectAPI) SetPowerFeedState(ctx context.Context, req *connect.Request[mdk.SetPowerFeedStateRequest]) (*connect.Response[mdk.SetPowerFeedStateResponse], error) {
	return connectResult(a.native.SetPowerFeedState(ctx, req.Msg))
}

func (a *connectAPI) GetActivePowerRecoveryCycle(ctx context.Context, req *connect.Request[mdk.GetActivePowerRecoveryCycleRequest]) (*connect.Response[mdk.GetActivePowerRecoveryCycleResponse], error) {
	return connectResult(a.native.GetActivePowerRecoveryCycle(ctx, req.Msg))
}

func (a *connectAPI) ListPools(ctx context.Context, req *connect.Request[mdk.ListPoolsRequest]) (*connect.Response[mdk.ListPoolsResponse], error) {
	return connectResult(a.native.ListPools(ctx, req.Msg))
}

func (a *connectAPI) GetPoolDiagnostics(ctx context.Context, req *connect.Request[mdk.GetPoolDiagnosticsRequest]) (*connect.Response[mdk.GetPoolDiagnosticsResponse], error) {
	return connectResult(a.native.GetPoolDiagnostics(ctx, req.Msg))
}

func (a *connectAPI) StartModuleRunIn(ctx context.Context, req *connect.Request[mdk.StartModuleRunInRequest]) (*connect.Response[mdk.StartModuleRunInResponse], error) {
	return connectResult(a.native.StartModuleRunIn(ctx, req.Msg))
}

func (a *connectAPI) CreatePool(ctx context.Context, req *connect.Request[mdk.CreatePoolRequest]) (*connect.Response[mdk.CreatePoolResponse], error) {
	return connectResult(a.native.CreatePool(ctx, req.Msg))
}
func (a *connectAPI) UpdatePool(ctx context.Context, req *connect.Request[mdk.UpdatePoolRequest]) (*connect.Response[mdk.UpdatePoolResponse], error) {
	return connectResult(a.native.UpdatePool(ctx, req.Msg))
}
func (a *connectAPI) DeletePool(ctx context.Context, req *connect.Request[mdk.DeletePoolRequest]) (*connect.Response[mdk.DeletePoolResponse], error) {
	return connectResult(a.native.DeletePool(ctx, req.Msg))
}

func (a *connectAPI) BeginFirmwareArtifactUpload(ctx context.Context, req *connect.Request[mdk.BeginFirmwareArtifactUploadRequest]) (*connect.Response[mdk.BeginFirmwareArtifactUploadResponse], error) {
	return connectResult(a.native.BeginFirmwareArtifactUpload(ctx, req.Msg))
}

func (a *connectAPI) WriteFirmwareArtifactUploadChunk(ctx context.Context, req *connect.Request[mdk.WriteFirmwareArtifactUploadChunkRequest]) (*connect.Response[mdk.WriteFirmwareArtifactUploadChunkResponse], error) {
	return connectResult(a.native.WriteFirmwareArtifactUploadChunk(ctx, req.Msg))
}

func (a *connectAPI) CommitFirmwareArtifactUpload(ctx context.Context, req *connect.Request[mdk.CommitFirmwareArtifactUploadRequest]) (*connect.Response[mdk.CommitFirmwareArtifactUploadResponse], error) {
	return connectResult(a.native.CommitFirmwareArtifactUpload(ctx, req.Msg))
}

func (a *connectAPI) AbortFirmwareArtifactUpload(ctx context.Context, req *connect.Request[mdk.AbortFirmwareArtifactUploadRequest]) (*connect.Response[mdk.AbortFirmwareArtifactUploadResponse], error) {
	return connectResult(a.native.AbortFirmwareArtifactUpload(ctx, req.Msg))
}

func (a *connectAPI) StartFirmwareUpdate(ctx context.Context, req *connect.Request[mdk.StartFirmwareUpdateRequest]) (*connect.Response[mdk.StartFirmwareUpdateResponse], error) {
	return connectResult(a.native.StartFirmwareUpdate(ctx, req.Msg))
}

func (a *connectAPI) GetFirmwareUpdate(ctx context.Context, req *connect.Request[mdk.GetFirmwareUpdateRequest]) (*connect.Response[mdk.GetFirmwareUpdateResponse], error) {
	return connectResult(a.native.GetFirmwareUpdate(ctx, req.Msg))
}

func (a *connectAPI) ListFirmwareUpdates(ctx context.Context, req *connect.Request[mdk.ListFirmwareUpdatesRequest]) (*connect.Response[mdk.ListFirmwareUpdatesResponse], error) {
	return connectResult(a.native.ListFirmwareUpdates(ctx, req.Msg))
}

func (a *connectAPI) CancelFirmwareUpdate(ctx context.Context, req *connect.Request[mdk.CancelFirmwareUpdateRequest]) (*connect.Response[mdk.CancelFirmwareUpdateResponse], error) {
	return connectResult(a.native.CancelFirmwareUpdate(ctx, req.Msg))
}

func (a *connectAPI) PlanFeedMappingRun(ctx context.Context, req *connect.Request[mdk.PlanFeedMappingRunRequest]) (*connect.Response[mdk.PlanFeedMappingRunResponse], error) {
	return connectResult(a.native.PlanFeedMappingRun(ctx, req.Msg))
}

func (a *connectAPI) StartFeedMappingRun(ctx context.Context, req *connect.Request[mdk.StartFeedMappingRunRequest]) (*connect.Response[mdk.StartFeedMappingRunResponse], error) {
	return connectResult(a.native.StartFeedMappingRun(ctx, req.Msg))
}

func (a *connectAPI) GetActiveFeedMappingRun(ctx context.Context, req *connect.Request[mdk.GetActiveFeedMappingRunRequest]) (*connect.Response[mdk.GetActiveFeedMappingRunResponse], error) {
	return connectResult(a.native.GetActiveFeedMappingRun(ctx, req.Msg))
}

func (a *connectAPI) GetFeedMappingRun(ctx context.Context, req *connect.Request[mdk.GetFeedMappingRunRequest]) (*connect.Response[mdk.GetFeedMappingRunResponse], error) {
	return connectResult(a.native.GetFeedMappingRun(ctx, req.Msg))
}

func (a *connectAPI) CancelFeedMappingRun(ctx context.Context, req *connect.Request[mdk.CancelFeedMappingRunRequest]) (*connect.Response[mdk.CancelFeedMappingRunResponse], error) {
	return connectResult(a.native.CancelFeedMappingRun(ctx, req.Msg))
}

func (a *connectAPI) GetFeedMappingReport(ctx context.Context, req *connect.Request[mdk.GetFeedMappingReportRequest]) (*connect.Response[mdk.GetFeedMappingReportResponse], error) {
	return connectResult(a.native.GetFeedMappingReport(ctx, req.Msg))
}

func (a *connectAPI) GetRunInCapabilities(ctx context.Context, req *connect.Request[mdk.GetRunInCapabilitiesRequest]) (*connect.Response[mdk.GetRunInCapabilitiesResponse], error) {
	return connectResult(a.native.GetRunInCapabilities(ctx, req.Msg))
}

func (a *connectAPI) CreateRunInDefinition(ctx context.Context, req *connect.Request[mdk.CreateRunInDefinitionRequest]) (*connect.Response[mdk.CreateRunInDefinitionResponse], error) {
	return connectResult(a.native.CreateRunInDefinition(ctx, req.Msg))
}

func (a *connectAPI) DeleteRunInDefinition(ctx context.Context, req *connect.Request[mdk.DeleteRunInDefinitionRequest]) (*connect.Response[mdk.DeleteRunInDefinitionResponse], error) {
	return connectResult(a.native.DeleteRunInDefinition(ctx, req.Msg))
}

func (a *connectAPI) GetRunInDefinition(ctx context.Context, req *connect.Request[mdk.GetRunInDefinitionRequest]) (*connect.Response[mdk.GetRunInDefinitionResponse], error) {
	return connectResult(a.native.GetRunInDefinition(ctx, req.Msg))
}

func (a *connectAPI) ListRunInDefinitions(ctx context.Context, req *connect.Request[mdk.ListRunInDefinitionsRequest]) (*connect.Response[mdk.ListRunInDefinitionsResponse], error) {
	return connectResult(a.native.ListRunInDefinitions(ctx, req.Msg))
}

func (a *connectAPI) EnqueueRunInCampaign(ctx context.Context, req *connect.Request[mdk.EnqueueRunInCampaignRequest]) (*connect.Response[mdk.EnqueueRunInCampaignResponse], error) {
	return connectResult(a.native.EnqueueRunInCampaign(ctx, req.Msg))
}

func (a *connectAPI) GetRunInCampaign(ctx context.Context, req *connect.Request[mdk.GetRunInCampaignRequest]) (*connect.Response[mdk.GetRunInCampaignResponse], error) {
	return connectResult(a.native.GetRunInCampaign(ctx, req.Msg))
}

func (a *connectAPI) ListRunInCampaigns(ctx context.Context, req *connect.Request[mdk.ListRunInCampaignsRequest]) (*connect.Response[mdk.ListRunInCampaignsResponse], error) {
	return connectResult(a.native.ListRunInCampaigns(ctx, req.Msg))
}

func (a *connectAPI) CancelRunInCampaign(ctx context.Context, req *connect.Request[mdk.CancelRunInCampaignRequest]) (*connect.Response[mdk.CancelRunInCampaignResponse], error) {
	return connectResult(a.native.CancelRunInCampaign(ctx, req.Msg))
}

func (a *connectAPI) ListRunInCampaignExecutions(ctx context.Context, req *connect.Request[mdk.ListRunInCampaignExecutionsRequest]) (*connect.Response[mdk.ListRunInCampaignExecutionsResponse], error) {
	return connectResult(a.native.ListRunInCampaignExecutions(ctx, req.Msg))
}

func (a *connectAPI) ReadHashboardRunInResultChunk(ctx context.Context, req *connect.Request[mdk.ReadHashboardRunInResultChunkRequest]) (*connect.Response[mdk.ReadHashboardRunInResultChunkResponse], error) {
	return connectResult(a.native.ReadHashboardRunInResultChunk(ctx, req.Msg))
}
