package ct1

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	mdk "github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type standaloneFanReversalController struct {
	mdk.UnimplementedSystemServiceServer
	mdk.UnimplementedPowerServiceServer
	identity atomic.Pointer[string]
	writes   atomic.Int32
	minutes  atomic.Uint32
	reported atomic.Uint32
	failure  atomic.Pointer[status.Status]
}

const standaloneFanReversalDuration = 7

func (c *standaloneFanReversalController) GetSystemInfo(context.Context, *mdk.GetSystemInfoRequest) (*mdk.GetSystemInfoResponse, error) {
	return &mdk.GetSystemInfoResponse{Info: &mdk.SystemInfo{Id: *c.identity.Load(), Model: "CT1"}}, nil
}

func (c *standaloneFanReversalController) RunDryCoolerFanReverse(_ context.Context, req *mdk.RunDryCoolerFanReverseRequest) (*mdk.RunDryCoolerFanReverseResponse, error) {
	if failure := c.failure.Load(); failure != nil {
		return nil, failure.Err() //nolint:wrapcheck // The test server must send Frigate's exact status message.
	}
	c.writes.Add(1)
	c.minutes.Store(req.GetDurationMinutes())
	return &mdk.RunDryCoolerFanReverseResponse{Status: &mdk.DryCoolerFanReverseStatus{
		State: mdk.DryCoolerFanReverseState_DRY_COOLER_FAN_REVERSE_STATE_FINISHED, DurationMinutes: c.reported.Load(),
	}}, nil
}

func TestFanReversalVerifiesStandaloneControllerBeforeDispatch(t *testing.T) {
	controller := &standaloneFanReversalController{}
	controller.reported.Store(standaloneFanReversalDuration)
	controller.identity.Store(new("ct1"))
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := grpc.NewServer()
	mdk.RegisterSystemServiceServer(server, controller)
	mdk.RegisterPowerServiceServer(server, controller)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	host, portText, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	port, err := sdk.ParsePort(portText)
	require.NoError(t, err)
	device, err := NewDevice(t.Context(), "ct1", sdk.DeviceInfo{Host: host, Port: 8080, RPCPort: port, URLScheme: "http", SerialNumber: "ct1"}, sdk.UsernamePassword{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = device.Close(t.Context()) })

	result, err := device.RunDryCoolerFanReversal(t.Context(), standaloneFanReversalDuration)
	require.NoError(t, err)
	require.Equal(t, sdk.FanReversalFinished, result)
	require.EqualValues(t, 1, controller.writes.Load())
	require.EqualValues(t, standaloneFanReversalDuration, controller.minutes.Load())

	controller.identity.Store(new("replacement"))
	result, err = device.RunDryCoolerFanReversal(t.Context(), 9)
	require.Error(t, err)
	require.Equal(t, sdk.WriteNotDispatched, sdk.WriteEvidence(err).GetReason())
	require.Equal(t, string(sdk.WriteReasonStaleBinding), sdk.WriteEvidence(err).GetMetadata()["reason"])
	require.Equal(t, sdk.FanReversalUnknown, result)
	require.EqualValues(t, 1, controller.writes.Load())
	require.EqualValues(t, standaloneFanReversalDuration, controller.minutes.Load())

	controller.identity.Store(new("ct1"))
	result, err = device.RunDryCoolerFanReversal(t.Context(), 8)
	require.NoError(t, err)
	require.Equal(t, sdk.FanReversalUnknown, result, "a terminal reply must match the requested duration")
	require.EqualValues(t, 2, controller.writes.Load())
	require.EqualValues(t, 8, controller.minutes.Load())
	controller.reported.Store(0)
	result, err = device.RunDryCoolerFanReversal(t.Context(), 8)
	require.NoError(t, err)
	require.Equal(t, sdk.FanReversalFinished, result, "an omitted duration does not contradict the terminal state")

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = device.RunDryCoolerFanReversal(canceled, 8)
	require.Equal(t, sdk.WriteNotDispatched, sdk.WriteEvidence(err).GetReason())
	require.EqualValues(t, 3, controller.writes.Load())

	controller.failure.Store(status.New(codes.Unavailable, "container control is not configured"))
	_, err = device.RunDryCoolerFanReversal(t.Context(), 8)
	require.Equal(t, sdk.WriteNotDispatched, sdk.WriteEvidence(err).GetReason())
	controller.failure.Store(status.New(codes.Unavailable, "connection lost"))
	result, err = device.RunDryCoolerFanReversal(t.Context(), 8)
	require.NoError(t, err)
	require.Equal(t, sdk.FanReversalUnknown, result)
}

func TestFanReversalSimulator(t *testing.T) {
	for _, tc := range []struct {
		name    string
		setting string
		result  sdk.FanReversalResult
		code    codes.Code
	}{
		{"not-primary", "CT1_FAN_REVERSE_SCENARIO=not-primary", sdk.FanReversalUnknown, codes.FailedPrecondition},
		{"unsupported", "CT1_FAN_REVERSE_SUPPORTED=false", sdk.FanReversalUnknown, codes.Unimplemented},
		{"no-activation", "CT1_FAN_REVERSE_SCENARIO=no-activation", sdk.FanReversalUnknown, codes.OK},
		{"interrupted", "CT1_FAN_REVERSE_SCENARIO=interrupted", sdk.FanReversalStopped, codes.OK},
		{"lost-response", "CT1_FAN_REVERSE_SCENARIO=lost-response", sdk.FanReversalUnknown, codes.OK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			device := startSimulatedPair(t, "CT1_FAN_REVERSE_MINUTE=200ms", tc.setting).device
			result, err := device.RunDryCoolerFanReversal(t.Context(), 3)
			require.Equal(t, tc.code, status.Code(err), "%v", err)
			if tc.code != codes.OK {
				require.Equal(t, sdk.WriteNotDispatched, sdk.WriteEvidence(err).GetReason())
			}
			require.Equal(t, tc.result, result)
		})
	}
}

func TestFanReversalSimulatorAllowsReadbackAndRefusesDuplicate(t *testing.T) {
	device := startSimulatedPair(t, "CT1_FAN_REVERSE_MINUTE=500ms").device
	client, err := device.selectClient(t.Context(), true)
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() {
		result, err := device.RunDryCoolerFanReversal(t.Context(), 3)
		if err == nil && result != sdk.FanReversalFinished {
			err = status.Errorf(codes.Internal, "unexpected result %s", result)
		}
		done <- err
	}()
	require.Eventually(t, func() bool {
		settings, err := client.power.GetContainerControls(t.Context(), &mdk.GetContainerControlsRequest{})
		return err == nil && settings.GetDryCoolerFanReverse().GetState() == mdk.DryCoolerFanReverseState_DRY_COOLER_FAN_REVERSE_STATE_IN_PROGRESS
	}, time.Second, 10*time.Millisecond)
	_, err = device.RunDryCoolerFanReversal(t.Context(), 3)
	require.Equal(t, codes.FailedPrecondition, status.Code(err))
	require.ErrorContains(t, err, "already in progress")
	require.NoError(t, <-done)
}
