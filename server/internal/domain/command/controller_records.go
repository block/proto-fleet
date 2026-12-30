package command

import (
	"context"
	"database/sql"
	"errors"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/control"
	"github.com/block/proto-fleet/server/internal/domain/session"
	"github.com/block/proto-fleet/server/internal/runtimepolicy"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

// ControllerRecordsAuthorization checks the caller's access at one site: the
// container's current site for logs and audit events, or each site where the
// container was for recovery evidence. No site needs access in the organization.
type ControllerRecordsAuthorization func(ctx context.Context, siteID *int64) error

const controllerRecordsUpgradeMessage = "Upgrade this container's Fleet Node to read controller logs and audit events."

// ReadControllerRecords reads a CT1 controller's own logs or audit events on
// demand, through the container's assigned Fleet Node when it has one. Fleet
// neither stores nor records the result.
func (s *Service) ReadControllerRecords(ctx context.Context, identifier string, req sdk.ControllerRecordsRequest, authorize ControllerRecordsAuthorization) (sdk.ControllerRecordsResult, error) {
	if err := req.Validate(); err != nil {
		return sdk.ControllerRecordsResult{}, fleeterror.NewInvalidArgumentError(err.Error())
	}
	if req.Evidence != nil {
		// These need a check at each site where the container was.
		return sdk.ControllerRecordsResult{}, fleeterror.NewInvalidArgumentError("recovery snapshots are not controller logs or audit events")
	}
	if authorize == nil {
		return sdk.ControllerRecordsResult{}, fleeterror.NewForbiddenError("container authorization required")
	}
	return s.readControllerRecords(ctx, identifier, controllerRecordsRead{
		prepare: func(ctx context.Context, _ sqlc.Querier, target sqlc.GetContainerMiningTargetRow) (sdk.ControllerRecordsRequest, error) {
			return req, authorize(ctx, recordedSite(target.SiteID))
		},
		failed: func(err error) error {
			if errors.Is(err, control.ErrCommandProtocolUpgradeRequired) {
				return fleeterror.NewFailedPreconditionError(controllerRecordsUpgradeMessage)
			}
			return err
		},
	})
}

// controllerRecordsRead is one kind of read on the shared path.
type controllerRecordsRead struct {
	// prepare authorizes the caller against the locked target and returns the
	// request to send. It runs before any controller I/O.
	prepare func(ctx context.Context, q sqlc.Querier, target sqlc.GetContainerMiningTargetRow) (sdk.ControllerRecordsRequest, error)
	// failed maps an error from the controller's handle or from the read.
	failed func(error) error
}

func recordedSite(site sql.NullInt64) *int64 {
	if !site.Valid {
		return nil
	}
	return &site.Int64
}

// readControllerRecords runs one read inside the host and binding observations,
// so it holds a database transaction and a share lock on the container's binding
// until the controller answers, and writes to that container wait behind it.
// Call it only for an operator's request; never poll through it.
func (s *Service) readControllerRecords(ctx context.Context, identifier string, read controllerRecordsRead) (sdk.ControllerRecordsResult, error) {
	// One server-owned budget covers target lookup, binding observation and
	// the remote read; shorter caller limits still apply.
	ctx, cancel := context.WithTimeout(ctx, runtimepolicy.ControllerRecordsReadTimeout)
	defer cancel()
	var result sdk.ControllerRecordsResult
	info, err := session.GetInfo(ctx)
	if err != nil {
		return result, err
	}
	params := sqlc.GetContainerMiningTargetParams{DeviceIdentifier: identifier, OrgID: info.OrganizationID}
	target, err := sqlc.New(s.conn).GetContainerMiningTarget(ctx, params)
	if errors.Is(err, sql.ErrNoRows) {
		return result, fleeterror.NewNotFoundError("container not found")
	}
	if err != nil {
		return result, err
	}
	if s.controllerRecordsTargetLookedUp != nil {
		s.controllerRecordsTargetLookedUp()
	}
	var req sdk.ControllerRecordsRequest
	writes := devicewrite.NewService(s.conn)
	err = writes.WithHostObservation(ctx, info.OrganizationID, target.ID, target.WriteEpoch, func(ctx context.Context) error {
		return writes.WithBindingObservation(ctx, target.ID, func(q sqlc.Querier) error {
			fresh, err := q.GetContainerMiningTarget(ctx, params)
			if err != nil {
				return err
			}
			if fresh.ID != target.ID || fresh.WriteEpoch != target.WriteEpoch {
				return fleeterror.NewFailedPreconditionError("container ownership changed")
			}
			req, err = read.prepare(ctx, q, fresh)
			return err
		}, func(ctx context.Context) error {
			var err error
			if result, err = s.askController(ctx, target.ID, req); err != nil {
				return read.failed(err)
			}
			return nil
		})
	})
	return result, err
}

func (s *Service) askController(ctx context.Context, deviceID int64, req sdk.ControllerRecordsRequest) (sdk.ControllerRecordsResult, error) {
	miner, err := s.executionService.minerService.GetMinerForCommand(ctx, deviceID)
	if err != nil {
		return sdk.ControllerRecordsResult{}, err
	}
	reader, ok := miner.(sdk.DeviceControllerRecords)
	if !ok {
		return sdk.ControllerRecordsResult{}, fleeterror.NewUnimplementedError("controller records unsupported")
	}
	result, err := reader.ControllerRecords(ctx, req)
	if err == nil {
		err = result.Validate(req)
	}
	return result, err
}
