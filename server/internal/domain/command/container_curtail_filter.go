package command

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/commandtype"
	"github.com/block/proto-fleet/server/internal/domain/miner/remotenode"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
)

// minGroupCurtailVersion is the first controller release that starts a
// container with mining groups again while one of its hashboards is missing.
// With an older release, one board that goes offline during an event keeps the
// whole container off.
const minGroupCurtailVersion = "v0.2.36"

// ContainerCurtailFilter refuses to curtail a container that Fleet cannot stop,
// or cannot reliably start again. Its skips are final, so the reconciler fails
// the target at once and the operator sees the reason.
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
		return "update the Fleet Node to curtail this container"
	}
	// A development build has no release version. Let it through.
	version := "v" + strings.TrimPrefix(strings.TrimSpace(container.ControllerVersion), "v")
	if container.MiningGroupsEnabled && semver.IsValid(version) && semver.Compare(version, minGroupCurtailVersion) < 0 {
		return fmt.Sprintf("update the controller software to %s or later to curtail a container with mining groups", strings.TrimPrefix(minGroupCurtailVersion, "v"))
	}
	return ""
}
