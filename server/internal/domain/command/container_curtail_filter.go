package command

import (
	"context"
	"database/sql"
	"fmt"

	gatewaypb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/commandtype"
	"github.com/block/proto-fleet/server/internal/domain/curtailment/models"
	"github.com/block/proto-fleet/server/internal/domain/miner/remotenode"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

// ContainerCurtailFilter refuses to curtail a container that Fleet cannot stop,
// or cannot reliably start again. Its skips are final, so the reconciler fails
// the target at once and the operator sees the reason. Fleet can learn late that
// a container has mining groups, so the plugin checks the live mode and version
// again before it suspends one.
type ContainerCurtailFilter struct {
	conn     *sql.DB
	protocol CommandProtocolChecker
}

func NewContainerCurtailFilter(conn *sql.DB, protocol CommandProtocolChecker) *ContainerCurtailFilter {
	return &ContainerCurtailFilter{conn: conn, protocol: protocol}
}

func (*ContainerCurtailFilter) Name() string { return CurtailUnsupportedFilterName }

func (f *ContainerCurtailFilter) Apply(ctx context.Context, in CommandFilterInput) (CommandFilterOutput, error) {
	if in.CommandType != commandtype.Curtail || len(in.DeviceIdentifiers) == 0 {
		return CommandFilterOutput{Kept: in.DeviceIdentifiers}, nil
	}
	containers, err := f.readiness(ctx, in.OrganizationID, in.DeviceIdentifiers, true)
	if err != nil {
		return CommandFilterOutput{}, err
	}
	var out CommandFilterOutput
	for _, identifier := range in.DeviceIdentifiers {
		if reason := containers[identifier].Refusal; reason != "" {
			out.Skipped = append(out.Skipped, SkippedDevice{DeviceIdentifier: identifier, FilterName: f.Name(), Reason: reason})
			continue
		}
		out.Kept = append(out.Kept, identifier)
	}
	return out, nil
}

// ContainerCurtailReadiness returns the containers among these devices. A preview uses
// it too, so that the operator sees a refusal before the event starts.
func (f *ContainerCurtailFilter) ContainerCurtailReadiness(ctx context.Context, orgID int64, deviceIdentifiers []string) (map[string]models.ContainerCurtailReadiness, error) {
	return f.readiness(ctx, orgID, deviceIdentifiers, false)
}

func (f *ContainerCurtailFilter) readiness(ctx context.Context, orgID int64, deviceIdentifiers []string, forDispatch bool) (map[string]models.ContainerCurtailReadiness, error) {
	rows, err := db.WithTransaction(ctx, f.conn, func(q sqlc.Querier) ([]sqlc.ListContainerCurtailReadinessRow, error) {
		return q.ListContainerCurtailReadiness(ctx, sqlc.ListContainerCurtailReadinessParams{OrgID: orgID, DeviceIdentifiers: deviceIdentifiers})
	})
	if err != nil {
		return nil, err
	}
	containers := make(map[string]models.ContainerCurtailReadiness, len(rows))
	for _, row := range rows {
		containers[row.DeviceIdentifier] = models.ContainerCurtailReadiness{Name: row.Name, Refusal: f.refusal(row, forDispatch)}
	}
	return containers, nil
}

func (f *ContainerCurtailFilter) refusal(container sqlc.ListContainerCurtailReadinessRow, forDispatch bool) string {
	if f.nodeNeedsUpdate(container.FleetNodeID, remotenode.ContainerCurtailCommandProtocolVersion, forDispatch) {
		return "the Fleet Node needs an update before the next event"
	}
	if f.nodeNeedsUpdate(container.StandbyNodeID, remotenode.ContainerRestoreCommandProtocolVersion, forDispatch) {
		return "the standby Fleet Node needs an update before the next event"
	}
	if container.MiningGroupsEnabled && sdk.ContainerGroupCurtailNeedsUpdate(container.ControllerVersion) {
		return fmt.Sprintf("the controller software needs an update to %s or later before the next event", sdk.ContainerGroupCurtailMinVersion)
	}
	return ""
}

func (f *ContainerCurtailFilter) nodeNeedsUpdate(nodeID sql.NullInt64, minimum gatewaypb.CommandProtocolVersion, forDispatch bool) bool {
	if !nodeID.Valid || f.protocol == nil {
		return false
	}
	if forDispatch {
		return f.protocol.CommandProtocolUpgradeRequiredForDispatch(nodeID.Int64, minimum)
	}
	// An open preview repeats this check. The metric must count only refused commands.
	return f.protocol.CommandProtocolUpgradeRequiredForVersion(nodeID.Int64, minimum)
}
