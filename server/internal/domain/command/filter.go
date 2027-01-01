package command

import (
	"context"

	"github.com/block/proto-fleet/server/internal/domain/commandtype"
	"github.com/block/proto-fleet/server/internal/domain/session"
)

const (
	// CurtailUnsupportedFilterName tags equipment that cannot run the requested
	// curtail level. A retry cannot succeed, so the curtailment reconciler ends
	// the attempt.
	CurtailUnsupportedFilterName = "curtail_unsupported"
	// curtailSupportUnknownFilterName tags a device with no live record or no
	// loaded driver. A later attempt can still succeed.
	curtailSupportUnknownFilterName = "curtail_support_unknown"
)

// SkippedDevice describes one identifier excluded by a CommandFilter.
type SkippedDevice struct {
	DeviceIdentifier string
	DeviceName       string // for display; only the container filter sets it
	FilterName       string
	Reason           string
}

// CommandResult is the command-domain result before handlers project it back
// to the existing response protos.
type CommandResult struct {
	BatchIdentifier             string
	DispatchedCount             int
	Skipped                     []SkippedDevice
	DispatchedDeviceIdentifiers []string
}

// CommandFilterInput is what processCommand passes to each registered filter.
// Filters must not mutate DeviceIdentifiers.
type CommandFilterInput struct {
	CommandType       commandtype.Type
	OrganizationID    int64
	Actor             session.Actor
	Source            session.Source
	DeviceIdentifiers []string
	// FirmwareComponent is the component a FirmwareUpdate command updates;
	// empty for a device's main firmware and for every other command.
	FirmwareComponent string
}

// CommandFilterOutput partitions identifiers into kept and skipped.
type CommandFilterOutput struct {
	Kept    []string
	Skipped []SkippedDevice
}

// CommandFilter gates identifiers before enqueue. Filters run in registration
// order, each seeing only survivors from earlier filters.
//
// Policy exclusions are returned as Skipped, not errors.
type CommandFilter interface {
	Name() string
	Apply(ctx context.Context, in CommandFilterInput) (CommandFilterOutput, error)
}

// applyFilters accumulates skips while passing survivors through the chain.
func applyFilters(ctx context.Context, filters []CommandFilter, in CommandFilterInput) (kept []string, skipped []SkippedDevice, err error) {
	kept = in.DeviceIdentifiers
	for _, f := range filters {
		if len(kept) == 0 {
			break
		}
		stepIn := in
		stepIn.DeviceIdentifiers = kept
		out, err := f.Apply(ctx, stepIn)
		if err != nil {
			return nil, nil, err
		}
		kept = out.Kept
		skipped = append(skipped, out.Skipped...)
	}
	return kept, skipped, nil
}
