package plugins

import (
	"context"

	"github.com/block/proto-fleet/server/internal/admissionctx"
	"github.com/block/proto-fleet/server/internal/domain/commandtype"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

func (p *PluginMiner) RunDryCoolerFanReversal(ctx context.Context, minutes uint32) (sdk.FanReversalResult, error) {
	if err := sdk.ValidateFanReversalMinutes(minutes); err != nil {
		return sdk.FanReversalUnknown, devicewrite.NotDispatched(fleeterror.NewInvalidArgumentError(err.Error()))
	}
	controller, ok := p.sdkDevice.(sdk.DeviceFanReverser)
	if !ok || !p.caps[sdk.CapabilityFanReversal] {
		return sdk.FanReversalUnknown, devicewrite.NotDispatched(fleeterror.NewUnimplementedError("the plugin does not support dry-cooler fan reversal"))
	}
	result := sdk.FanReversalUnknown
	err := p.dispatchWrite(ctx, commandtype.RunDryCoolerFanReversal, func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return devicewrite.NotDispatched(err)
		}
		runCtx, stop := sdk.FanReversalRunContext(ctx, sdk.FanReversalPluginTimeout(minutes))
		defer stop()
		defer admissionctx.WatchShutdown(ctx, stop)()
		if err := runCtx.Err(); err != nil {
			return devicewrite.NotDispatched(err)
		}
		if _, rpc := p.sdkDevice.(*sdk.DeviceGRPCClient); !rpc {
			sdk.ConfirmFanReversalHandoff(runCtx)
		}
		var err error
		result, err = controller.RunDryCoolerFanReversal(runCtx, minutes)
		return wrapPluginError(err, "dry-cooler fan reversal")
	})
	return result, err
}
