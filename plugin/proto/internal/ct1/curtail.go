package ct1

import (
	"context"
	"errors"
	"fmt"
	"time"

	mdk "github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var _ sdk.DeviceCurtailment = (*Device)(nil)

// Curtail stops all mining in the container. An acknowledged request does not
// prove that the boards stopped: Fleet confirms that from telemetry.
func (d *Device) Curtail(ctx context.Context, req sdk.CurtailRequest) error {
	if req.Level != sdk.CurtailLevelFull {
		return sdk.WriteRefused(sdk.NewErrCurtailCapabilityNotSupported(d.id, int32(req.Level)), sdk.WriteStageCapability, sdk.WriteReasonUnsupported)
	}
	return d.setCurtailed(ctx, true)
}

// Uncurtail lets the container mine again. A mining group that was paused
// before Curtail stays paused.
func (d *Device) Uncurtail(ctx context.Context, _ sdk.UncurtailRequest) error {
	return d.setCurtailed(ctx, false)
}

func (d *Device) setCurtailed(ctx context.Context, curtailed bool) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	c, err := d.verifiedWriteClient(ctx)
	if err != nil {
		return err
	}
	capability, err := readMiningGroupMode(ctx, c)
	if err != nil {
		return err
	}
	if curtailed {
		if err := checkNotStopped(ctx, c, capability); err != nil {
			return err
		}
		return d.stopContainer(ctx, c, capability)
	}
	if !capability.GetEnabled() {
		_, err = c.mining.StartMining(ctx, &mdk.StartMiningRequest{})
		return err
	}
	if !capability.GetSuspended() {
		return checkGroupMines(ctx, c)
	}
	return setContainerSuspended(ctx, c, capability, false)
}

// stopContainer uses the control that reaches the most boards in each mode.
// StopMining skips isolated boards, and it reaches just the default group once
// mining groups are enabled. The controller refuses a suspension while they are
// disabled.
func (d *Device) stopContainer(ctx context.Context, c *Client, capability *mdk.MiningGroupCapability) error {
	if !capability.GetEnabled() {
		_, err := c.mining.StopMining(ctx, &mdk.StopMiningRequest{})
		return err
	}
	if !capability.GetSuspended() {
		if err := d.checkSuspensionCanEnd(ctx, c); err != nil {
			return err
		}
	}
	return setContainerSuspended(ctx, c, capability, true)
}

// sleepContainer accepts a container that is already stopped: a daily schedule can find
// one that still sleeps.
func (d *Device) sleepContainer(ctx context.Context, c *Client) error {
	capability, err := readMiningGroupMode(ctx, c)
	if err != nil {
		return err
	}
	err = d.stopContainer(ctx, c, capability)
	var refusal sdk.SDKError
	if errors.As(err, &refusal) {
		// The command queue shows the reason of this code, and does not repeat the command.
		return sdk.WriteRefused(status.Error(codes.FailedPrecondition, refusal.Message), sdk.WriteStageCapability, sdk.WriteReasonUnsupported)
	}
	if status.Code(err) == codes.Aborted {
		// The controller refused the write, because its state changed after the read. This
		// evidence lets the command queue try again. Nothing else repeats a scheduled sleep.
		return sdk.WriteRefused(err, sdk.WriteStageConfigurationRead, sdk.WriteReasonStaleBinding)
	}
	return err
}

// checkNotStopped refuses to stop a container that is already stopped. Fleet can
// select it from readings that are a minute old, and an operator can have stopped it
// since. The refusal is evidence that Fleet must not start it at the end of the event.
func checkNotStopped(ctx context.Context, c *Client, capability *mdk.MiningGroupCapability) error {
	stopped := capability.GetSuspended()
	if !capability.GetEnabled() {
		wire, err := c.boards.GetContainerMap(ctx, &mdk.GetContainerMapRequest{})
		if err == nil {
			mining, statusErr := c.mining.GetMiningStatus(ctx, &mdk.GetMiningStatusRequest{})
			stopped, _, err = c.containerStopped(ctx, wire.GetContainerMap(), mining, statusErr)
		}
		if err != nil {
			return sdk.WriteRefused(fmt.Errorf("read mining state: %w", err), sdk.WriteStageConfigurationRead, sdk.WriteReasonReadFailed)
		}
	}
	if stopped {
		return sdk.WriteRefused(status.Error(codes.FailedPrecondition, "the container is already stopped"), sdk.WriteStageConfigurationRead, sdk.WriteReasonStaleBinding)
	}
	return nil
}

// resumeContainer ends a suspension only. It never changes a group's own mining
// intent, so it cannot start a group that an operator paused.
func resumeContainer(ctx context.Context, c *Client) error {
	capability, err := readMiningGroupMode(ctx, c)
	if err != nil {
		return err
	}
	if !capability.GetEnabled() {
		return sdk.WriteRefused(fmt.Errorf("mining groups are disabled; wake the container instead"), sdk.WriteStageConfigurationRead, sdk.WriteReasonStaleBinding)
	}
	return setContainerSuspended(ctx, c, capability, false)
}

// readMiningGroupMode returns nil for a controller without mining groups. Any
// other missing answer is an error: the wrong control would miss client boards.
func readMiningGroupMode(ctx context.Context, c *Client) (*mdk.MiningGroupCapability, error) {
	response, err := mdk.NewMiningGroupServiceClient(c.conn).GetMiningGroupCapability(ctx, &mdk.GetMiningGroupCapabilityRequest{})
	if status.Code(err) == codes.Unimplemented {
		return nil, nil
	}
	if err == nil && response.GetCapability() == nil {
		err = fmt.Errorf("controller returned no mode")
	}
	if err != nil {
		return nil, sdk.WriteRefused(fmt.Errorf("read mining group mode: %w", err), sdk.WriteStageConfigurationRead, sdk.WriteReasonReadFailed)
	}
	return response.Capability, nil
}

// checkSuspensionCanEnd repeats Fleet's version check with live values. Fleet's
// own record of the mining-group mode can be old, or missing after pairing. Two
// controllers share a suspension, and the one that is primary at the end of the
// event must start the container. Thus both need the version.
func (d *Device) checkSuspensionCanEnd(ctx context.Context, selected *Client) error {
	for _, c := range d.clients {
		readCtx, cancel := ctx, context.CancelFunc(func() {})
		if c != selected {
			readCtx, cancel = supplementContext(ctx)
		}
		response, err := c.system.GetSystemInfo(readCtx, &mdk.GetSystemInfoRequest{})
		cancel()
		version := response.GetInfo().GetVersion()
		switch {
		case err != nil && c != selected:
			// A controller that does not answer must not prevent curtailment.
		case err != nil:
			return sdk.WriteRefused(fmt.Errorf("read controller version: %w", err), sdk.WriteStageConfigurationRead, sdk.WriteReasonReadFailed)
		case sdk.ContainerGroupCurtailNeedsUpdate(version):
			return sdk.WriteRefused(sdk.SDKError{
				Code:    sdk.ErrCodeCurtailCapabilityNotSupported,
				Message: fmt.Sprintf("controller software %s could fail to start the container again; update it to %s or later", version, sdk.ContainerGroupCurtailMinVersion),
			}, sdk.WriteStageCapability, sdk.WriteReasonUnsupported)
		}
	}
	return nil
}

// checkGroupMines explains a restore that has no suspension to end. If someone
// enabled mining groups on the controller after StopMining, no group mines. Do
// not start one: an operator can have paused it.
func checkGroupMines(ctx context.Context, c *Client) error {
	response, err := mdk.NewMiningGroupServiceClient(c.conn).ListMiningGroups(ctx, &mdk.ListMiningGroupsRequest{})
	if err != nil {
		return sdk.WriteRefused(fmt.Errorf("read mining groups: %w", err), sdk.WriteStageConfigurationRead, sdk.WriteReasonReadFailed)
	}
	for _, group := range response.GetGroups() {
		if group.GetDesiredMining() {
			return nil
		}
	}
	return sdk.WriteRefused(fmt.Errorf("no mining group is set to mine; wake the default mining group to start the container"), sdk.WriteStageConfigurationRead, sdk.WriteReasonStaleBinding)
}

func setContainerSuspended(ctx context.Context, c *Client, capability *mdk.MiningGroupCapability, suspended bool) error {
	// Fleet repeats a command until telemetry confirms it. Every accepted write
	// advances the controller's state revision, also when nothing changes, and
	// that interrupts other mining-group work.
	if capability.GetSuspended() == suspended {
		return nil
	}
	result, err := mdk.NewMiningGroupServiceClient(c.conn).SetContainerMiningSuspended(ctx, &mdk.SetContainerMiningSuspendedRequest{
		ExpectedStateRevision: capability.GetStateRevision(), Suspended: suspended, IdempotencyKey: uuid.NewString(),
	})
	if err != nil {
		return err
	}
	if result.GetCapability().GetSuspended() != suspended {
		return fmt.Errorf("controller did not confirm the container suspension change")
	}
	return nil
}
