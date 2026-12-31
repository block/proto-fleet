package command

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/commandtype"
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
	containers, err := db.WithTransaction(ctx, f.conn, func(q sqlc.Querier) ([]sqlc.ListContainerCurtailReadinessRow, error) {
		return q.ListContainerCurtailReadiness(ctx, sqlc.ListContainerCurtailReadinessParams{
			OrgID: in.OrganizationID, DeviceIdentifiers: in.DeviceIdentifiers,
		})
	})
	if err != nil {
		return CommandFilterOutput{}, err
	}
	refusals := make(map[string]string, len(containers))
	for _, container := range containers {
		if reason := f.refusal(container); reason != "" {
			refusals[container.DeviceIdentifier] = reason
		}
	}
	var out CommandFilterOutput
	for _, identifier := range in.DeviceIdentifiers {
		if reason := refusals[identifier]; reason != "" {
			out.Skipped = append(out.Skipped, SkippedDevice{DeviceIdentifier: identifier, FilterName: f.Name(), Reason: reason})
			continue
		}
		out.Kept = append(out.Kept, identifier)
	}
	return out, nil
}

func (f *ContainerCurtailFilter) refusal(container sqlc.ListContainerCurtailReadinessRow) string {
	if container.FleetNodeID.Valid && f.protocol != nil &&
		f.protocol.CommandProtocolUpgradeRequiredForDispatch(container.FleetNodeID.Int64, remotenode.ContainerCurtailCommandProtocolVersion) {
		return "update the Fleet Node before the next event to curtail this container"
	}
	if container.StandbyNodeID.Valid && f.protocol != nil &&
		f.protocol.CommandProtocolUpgradeRequiredForDispatch(container.StandbyNodeID.Int64, remotenode.ContainerRestoreCommandProtocolVersion) {
		return "update the standby Fleet Node before the next event to curtail this container"
	}
	if container.MiningGroupsEnabled && sdk.ContainerGroupCurtailNeedsUpdate(container.ControllerVersion) {
		return fmt.Sprintf("update the controller software to %s or later before the next event to curtail a container with mining groups", sdk.ContainerGroupCurtailMinVersion)
	}
	return ""
}
