package sdk

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

const CapabilityFanReversal = "dry_cooler_fan_reversal"

// FanReversalRefusal limits controller details to known operator messages.
func FanReversalRefusal(message string) string {
	switch {
	case strings.Contains(message, "already in progress"):
		return "A fan reversal is already in progress."
	case strings.Contains(message, "control primary"), strings.Contains(message, "primary controller"):
		return "Only the primary controller can start a fan reversal."
	default:
		return "The controller refused the fan reversal request."
	}
}

type FanReversalResult string

const (
	FanReversalFinished FanReversalResult = "finished"
	FanReversalStopped  FanReversalResult = "stopped"
	FanReversalUnknown  FanReversalResult = "unknown"
)

// ParseFanReversalResult treats missing or unfamiliar replies as unconfirmed.
func ParseFanReversalResult(value string) FanReversalResult {
	switch FanReversalResult(value) {
	case FanReversalFinished, FanReversalStopped, FanReversalUnknown:
		return FanReversalResult(value)
	default:
		return FanReversalUnknown
	}
}

func ValidateFanReversalMinutes(minutes uint32) error {
	if minutes < 3 || minutes > 10 {
		return errors.New("choose a duration from 3 to 10 minutes")
	}
	return nil
}

// Allow the PLC 15 seconds to start and two extra minutes to finish.
// The remaining 30 seconds cover controller selection and delivery.
func FanReversalControllerTimeout(minutes uint32) time.Duration {
	return time.Duration(min(minutes, 10)+2)*time.Minute + 45*time.Second
}

// The plugin must have time to report an unknown result after a controller timeout.
func FanReversalPluginTimeout(minutes uint32) time.Duration {
	return FanReversalControllerTimeout(minutes) + 15*time.Second
}

// The node can spend 25 seconds opening a device before it calls the plugin.
// Allow another 20 seconds for command delivery and the acknowledgement.
func FanReversalFleetTimeout(minutes uint32) time.Duration {
	return FanReversalPluginTimeout(minutes) + 45*time.Second
}

type fanReversalHandoffKey struct{}

// WithFanReversalHandoff registers a callback for the first transport handoff.
func WithFanReversalHandoff(ctx context.Context, confirm func()) context.Context {
	return context.WithValue(ctx, fanReversalHandoffKey{}, sync.OnceFunc(confirm))
}

// ConfirmFanReversalHandoff reports that the transport accepted the request.
func ConfirmFanReversalHandoff(ctx context.Context) {
	if confirm, ok := ctx.Value(fanReversalHandoffKey{}).(func()); ok {
		confirm()
	}
}

// FanReversalRunContext lets the call wait for the controller after the caller
// disconnects. If the caller tracks handoff, cancellation still applies until
// the transport accepts the request.
func FanReversalRunContext(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	runCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	confirm, ok := ctx.Value(fanReversalHandoffKey{}).(func())
	if !ok {
		return runCtx, cancel
	}
	stopWatching := context.AfterFunc(ctx, cancel)
	if ctx.Err() != nil {
		cancel()
	}
	runCtx = WithFanReversalHandoff(runCtx, func() {
		stopWatching()
		confirm()
	})
	return runCtx, func() {
		stopWatching()
		cancel()
	}
}

type DeviceFanReverser interface {
	RunDryCoolerFanReversal(ctx context.Context, minutes uint32) (FanReversalResult, error)
}
