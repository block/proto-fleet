package command

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/block/proto-fleet/server/generated/sqlc"
	activitymodels "github.com/block/proto-fleet/server/internal/domain/activity/models"
	"github.com/block/proto-fleet/server/internal/domain/commandtype"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/control"
	"github.com/block/proto-fleet/server/internal/domain/session"
	"github.com/block/proto-fleet/server/internal/runtimepolicy"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

// SupportsFanReversal checks the plugin that will actually handle the command.
// A remote container can use a different plugin version from the Fleet server.
func (s *Service) SupportsFanReversal(ctx context.Context, orgID, deviceID int64, identifier string) bool {
	ctx, cancel := context.WithTimeout(ctx, runtimepolicy.CommandTransactionBound)
	defer cancel()
	q := sqlc.New(s.conn)
	// The embedded view needs a working read route. A binding to a retired
	// or unconfirmed node is not a direct connection.
	route, err := q.GetProtoMinerProxyTarget(ctx, sqlc.GetProtoMinerProxyTargetParams{OrgID: orgID, DeviceIdentifier: identifier})
	if err != nil || route.ID != deviceID {
		return false
	}
	if node := route.FleetNodeID; node.Valid {
		return s.protocolChecker != nil && s.protocolChecker.SupportsCT1FanReversal(node.Int64)
	}
	devices, err := q.GetDeviceInfoForCapabilityCheck(ctx, sqlc.GetDeviceInfoForCapabilityCheckParams{OrgID: orgID, DeviceIdentifiers: []string{identifier}})
	if err != nil || len(devices) != 1 || devices[0].ID != deviceID || s.pluginCaps == nil {
		return false
	}
	d := devices[0]
	return s.pluginCaps.GetRawCapabilitiesForDevice(ctx, d.DriverName, d.Manufacturer.String, d.Model.String)[sdk.CapabilityFanReversal]
}

var errFanReversalLocationChanged = errors.New("The container location changed. Refresh the view.")

// ErrFanReversalRecoveryRequired means Fleet still has an unresolved write attempt.
var ErrFanReversalRecoveryRequired = errors.New("Fleet could not confirm delivery of the fan reversal request.")

// RunDryCoolerFanReversal waits for one PLC procedure under committed host
// admission. The handle rechecks its captured binding before it sends the start.
func (s *Service) RunDryCoolerFanReversal(ctx context.Context, identifier string, minutes uint32, authorize func(context.Context, *int64) error) (sdk.FanReversalResult, error) {
	if err := sdk.ValidateFanReversalMinutes(minutes); err != nil {
		return sdk.FanReversalUnknown, fleeterror.NewInvalidArgumentError(err.Error())
	}
	if authorize == nil {
		return sdk.FanReversalUnknown, fleeterror.NewForbiddenError("cooling control permission required")
	}
	info, err := session.GetInfo(ctx)
	if err != nil {
		return sdk.FanReversalUnknown, fleeterror.NewUnauthenticatedError("Sign in to Fleet to start a fan reversal.")
	}
	ctx, cancel := context.WithTimeout(ctx, sdk.FanReversalFleetTimeout(minutes))
	defer cancel()
	target, err := sqlc.New(s.conn).GetContainerMiningTarget(ctx, sqlc.GetContainerMiningTargetParams{DeviceIdentifier: identifier, OrgID: info.OrganizationID})
	if errors.Is(err, sql.ErrNoRows) {
		return sdk.FanReversalUnknown, fleeterror.NewNotFoundError("container not found")
	}
	if err != nil {
		return sdk.FanReversalUnknown, fleeterror.NewFailedPreconditionError("Fleet could not load the container. The fan reversal did not start.")
	}
	var site *int64
	if target.SiteID.Valid {
		site = &target.SiteID.Int64
	}
	if err := authorize(ctx, site); err != nil {
		if fleeterror.IsAuthenticationError(err) || fleeterror.IsForbiddenError(err) {
			return sdk.FanReversalUnknown, err
		}
		return sdk.FanReversalUnknown, fleeterror.NewFailedPreconditionError("Fleet could not check your cooling permission. The fan reversal did not start.")
	}
	result := sdk.FanReversalUnknown
	admitted := false
	writes := devicewrite.NewService(s.conn)
	err = writes.WithHostAttempt(ctx, info.OrganizationID, target.ID, target.WriteEpoch, commandtype.RunDryCoolerFanReversal, func(ctx context.Context) error {
		admitted = true
		miner, err := s.executionService.minerService.GetMinerForCommand(ctx, target.ID)
		if err != nil {
			return devicewrite.NotDispatched(err)
		}
		if miner.GetOrgID() != info.OrganizationID || miner.GetSiteID() != target.SiteID.Int64 || string(miner.GetID()) != identifier {
			return devicewrite.NotDispatched(errFanReversalLocationChanged)
		}
		controller, ok := miner.(sdk.DeviceFanReverser)
		if !ok {
			return devicewrite.NotDispatched(fleeterror.NewUnimplementedError("this controller does not support dry-cooler fan reversal"))
		}
		if err := ctx.Err(); err != nil {
			return devicewrite.NotDispatched(err)
		}
		result, err = controller.RunDryCoolerFanReversal(ctx, minutes)
		return err
	})
	if !admitted {
		err = devicewrite.NotDispatched(err)
	}
	s.recordFanReversal(ctx, info, site, identifier, minutes, result, err)
	// Only a missing delivery confirmation requires recovery. The plugin can
	// return an unknown controller state and still complete the write attempt.
	if devicewrite.IsUncertainDelivery(err) {
		return sdk.FanReversalUnknown, ErrFanReversalRecoveryRequired
	}
	return result, fanReversalError(err)
}

// Only a Fleet session failure should ask the operator to sign in again.
func fanReversalError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errFanReversalLocationChanged):
		return fleeterror.NewFailedPreconditionError(errFanReversalLocationChanged.Error())
	case errors.Is(err, devicewrite.ErrFanReversalPending):
		return fleeterror.NewFailedPreconditionError("Fleet cannot start another fan reversal until the previous request is resolved.")
	case errors.Is(err, devicewrite.ErrStaleBinding):
		return fleeterror.NewFailedPreconditionError("The container connection changed. Refresh the view before you try again.")
	case errors.Is(err, control.ErrCommandProtocolUpgradeRequired):
		return fleeterror.NewFailedPreconditionError("Update Fleet Node to run a fan reversal.")
	case !devicewrite.IsNotDispatched(err):
		return fleeterror.NewInternalError("Fleet could not confirm the fan reversal.")
	case fleeterror.IsAuthenticationError(err):
		return fleeterror.NewFailedPreconditionError("The controller rejected the saved credentials. Check the container pairing in Fleet.")
	case fleeterror.IsResourceExhaustedError(err):
		return fleeterror.NewResourceExhaustedErrorf("The connection is busy. Try again in a few seconds.")
	case fleeterror.IsUnavailableError(err):
		return fleeterror.NewFailedPreconditionError("Fleet could not reach the container. Check the connection and try again.")
	case fleeterror.IsUnimplementedError(err):
		return fleeterror.NewUnimplementedError("This connection does not support fan reversal.")
	case fleeterror.IsForbiddenError(err):
		return fleeterror.NewForbiddenError("The controller denied the fan reversal request.")
	case fleeterror.IsFailedPreconditionError(err):
		evidence := sdk.WriteEvidence(err).GetMetadata()
		if evidence["stage"] == string(sdk.WriteStageCapability) {
			return fleeterror.NewFailedPreconditionError("Fleet could not check fan reversal support. Try again.")
		}
		if evidence["stage"] == string(sdk.WriteStageDispatch) && evidence["reason"] == string(sdk.WriteReasonRejected) {
			return fleeterror.NewFailedPreconditionError(sdk.FanReversalRefusal(err.Error()))
		}
		return fleeterror.NewFailedPreconditionError("Fleet blocked the fan reversal. Check the container ownership and any pending commands.")
	default:
		return fleeterror.NewFailedPreconditionError("Fleet could not send the fan reversal request. Check the container connection.")
	}
}

func (s *Service) recordFanReversal(ctx context.Context, info *session.Info, site *int64, identifier string, minutes uint32, result sdk.FanReversalResult, err error) {
	const kind = commandtype.RunDryCoolerFanReversal
	description := "Fleet could not confirm the fan reversal."
	outcome := activitymodels.ResultFailure
	switch {
	case devicewrite.IsNotDispatched(err):
		description = "The fan reversal did not start."
	case err == nil && result == sdk.FanReversalFinished:
		description = "The fan reversal finished."
		outcome = activitymodels.ResultSuccess
	case err == nil && result == sdk.FanReversalStopped:
		description = "The fan reversal stopped before it finished."
	}
	if outcome == activitymodels.ResultFailure {
		err = errors.New(description)
	}
	var siteID int64
	if site != nil {
		siteID = *site
	}
	logCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), runtimepolicy.CommandTransactionBound)
	defer cancel()
	emitTerminalCommand(logCtx, s.executionService.metricsEmitter, info.OrganizationID, siteID, kind, err)
	userID, username := activityUserFromSession(info)
	s.activitySvc.Log(logCtx, activitymodels.Event{
		Category: activitymodels.CategoryDeviceCommand, Type: activityEventType(kind), Result: outcome,
		Description: fmt.Sprintf("%s · %s", identifier, description),
		ActorType:   actorTypeFromSession(info), UserID: userID, Username: username,
		OrganizationID: &info.OrganizationID, SiteID: site,
		Metadata: map[string]any{"device_identifier": identifier, "duration_minutes": minutes},
	})
}
