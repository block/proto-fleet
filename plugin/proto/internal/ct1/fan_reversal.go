package ct1

import (
	"context"
	"log/slog"

	mdk "github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// RunDryCoolerFanReversal waits for a PLC-owned reversal. The PLC rejects overlapping runs.
// Send one request to the selected primary. Other controls and reads can proceed.
func (d *Device) RunDryCoolerFanReversal(ctx context.Context, minutes uint32) (sdk.FanReversalResult, error) {
	if err := sdk.ValidateFanReversalMinutes(minutes); err != nil {
		return sdk.FanReversalUnknown, sdk.InvalidWriteRequest(err)
	}
	ctx, cancel := context.WithTimeout(ctx, sdk.FanReversalControllerTimeout(minutes))
	defer cancel()
	client, err := d.verifiedWriteClient(ctx)
	if err != nil {
		return sdk.FanReversalUnknown, err
	}
	if err := ctx.Err(); err != nil {
		return sdk.FanReversalUnknown, sdk.WriteRefused(err, sdk.WriteStageDispatch, sdk.WriteReasonTransportFailed)
	}
	res, err := client.power.RunDryCoolerFanReverse(ctx, &mdk.RunDryCoolerFanReverseRequest{DurationMinutes: minutes})
	if err != nil {
		// Frigate rejects invalid, unauthorized, overlapping, and unsupported
		// requests before it writes to the PLC.
		st := status.Convert(err)
		code := st.Code()
		// Frigate checks for a control backend before it calls the PLC.
		// A generic Unavailable can also mean the reply was lost.
		if code == codes.Unavailable && st.Message() == "container control is not configured" {
			return sdk.FanReversalUnknown, sdk.UnsupportedWrite(sdk.CapabilityFanReversal)
		}
		if containerControlRefused(code) || code == codes.Unauthenticated || code == codes.PermissionDenied {
			return sdk.FanReversalUnknown, sdk.WriteRefused(err, sdk.WriteStageDispatch, sdk.WriteReasonRejected)
		}
		// The PLC owns this ordered operation. The plugin can confirm that
		// its call returned even if the PLC result is unknown. WriteUnknown
		// would block ownership transfer as if the plugin could still send it.
		slog.WarnContext(ctx, "controller did not confirm fan reversal", "code", code.String())
		return sdk.FanReversalUnknown, nil
	}
	response := res.GetStatus()
	// Frigate reads the retained duration from the PLC. Zero is unreported.
	if reported := response.GetDurationMinutes(); reported != 0 && reported != minutes {
		return sdk.FanReversalUnknown, nil
	}
	state := response.GetState()
	if state == mdk.DryCoolerFanReverseState_DRY_COOLER_FAN_REVERSE_STATE_FINISHED {
		return sdk.FanReversalFinished, nil
	}
	if state == mdk.DryCoolerFanReverseState_DRY_COOLER_FAN_REVERSE_STATE_STOPPED {
		return sdk.FanReversalStopped, nil
	}
	return sdk.FanReversalUnknown, nil
}
