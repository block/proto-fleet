package command

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/authn"
	gatewaypb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/activity"
	"github.com/block/proto-fleet/server/internal/domain/commandtype"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/control"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
)

type fanReversalMiner struct {
	*containerMiningSiteMiner
	run func(context.Context, uint32) (sdk.FanReversalResult, error)
}

func (m *fanReversalMiner) RunDryCoolerFanReversal(ctx context.Context, minutes uint32) (sdk.FanReversalResult, error) {
	m.calls++
	return m.run(ctx, minutes)
}

func TestFanReversalAuthorizesCurrentSiteAndReleasesDatabaseBeforeWaiting(t *testing.T) {
	f := setupContainerMiningSiteTest(t)
	logs := &recordingActivityStore{}
	f.svc.activitySvc = activity.NewService(logs)
	emitter := &recordingCommandEmitter{}
	f.execution.metricsEmitter = emitter
	f.move(t, f.siteA)
	miner := &fanReversalMiner{containerMiningSiteMiner: f.miner}
	miner.siteID = f.siteA
	f.execution.minerService = containerMiningSiteGetter{miner: miner}
	ctx := authn.SetInfo(t.Context(), f.session)
	refused := fleeterror.NewForbiddenError("no cooling permission at this site")
	deny := func(_ context.Context, site *int64) error {
		require.NotNil(t, site)
		require.Equal(t, f.siteA, *site)
		return refused
	}
	_, err := f.svc.RunDryCoolerFanReversal(ctx, f.identifier, 2, deny)
	require.True(t, fleeterror.IsInvalidArgumentError(err))
	_, err = f.svc.RunDryCoolerFanReversal(ctx, f.identifier, 3, deny)
	require.ErrorIs(t, err, refused)
	_, err = f.svc.RunDryCoolerFanReversal(ctx, f.identifier, 3, func(context.Context, *int64) error {
		return errors.New("private authorization service details")
	})
	require.True(t, fleeterror.IsFailedPreconditionError(err))
	require.ErrorContains(t, err, "did not start")
	require.NotContains(t, err.Error(), "private")
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = f.svc.RunDryCoolerFanReversal(canceled, f.identifier, 3, deny)
	require.True(t, fleeterror.IsFailedPreconditionError(err))
	require.ErrorContains(t, err, "could not load")
	require.Zero(t, miner.calls)
	// A single connection makes any transaction held across the PLC call observable.
	f.conn.SetMaxOpenConns(1)
	miner.run = func(ctx context.Context, minutes uint32) (sdk.FanReversalResult, error) {
		require.EqualValues(t, 10, minutes)
		deadline, ok := ctx.Deadline()
		require.True(t, ok)
		require.Greater(t, time.Until(deadline), 12*time.Minute)
		dbCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		_, err := f.conn.ExecContext(dbCtx, "UPDATE device SET site_id = site_id WHERE id = $1", f.deviceID)
		require.NoError(t, err)
		return sdk.FanReversalFinished, nil
	}
	allow := func(context.Context, *int64) error { return nil }
	result, err := f.svc.RunDryCoolerFanReversal(ctx, f.identifier, 10, allow)
	require.NoError(t, err)
	require.Equal(t, sdk.FanReversalFinished, result)
	require.Len(t, logs.inserts, 1)
	require.Equal(t, "run_dry_cooler_fan_reversal", logs.inserts[0].Type)
	require.Equal(t, f.siteA, *logs.inserts[0].SiteID)
	require.Equal(t, f.identifier, logs.inserts[0].Metadata["device_identifier"])
	require.Len(t, emitter.events, 1)
	require.Equal(t, logs.inserts[0].Type, emitter.events[0].Kind)
	require.Equal(t, 1, miner.calls)
	miner.siteID = f.siteB
	_, err = f.svc.RunDryCoolerFanReversal(ctx, f.identifier, 3, allow)
	require.True(t, fleeterror.IsFailedPreconditionError(err))
	require.ErrorContains(t, err, "location changed")
	require.Len(t, logs.inserts, 2)
	require.Contains(t, logs.inserts[1].Description, "did not start")
	require.Equal(t, 1, miner.calls)
}

type fanReversalCapabilities bool

func (enabled fanReversalCapabilities) GetRawCapabilitiesForDevice(context.Context, string, string, string) sdk.Capabilities {
	return sdk.Capabilities{sdk.CapabilityFanReversal: bool(enabled)}
}

func TestFanReversalAvailabilityFollowsActiveRoute(t *testing.T) {
	f := setupContainerMiningSiteTest(t)
	available := func() bool {
		return f.svc.SupportsFanReversal(t.Context(), f.orgID, f.deviceID, f.identifier)
	}
	f.svc.SetPluginCapabilitiesProvider(fanReversalCapabilities(false))
	require.False(t, available())
	f.svc.SetPluginCapabilitiesProvider(fanReversalCapabilities(true))
	require.True(t, available())
	nodeID, registry := routeThroughFleetNode(t, f, gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V21)
	_, err := f.conn.ExecContext(t.Context(), "UPDATE discovered_device SET discovered_by_fleet_node_id = $1 WHERE id = (SELECT discovered_device_id FROM device WHERE id = $2)", nodeID, f.deviceID)
	require.NoError(t, err)
	require.False(t, available(), "the local plugin cannot supply a node command")
	for _, tc := range []struct {
		version         gatewaypb.CommandProtocolVersion
		supported, want bool
	}{
		{gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V21, true, false},
		{gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V22, false, false},
		{gatewaypb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V22, true, true},
	} {
		stream, err := registry.RegisterAuthenticated(nodeID, "session", tc.version, control.WithCT1FanReversal(tc.supported))
		require.NoError(t, err)
		require.Equal(t, tc.want, available())
		stream.Unregister()
		require.False(t, available())
	}
	_, err = f.conn.ExecContext(t.Context(), "UPDATE fleet_node SET deleted_at = now() WHERE id = $1", nodeID)
	require.NoError(t, err)
	require.False(t, available(), "a deleted node cannot fall back to the local plugin")
}

func TestFanReversalRefusalsDistinguishNodeAndControllerFailures(t *testing.T) {
	fenced := devicewrite.NotDispatched(fleeterror.NewFailedPreconditionError("an unresolved operation"))
	require.ErrorContains(t, fanReversalError(fenced), "Fleet blocked")
	require.ErrorContains(t, fanReversalError(devicewrite.NotDispatched(devicewrite.ErrStaleBinding)), "connection changed")
	overlap := sdk.WriteRefused(fleeterror.NewFailedPreconditionError("already in progress"), sdk.WriteStageDispatch, sdk.WriteReasonRejected)
	require.ErrorContains(t, fanReversalError(overlap), "already in progress")
	busy := devicewrite.NotDispatched(fleeterror.NewResourceExhaustedErrorf("slot unavailable"))
	require.True(t, fleeterror.IsResourceExhaustedError(fanReversalError(busy)))
	offline := devicewrite.NotDispatched(fleeterror.NewUnavailableErrorf("disconnected"))
	require.ErrorContains(t, fanReversalError(offline), "could not reach the container")
	raw := fanReversalError(errors.New("private driver details"))
	require.ErrorContains(t, raw, "could not confirm")
	require.NotContains(t, raw.Error(), "private driver details")
	rejected := sdk.WriteRefused(fleeterror.NewUnauthenticatedError("private token"), sdk.WriteStageAuthentication, sdk.WriteReasonRejected)
	err := fanReversalError(rejected)
	require.True(t, fleeterror.IsFailedPreconditionError(err))
	require.ErrorContains(t, err, "saved credentials")
	require.NotContains(t, err.Error(), "private token")
}

func TestFanReversalUnknownResultAndUncertainDelivery(t *testing.T) {
	f := setupContainerMiningSiteTest(t)
	f.move(t, f.siteA)
	miner := &fanReversalMiner{containerMiningSiteMiner: f.miner}
	miner.siteID = f.siteA
	f.execution.minerService = containerMiningSiteGetter{miner: miner}
	ctx := authn.SetInfo(t.Context(), f.session)
	start := func() (sdk.FanReversalResult, error) {
		return f.svc.RunDryCoolerFanReversal(ctx, f.identifier, 3, func(context.Context, *int64) error { return nil })
	}
	for _, tc := range []struct {
		name, status string
		deliveryErr  error
	}{
		{"plugin confirms controller timeout", "complete", nil},
		{"node disconnects after handoff", "unknown", devicewrite.UncertainDelivery(errors.New("Fleet Node disconnected"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			miner.run = func(ctx context.Context, _ uint32) (sdk.FanReversalResult, error) {
				return sdk.FanReversalUnknown, devicewrite.Dispatch(ctx, func(context.Context) error { return tc.deliveryErr })
			}
			result, err := start()
			require.NoError(t, err)
			require.Equal(t, sdk.FanReversalUnknown, result)
			var count int
			require.NoError(t, f.conn.QueryRowContext(ctx, "SELECT count(*) FROM device_write_attempt WHERE device_id = $1 AND status = $2", f.deviceID, tc.status).Scan(&count))
			require.Equal(t, 1, count)
		})
	}
	// A timeout confirmed by the plugin allowed the second call. The missing
	// node reply must prevent a third one, even with the same host and epoch.
	_, err := start()
	require.True(t, fleeterror.IsFailedPreconditionError(err))
	require.ErrorContains(t, err, "previous request")
	require.Equal(t, 2, miner.calls)
}

func TestFanReversalBlocksOnlyAnotherReversalDuringDispatch(t *testing.T) {
	f := setupContainerMiningSiteTest(t)
	f.move(t, f.siteA)
	ctx := authn.SetInfo(t.Context(), f.session)
	target, err := f.q.GetContainerMiningTarget(ctx, sqlc.GetContainerMiningTargetParams{DeviceIdentifier: f.identifier, OrgID: f.orgID})
	require.NoError(t, err)
	writes := devicewrite.NewService(f.conn)
	err = writes.WithHostAttempt(ctx, f.orgID, f.deviceID, target.WriteEpoch, commandtype.RunDryCoolerFanReversal, func(context.Context) error {
		// Use the original context to model a separate request.
		_, err := f.svc.RunDryCoolerFanReversal(ctx, f.identifier, 3, func(context.Context, *int64) error { return nil })
		require.ErrorContains(t, err, "previous request")
		return writes.WithHostAttempt(ctx, f.orgID, f.deviceID, target.WriteEpoch, commandtype.SetPowerTarget, func(context.Context) error {
			return nil
		})
	})
	require.NoError(t, err)
}

func TestFanReversalSiteMoveWaitsOnlyUntilHandoff(t *testing.T) {
	f := setupContainerMiningSiteTest(t)
	f.move(t, f.siteA)
	writes := devicewrite.NewService(f.conn)
	miner := &fanReversalMiner{containerMiningSiteMiner: f.miner}
	miner.siteID = f.siteA
	miner.run = func(ctx context.Context, _ uint32) (sdk.FanReversalResult, error) {
		err := writes.WithFanReversalDispatch(ctx, f.deviceID, func(sqlc.Querier) error { return nil }, func(sendCtx context.Context) error {
			// Site assignment takes this lock before it changes the container's site.
			var id int64
			err := f.conn.QueryRowContext(ctx, "SELECT id FROM device WHERE id = $1 FOR UPDATE NOWAIT", f.deviceID).Scan(&id)
			var lockError interface{ SQLState() string }
			require.ErrorAs(t, err, &lockError)
			require.Equal(t, "55P03", lockError.SQLState())
			sdk.ConfirmFanReversalHandoff(sendCtx)
			moveCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			_, err = f.conn.ExecContext(moveCtx, "UPDATE device SET site_id = $1 WHERE id = $2", f.siteB, f.deviceID)
			require.NoError(t, err)
			return nil
		})
		return sdk.FanReversalFinished, err
	}
	f.execution.minerService = containerMiningSiteGetter{miner: miner}
	ctx := authn.SetInfo(t.Context(), f.session)
	allowSiteA := func(_ context.Context, site *int64) error {
		if site != nil && *site == f.siteA {
			return nil
		}
		return fleeterror.NewForbiddenError("no cooling permission at this site")
	}
	_, err := f.svc.RunDryCoolerFanReversal(ctx, f.identifier, 3, allowSiteA)
	require.NoError(t, err)
	_, err = f.svc.RunDryCoolerFanReversal(ctx, f.identifier, 3, allowSiteA)
	require.Error(t, err)
	require.Equal(t, 1, miner.calls)
}
