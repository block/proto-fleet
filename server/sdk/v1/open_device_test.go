package sdk

import (
	"context"
	"testing"

	pb "github.com/block/proto-fleet/server/sdk/v1/pb/generated"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type testDeviceOpener struct {
	Driver
	open func() (NewDeviceResult, error)
}

func (d testDeviceOpener) OpenDevice(context.Context, string, DeviceInfo, SecretBundle, DeviceOpenOptions) (NewDeviceResult, error) {
	return d.open()
}

func TestDriverGRPCServerOpenDeviceRejectsUnsupportedAndInvalidRequests(t *testing.T) {
	valid := &pb.OpenDeviceRequest{
		DeviceId: "device-123",
		Info:     &pb.DeviceInfo{},
		Secret:   &pb.SecretBundle{},
	}
	legacy := &DriverGRPCServer{Impl: fakeDriver{}}
	_, err := legacy.OpenDevice(t.Context(), valid)
	require.Equal(t, codes.Unimplemented, status.Code(err))

	opens := 0
	server := &DriverGRPCServer{
		Impl: testDeviceOpener{open: func() (NewDeviceResult, error) {
			opens++
			return NewDeviceResult{Device: fakeDevice{}}, nil
		}},
		devices: make(map[string]Device),
	}
	for _, tc := range []struct {
		name    string
		request *pb.OpenDeviceRequest
	}{
		{"missing ID", &pb.OpenDeviceRequest{Info: valid.Info, Secret: valid.Secret}},
		{"missing device info", &pb.OpenDeviceRequest{DeviceId: valid.DeviceId, Secret: valid.Secret}},
		{"missing secret", &pb.OpenDeviceRequest{DeviceId: valid.DeviceId, Info: valid.Info}},
		{"invalid scope size", &pb.OpenDeviceRequest{DeviceId: valid.DeviceId, Info: valid.Info, Secret: valid.Secret, SessionScope: []byte{1}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := server.OpenDevice(t.Context(), tc.request)
			require.Equal(t, codes.InvalidArgument, status.Code(err))
		})
	}
	require.Zero(t, opens)
}

func TestDriverGRPCServerOpenDevicePreservesActiveRegistration(t *testing.T) {
	const id = "device-123"
	var opens, starts, closes int
	server := &DriverGRPCServer{
		Impl: testDeviceOpener{open: func() (NewDeviceResult, error) {
			opens++
			return NewDeviceResult{Device: fakeDevice{
				startMiningFunc: func(context.Context) error { starts++; return nil },
				closeFunc:       func(context.Context) error { closes++; return nil },
			}}, nil
		}},
		devices: make(map[string]Device),
	}
	req := &pb.OpenDeviceRequest{DeviceId: id, Info: &pb.DeviceInfo{}, Secret: &pb.SecretBundle{}}
	first, err := server.OpenDevice(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, id, first.GetDeviceId())
	_, err = server.OpenDevice(t.Context(), req)
	require.Equal(t, codes.AlreadyExists, status.Code(err))
	require.Equal(t, 1, opens)
	require.Zero(t, closes)

	_, err = server.StartMining(t.Context(), &pb.DeviceRef{DeviceId: id})
	require.NoError(t, err)
	require.Equal(t, 1, starts)
}

type openDeviceResponsePeer struct{ pb.DriverClient }

func (openDeviceResponsePeer) OpenDevice(context.Context, *pb.OpenDeviceRequest, ...grpc.CallOption) (*pb.NewDeviceResponse, error) {
	return &pb.NewDeviceResponse{DeviceId: "other-device"}, nil
}

func TestDriverGRPCClientOpenDeviceRejectsMismatchedID(t *testing.T) {
	client := &DriverGRPCClient{client: openDeviceResponsePeer{}}
	result, err := client.OpenDevice(t.Context(), "device-123", DeviceInfo{}, SecretBundle{}, DeviceOpenOptions{})
	require.ErrorContains(t, err, "mismatched device ID")
	require.Nil(t, result.Device)
}
