package command

import (
	"context"
	"errors"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/block/proto-fleet/server/internal/domain/commandtype"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/infrastructure/metrics"
)

type MetricsEmitter interface {
	EmitCommand(ctx context.Context, labels metrics.CommandLabels)
}

type nopCommandMetrics struct{}

func (nopCommandMetrics) EmitCommand(context.Context, metrics.CommandLabels) {}

func NoCommandMetrics() MetricsEmitter { return nopCommandMetrics{} }

func commandKindLabel(t commandtype.Type) string {
	switch t {
	case commandtype.StartMining:
		return "start_mining"
	case commandtype.StopMining:
		return "stop_mining"
	case commandtype.SetCoolingMode:
		return "set_cooling_mode"
	case commandtype.SetPowerTarget:
		return "set_power_target"
	case commandtype.UpdateMiningPools:
		return "update_mining_pools"
	case commandtype.DownloadLogs:
		return "download_logs"
	case commandtype.Reboot:
		return "reboot"
	case commandtype.BlinkLED:
		return "blink_led"
	case commandtype.FirmwareUpdate:
		return "firmware_update"
	case commandtype.Unpair:
		return "unpair"
	case commandtype.UpdateMinerPassword:
		return "update_miner_password"
	case commandtype.Curtail:
		return "curtail"
	case commandtype.Uncurtail:
		return "uncurtail"
	case commandtype.SetModuleMining:
		return "set_module_mining"
	case commandtype.SetBoardIdentify:
		return "set_board_identify"
	case commandtype.SetTankMining:
		return "set_tank_mining"
	case commandtype.ContainerMining:
		return "container_mining"
	case commandtype.SetContainerControl:
		return "set_container_control"
	case commandtype.ContainerAlarmAction:
		return "container_alarm_action"
	case commandtype.ApplyCurtailmentConfig:
		return "apply_curtailment_config"
	case commandtype.FrigateServerUpdate:
		return "frigate_server_update"
	case commandtype.ControlPowerFeed:
		return "control_power_feed"
	case commandtype.RunDryCoolerFanReversal:
		return "run_dry_cooler_fan_reversal"
	default:
		return strings.ToLower((&t).String())
	}
}

func emitTerminalCommand(ctx context.Context, emitter MetricsEmitter, orgID, siteID int64, kind commandtype.Type, workerError error) {
	if emitter == nil {
		return
	}
	result := metrics.ResultSuccess
	if workerError != nil {
		result = metrics.ResultFailure
	}
	emitter.EmitCommand(ctx, metrics.CommandLabels{
		OrganizationID: metrics.OrgIDToLabel(orgID),
		SiteID:         metrics.SiteIDToLabel(siteID),
		Kind:           commandKindLabel(kind),
		Result:         result,
	})
}

// OperationalMetrics is independent of customer alert persistence and tracing.
type OperationalMetrics interface {
	CommandStarted(ctx context.Context, kind, class string, queuedAt time.Time)
	CommandAttemptFinished(ctx context.Context, kind, class, result string, duration time.Duration)
	CommandCommitted(ctx context.Context, kind, class, result string, queuedAt time.Time)
	CommandPersistenceFailed(ctx context.Context, class string)
}

func commandClass(kind commandtype.Type) string {
	if kind == commandtype.FirmwareUpdate {
		return "firmware"
	}
	return "control"
}
func commandOutcome(ctx context.Context, err error) string {
	if err == nil {
		return "success"
	}
	code := connect.CodeOf(err)
	var fe fleeterror.FleetError
	if errors.As(err, &fe) {
		code = fe.GRPCCode
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) || code == connect.CodeDeadlineExceeded {
		return "timeout"
	}
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) || code == connect.CodeCanceled {
		return "canceled"
	}
	return "failure"
}
