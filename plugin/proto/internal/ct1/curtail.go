package ct1

import (
	"context"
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
// prove that the boards stopped: Fleet confirms that from facility power.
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

// setCurtailed uses the only control that covers every board in each mode.
// StopMining reaches just the default group once mining groups are enabled,
// and the controller refuses a suspension while they are disabled.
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
	if capability.GetEnabled() {
		return setContainerSuspended(ctx, c, capability, curtailed)
	}
	if curtailed {
		_, err = c.mining.StopMining(ctx, &mdk.StopMiningRequest{})
	} else {
		_, err = c.mining.StartMining(ctx, &mdk.StartMiningRequest{})
	}
	return err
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
// own record of the mining-group mode can be old, or missing after pairing.
func checkSuspensionCanEnd(ctx context.Context, c *Client) error {
	response, err := c.system.GetSystemInfo(ctx, &mdk.GetSystemInfoRequest{})
	if err != nil {
		return sdk.WriteRefused(fmt.Errorf("read controller version: %w", err), sdk.WriteStageConfigurationRead, sdk.WriteReasonReadFailed)
	}
	if version := response.GetInfo().GetVersion(); sdk.ContainerGroupCurtailNeedsUpdate(version) {
		return sdk.WriteRefused(fmt.Errorf("controller software %s could fail to start the container again; update it to %s or later", version, sdk.ContainerGroupCurtailMinVersion), sdk.WriteStageCapability, sdk.WriteReasonUnsupported)
	}
	return nil
}

func setContainerSuspended(ctx context.Context, c *Client, capability *mdk.MiningGroupCapability, suspended bool) error {
	// Fleet repeats a command until telemetry confirms it. Every accepted write
	// advances the controller's state revision, also when nothing changes, and
	// that interrupts other mining-group work.
	if capability.GetSuspended() == suspended {
		return nil
	}
	if suspended {
		if err := checkSuspensionCanEnd(ctx, c); err != nil {
			return err
		}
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
