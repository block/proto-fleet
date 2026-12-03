package pairing

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"buf.build/go/protovalidate"
	"connectrpc.com/authn"
	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/protobuf/proto"

	commonv1 "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	fleetmanagementv1 "github.com/block/proto-fleet/server/generated/grpc/fleetmanagement/v1"
	gatewaypb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	minercommandv1 "github.com/block/proto-fleet/server/generated/grpc/minercommand/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/pairing/v1"
	"github.com/block/proto-fleet/server/generated/grpc/pairing/v1/pairingv1connect"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/domain/discoverylimits"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/control"
	fleetnodediscovery "github.com/block/proto-fleet/server/internal/domain/fleetnode/discovery"
	discoverymocks "github.com/block/proto-fleet/server/internal/domain/minerdiscovery/mocks"
	discoverymodels "github.com/block/proto-fleet/server/internal/domain/minerdiscovery/models"
	domainpairing "github.com/block/proto-fleet/server/internal/domain/pairing"
	pairingmocks "github.com/block/proto-fleet/server/internal/domain/pairing/mocks"
	"github.com/block/proto-fleet/server/internal/domain/session"
	storeinterfaces "github.com/block/proto-fleet/server/internal/domain/stores/interfaces"
	storemocks "github.com/block/proto-fleet/server/internal/domain/stores/interfaces/mocks"
	"github.com/block/proto-fleet/server/internal/handlers/interceptors"
	"github.com/block/proto-fleet/server/internal/handlers/middleware"
)

type stubFleetNodeDiscoveryRunner struct {
	mu          sync.Mutex
	nodeIDs     []int64
	eligibleErr error
	requests    []*pb.DiscoverRequest
	runErr      error
	warning     string
	devices     []*pb.Device
}

func (s *stubFleetNodeDiscoveryRunner) DiscoveryNodeIDs(context.Context, int64) ([]int64, error) {
	return s.nodeIDs, s.eligibleErr
}

func (s *stubFleetNodeDiscoveryRunner) RunOnNode(
	_ context.Context,
	nodeID int64,
	source string,
	req *pb.DiscoverRequest,
	onBatch func(*pb.DiscoverResponse) error,
) error {
	if err := fleetnodediscovery.ValidateRequest(req); err != nil {
		return err
	}
	cloned := proto.CloneOf(req)
	s.mu.Lock()
	s.requests = append(s.requests, cloned)
	s.mu.Unlock()
	if s.runErr != nil {
		return s.runErr
	}
	devices := s.devices
	if devices == nil {
		devices = []*pb.Device{
			{DeviceIdentifier: "shared", IpAddress: "192.168.1.10", Port: "4028"},
			{DeviceIdentifier: fmt.Sprintf("node-%d", nodeID), IpAddress: "192.168.1.11", Port: "4028"},
		}
	}
	if err := onBatch(&pb.DiscoverResponse{Devices: devices}); err != nil {
		return err
	}
	if s.warning != "" {
		if err := onBatch(&pb.DiscoverResponse{Warning: fmt.Sprintf("%s: %s", source, s.warning)}); err != nil {
			return err
		}
	}
	return nil
}

type alreadyPairedLookupStore struct {
	storeinterfaces.DeviceStore
	pairedIdentifiers []string
	requestedOrgID    int64
	requestedIDs      []string
	lookupErr         func(context.Context) error
}

func (s *alreadyPairedLookupStore) GetAlreadyPairedDeviceIdentifiers(ctx context.Context, orgID int64, deviceIdentifiers []string) ([]string, error) {
	s.requestedOrgID = orgID
	s.requestedIDs = slices.Clone(deviceIdentifiers)
	if s.lookupErr != nil {
		if err := s.lookupErr(ctx); err != nil {
			return nil, err
		}
	}
	return slices.Clone(s.pairedIdentifiers), nil
}

type blockingAlreadyPairedLookupStore struct {
	storeinterfaces.DeviceStore
	started chan<- struct{}
	release <-chan struct{}
}

type failingAlreadyPairedLookupStore struct {
	storeinterfaces.DeviceStore
	err error
}

func (s *failingAlreadyPairedLookupStore) GetAlreadyPairedDeviceIdentifiers(context.Context, int64, []string) ([]string, error) {
	return nil, s.err
}

func (s *blockingAlreadyPairedLookupStore) GetAlreadyPairedDeviceIdentifiers(ctx context.Context, _ int64, _ []string) ([]string, error) {
	s.started <- struct{}{}
	select {
	case <-s.release:
		return nil, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("pairing-state lookup canceled: %w", ctx.Err())
	}
}

type concurrentDiscoveryRunner struct{}

func (concurrentDiscoveryRunner) DiscoveryNodeIDs(context.Context, int64) ([]int64, error) {
	return []int64{7, 8}, nil
}

func (concurrentDiscoveryRunner) RunOnNode(
	ctx context.Context,
	nodeID int64,
	_ string,
	_ *pb.DiscoverRequest,
	onBatch func(*pb.DiscoverResponse) error,
) error {
	return onBatch(&pb.DiscoverResponse{Devices: []*pb.Device{{DeviceIdentifier: fmt.Sprintf("node-%d", nodeID)}}})
}

type terminalErrorAfterLookupStartsRunner struct {
	lookupStarted <-chan struct{}
	terminalErr   error
}

func (terminalErrorAfterLookupStartsRunner) DiscoveryNodeIDs(context.Context, int64) ([]int64, error) {
	return []int64{7, 8}, nil
}

func (r terminalErrorAfterLookupStartsRunner) RunOnNode(
	ctx context.Context,
	nodeID int64,
	_ string,
	_ *pb.DiscoverRequest,
	onBatch func(*pb.DiscoverResponse) error,
) error {
	if nodeID == 7 {
		return onBatch(&pb.DiscoverResponse{Devices: []*pb.Device{{DeviceIdentifier: "blocked-annotation"}}})
	}
	select {
	case <-r.lookupStarted:
		return r.terminalErr
	case <-ctx.Done():
		return fmt.Errorf("waiting to fail discovery: %w", ctx.Err())
	}
}

// ctxWithPerms builds the request context the auth interceptor would produce:
// session info plus the caller's effective org-scoped permissions.
func ctxWithPerms(perms ...string) context.Context {
	info := &session.Info{
		AuthMethod:     session.AuthMethodSession,
		SessionID:      "sess-1",
		UserID:         1,
		OrganizationID: 1,
		ExternalUserID: "user-1",
		Username:       "alice",
	}
	ctx := authn.SetInfo(context.Background(), info)
	return middleware.WithEffectivePermissions(ctx, authz.NewEffectivePermissions(
		[]authz.Assignment{{AssignmentID: 1, ScopeType: authz.ScopeOrg, Permissions: perms}},
	))
}

func TestFleetNodeDiscoveryRequest(t *testing.T) {
	ipList := &pb.DiscoverRequest{Mode: &pb.DiscoverRequest_IpList{IpList: &pb.IPListModeRequest{
		IpAddresses: []string{"192.168.1.10"}, Ports: []string{"4028"},
	}}}
	ipRange := &pb.DiscoverRequest{Mode: &pb.DiscoverRequest_IpRange{IpRange: &pb.IPRangeModeRequest{
		StartIp: "192.168.1.10", EndIp: "192.168.1.20", Ports: []string{"4028"},
	}}}
	networkScanRequest := func(localSubnet bool) *pb.DiscoverRequest {
		return &pb.DiscoverRequest{
			Mode: &pb.DiscoverRequest_NetworkScan{NetworkScan: &pb.NetworkScanModeRequest{
				Target: "192.168.1.0/24", Ports: []string{"4028"}, UseFleetNodeLocalSubnet: localSubnet,
			}},
		}
	}

	assert.Same(t, ipList, fleetNodeDiscoveryRequest(ipList))
	assert.Same(t, ipRange, fleetNodeDiscoveryRequest(ipRange))
	assert.Nil(t, fleetNodeDiscoveryRequest(&pb.DiscoverRequest{
		Mode: &pb.DiscoverRequest_Mdns{Mdns: &pb.MDNSModeRequest{}},
	}))
	manual := networkScanRequest(false)
	automatic := networkScanRequest(true)
	assert.Same(t, manual, fleetNodeDiscoveryRequest(manual))
	assert.Same(t, automatic, fleetNodeDiscoveryRequest(automatic))
}

func TestDiscoverRequest_IPListTargetLimit(t *testing.T) {
	addresses := make([]string, 4096)
	for i := range addresses {
		addresses[i] = "192.168.1.10"
	}
	request := &pb.DiscoverRequest{Mode: &pb.DiscoverRequest_IpList{IpList: &pb.IPListModeRequest{
		IpAddresses: addresses,
	}}}

	assert.NoError(t, protovalidate.Validate(request))
	request.GetIpList().IpAddresses = append(request.GetIpList().IpAddresses, "192.168.1.11")
	assert.Error(t, protovalidate.Validate(request))
}

func TestDiscover_AnnotatesAuthoritativePairingState(t *testing.T) {
	store := &alreadyPairedLookupStore{pairedIdentifiers: []string{"paired-rig-on-later-page", "paired-container-controller"}}
	runner := &stubFleetNodeDiscoveryRunner{
		nodeIDs: []int64{7},
		devices: []*pb.Device{
			{DeviceIdentifier: "paired-rig-on-later-page", DeviceClass: commonv1.DeviceClass_DEVICE_CLASS_RIG},
			{DeviceIdentifier: "paired-container-controller", DeviceClass: commonv1.DeviceClass_DEVICE_CLASS_CONTAINER},
			{DeviceIdentifier: "new-rig", DeviceClass: commonv1.DeviceClass_DEVICE_CLASS_RIG},
		},
	}
	client := discoveryClientForHandler(t, &Handler{
		pairingSvc: domainpairing.NewService(nil, store, nil, nil, nil, nil, nil, nil, nil),
		discovery:  runner,
	})
	stream, err := client.Discover(t.Context(), connect.NewRequest(&pb.DiscoverRequest{
		Mode: &pb.DiscoverRequest_NetworkScan{NetworkScan: &pb.NetworkScanModeRequest{UseFleetNodeLocalSubnet: true}},
	}))
	require.NoError(t, err)

	var devices []*pb.Device
	for stream.Receive() {
		devices = append(devices, stream.Msg().GetDevices()...)
	}
	require.NoError(t, stream.Err())
	require.Len(t, devices, 3)
	assert.Equal(t, int64(1), store.requestedOrgID)
	assert.ElementsMatch(t, []string{"paired-rig-on-later-page", "paired-container-controller", "new-rig"}, store.requestedIDs)
	pairedByID := make(map[string]bool, len(devices))
	for _, device := range devices {
		pairedByID[device.GetDeviceIdentifier()] = device.GetAlreadyPaired()
	}
	assert.True(t, pairedByID["paired-rig-on-later-page"])
	assert.True(t, pairedByID["paired-container-controller"])
	assert.False(t, pairedByID["new-rig"])
}

func TestDiscover_AnnotatesConcurrentSourcesBeforeSerializingResponses(t *testing.T) {
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	store := &blockingAlreadyPairedLookupStore{started: started, release: release}
	client := discoveryClientForHandler(t, &Handler{
		pairingSvc: domainpairing.NewService(nil, store, nil, nil, nil, nil, nil, nil, nil),
		discovery:  concurrentDiscoveryRunner{},
	})

	done := make(chan error, 1)
	go func() {
		stream, err := client.Discover(t.Context(), connect.NewRequest(&pb.DiscoverRequest{
			Mode: &pb.DiscoverRequest_NetworkScan{NetworkScan: &pb.NetworkScanModeRequest{UseFleetNodeLocalSubnet: true}},
		}))
		if err != nil {
			done <- err
			return
		}
		for stream.Receive() {
		}
		done <- stream.Err()
	}()

	for range 2 {
		select {
		case <-started:
		case <-time.After(time.Second):
			close(release)
			t.Fatal("pairing-state lookups were serialized")
		}
	}
	close(release)
	require.NoError(t, <-done)
}

func TestDiscover_TerminalSourceErrorCancelsBlockedAnnotation(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	store := &blockingAlreadyPairedLookupStore{started: started, release: release}
	terminalErr := fleeterror.NewUnauthenticatedError("expired Fleet Node session")
	h := &Handler{
		pairingSvc: domainpairing.NewService(nil, store, nil, nil, nil, nil, nil, nil, nil),
		discovery: terminalErrorAfterLookupStartsRunner{
			lookupStarted: started,
			terminalErr:   terminalErr,
		},
	}

	done := make(chan error, 1)
	go func() {
		done <- h.Discover(ctxWithPerms(authz.PermMinerPair), connect.NewRequest(&pb.DiscoverRequest{
			Mode: &pb.DiscoverRequest_NetworkScan{NetworkScan: &pb.NetworkScanModeRequest{UseFleetNodeLocalSubnet: true}},
		}), nil)
	}()

	select {
	case err := <-done:
		require.ErrorIs(t, err, terminalErr)
	case <-time.After(time.Second):
		t.Fatal("terminal source error did not cancel the blocked pairing-state lookup")
	}
}

func TestDiscover_AnnotationDeadlineReturnsPartialResultWarning(t *testing.T) {
	previousTimeout := fleetnodediscovery.DiscoverCommandTimeout
	fleetnodediscovery.DiscoverCommandTimeout = 200 * time.Millisecond
	t.Cleanup(func() { fleetnodediscovery.DiscoverCommandTimeout = previousTimeout })

	store := &alreadyPairedLookupStore{lookupErr: func(ctx context.Context) error {
		<-ctx.Done()
		return fmt.Errorf("lookup stopped: %w", ctx.Err())
	}}
	client := discoveryClientForHandler(t, &Handler{
		pairingSvc: domainpairing.NewService(nil, store, nil, nil, nil, nil, nil, nil, nil),
		discovery: &stubFleetNodeDiscoveryRunner{
			nodeIDs: []int64{7},
			devices: []*pb.Device{{DeviceIdentifier: "discovered-before-timeout"}},
		},
	})
	stream, err := client.Discover(t.Context(), connect.NewRequest(&pb.DiscoverRequest{
		Mode: &pb.DiscoverRequest_NetworkScan{NetworkScan: &pb.NetworkScanModeRequest{UseFleetNodeLocalSubnet: true}},
	}))
	require.NoError(t, err)

	var devices []*pb.Device
	var warnings []string
	for stream.Receive() {
		devices = append(devices, stream.Msg().GetDevices()...)
		if warning := stream.Msg().GetWarning(); warning != "" {
			warnings = append(warnings, warning)
		}
	}
	require.NoError(t, stream.Err())
	assert.Empty(t, devices)
	assert.Equal(t, []string{discoverylimits.RequestTimeoutWarning}, warnings)
	assert.Equal(t, []string{"discovered-before-timeout"}, store.requestedIDs)
}

func TestDiscover_CallerCancellationDuringAnnotationIsQuiet(t *testing.T) {
	ctx, cancel := context.WithCancel(ctxWithPerms(authz.PermMinerPair))
	store := &alreadyPairedLookupStore{lookupErr: func(lookupCtx context.Context) error {
		cancel()
		<-lookupCtx.Done()
		return fmt.Errorf("lookup stopped: %w", lookupCtx.Err())
	}}
	h := &Handler{
		pairingSvc: domainpairing.NewService(nil, store, nil, nil, nil, nil, nil, nil, nil),
		discovery: &stubFleetNodeDiscoveryRunner{
			nodeIDs: []int64{7},
			devices: []*pb.Device{{DeviceIdentifier: "canceled-device"}},
		},
	}

	err := h.Discover(ctx, connect.NewRequest(&pb.DiscoverRequest{
		Mode: &pb.DiscoverRequest_NetworkScan{NetworkScan: &pb.NetworkScanModeRequest{UseFleetNodeLocalSubnet: true}},
	}), nil)
	require.NoError(t, err)
}

func TestDiscover_AnnotationLookupFailureFailsClosed(t *testing.T) {
	lookupErr := errors.New("pairing lookup failed")
	store := &failingAlreadyPairedLookupStore{err: lookupErr}
	client := discoveryClientForHandler(t, &Handler{
		pairingSvc: domainpairing.NewService(nil, store, nil, nil, nil, nil, nil, nil, nil),
		discovery:  concurrentDiscoveryRunner{},
	})

	stream, err := client.Discover(t.Context(), connect.NewRequest(&pb.DiscoverRequest{
		Mode: &pb.DiscoverRequest_NetworkScan{NetworkScan: &pb.NetworkScanModeRequest{UseFleetNodeLocalSubnet: true}},
	}))
	require.NoError(t, err)

	var devices []*pb.Device
	for stream.Receive() {
		devices = append(devices, stream.Msg().GetDevices()...)
	}
	assert.Empty(t, devices)
	assert.Equal(t, connect.CodeInternal, connect.CodeOf(stream.Err()))
	assert.ErrorContains(t, stream.Err(), lookupErr.Error())
}

func TestDiscoverRequest_RawPortLimit(t *testing.T) {
	requests := []func([]string) *pb.DiscoverRequest{
		func(ports []string) *pb.DiscoverRequest {
			return &pb.DiscoverRequest{Mode: &pb.DiscoverRequest_IpList{IpList: &pb.IPListModeRequest{
				IpAddresses: []string{"10.0.0.1"}, Ports: ports,
			}}}
		},
		func(ports []string) *pb.DiscoverRequest {
			return &pb.DiscoverRequest{Mode: &pb.DiscoverRequest_IpRange{IpRange: &pb.IPRangeModeRequest{
				StartIp: "10.0.0.1", EndIp: "10.0.0.2", Ports: ports,
			}}}
		},
		func(ports []string) *pb.DiscoverRequest {
			return &pb.DiscoverRequest{Mode: &pb.DiscoverRequest_NetworkScan{NetworkScan: &pb.NetworkScanModeRequest{
				Target: "10.0.0.0/20", Ports: ports,
			}}}
		},
	}
	for _, request := range requests {
		t.Run(fmt.Sprintf("%T", request(nil).GetMode()), func(t *testing.T) {
			// Duplicate strings still consume the raw request budget, before normalization.
			ports := make([]string, 10)
			for i := range ports {
				ports[i] = "80"
			}
			assert.NoError(t, protovalidate.Validate(request(ports)))
			assert.Error(t, protovalidate.Validate(request(slices.Concat(ports, []string{"80"}))))
		})
	}
}

func TestForwardDiscoverySources_FansOutManualRequestsAndDeduplicates(t *testing.T) {
	requests := []*pb.DiscoverRequest{
		{Mode: &pb.DiscoverRequest_IpList{IpList: &pb.IPListModeRequest{IpAddresses: []string{"192.168.1.10"}, Ports: []string{"4028"}}}},
		{Mode: &pb.DiscoverRequest_IpRange{IpRange: &pb.IPRangeModeRequest{StartIp: "192.168.1.10", EndIp: "192.168.1.20", Ports: []string{"4028"}}}},
		{Mode: &pb.DiscoverRequest_NetworkScan{NetworkScan: &pb.NetworkScanModeRequest{Target: "192.168.1.0/24", Ports: []string{"4028"}}}},
	}

	for _, req := range requests {
		t.Run(fmt.Sprintf("%T", req.GetMode()), func(t *testing.T) {
			runner := &stubFleetNodeDiscoveryRunner{
				nodeIDs: []int64{7, 8},
				warning: "node busy",
			}
			h := &Handler{discovery: runner}
			serverResults := make(chan *pb.DiscoverResponse, 1)
			serverResults <- &pb.DiscoverResponse{Devices: []*pb.Device{{
				DeviceIdentifier: "shared", IpAddress: "192.168.1.10", Port: "4028",
			}}}
			close(serverResults)
			var sent []*pb.Device
			var warnings []string
			fwd := newDedupForwarder(nil, func(resp *pb.DiscoverResponse) error {
				sent = append(sent, resp.GetDevices()...)
				if resp.GetWarning() != "" {
					warnings = append(warnings, resp.GetWarning())
				}
				return nil
			}, nil)

			require.NoError(t, h.forwardDiscoverySources(ctxWithPerms(authz.PermMinerPair), 1, serverResults, req, fwd))
			assert.ElementsMatch(t, []string{"Fleet Node: node busy", "Fleet Node: node busy"}, warnings)

			require.Len(t, runner.requests, 2)
			for _, got := range runner.requests {
				assert.True(t, proto.Equal(req, got), "manual request must reach every node unchanged")
			}
			ids := make([]string, 0, len(sent))
			for _, device := range sent {
				ids = append(ids, device.GetDeviceIdentifier())
			}
			assert.ElementsMatch(t, []string{"shared", "node-7", "node-8"}, ids)
		})
	}
}

func TestForwardServerDiscoveryResults_BatchesSingletonsBeforeLookup(t *testing.T) {
	results := make(chan *pb.DiscoverResponse, discoveryLookupBatchSize+1)
	for i := range discoveryLookupBatchSize + 1 {
		identifier := fmt.Sprintf("server-%d", i)
		results <- &pb.DiscoverResponse{Devices: []*pb.Device{{DeviceIdentifier: identifier}}}
	}
	close(results)
	var lookupBatchSizes, sentBatchSizes []int
	var lookedUpIdentifiers, sentIdentifiers []string
	fwd := newDedupForwarder(
		func(_ context.Context, devices []*pb.Device) error {
			lookupBatchSizes = append(lookupBatchSizes, len(devices))
			for _, device := range devices {
				lookedUpIdentifiers = append(lookedUpIdentifiers, device.GetDeviceIdentifier())
			}
			return nil
		},
		func(response *pb.DiscoverResponse) error {
			sentBatchSizes = append(sentBatchSizes, len(response.GetDevices()))
			for _, device := range response.GetDevices() {
				sentIdentifiers = append(sentIdentifiers, device.GetDeviceIdentifier())
			}
			return nil
		},
		nil,
	)

	require.NoError(t, forwardServerDiscoveryResults(t.Context(), results, fwd, time.Hour))
	assert.Equal(t, []int{discoveryLookupBatchSize, 1}, lookupBatchSizes)
	assert.Equal(t, []int{discoveryLookupBatchSize, 1}, sentBatchSizes)
	assert.Equal(t, lookedUpIdentifiers, sentIdentifiers)
	require.Len(t, sentIdentifiers, discoveryLookupBatchSize+1)
	assert.Equal(t, "server-0", sentIdentifiers[0])
	assert.Equal(t, fmt.Sprintf("server-%d", discoveryLookupBatchSize), sentIdentifiers[len(sentIdentifiers)-1])
}

func TestForwardServerDiscoveryResults_FlushesAfterMaximumDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		results := make(chan *pb.DiscoverResponse, 1)
		results <- &pb.DiscoverResponse{Devices: []*pb.Device{{DeviceIdentifier: "server-1"}}}
		sent := make(chan *pb.DiscoverResponse)
		prepared := make(chan error, 1)
		fwd := newDedupForwarder(
			func(ctx context.Context, _ []*pb.Device) error {
				prepared <- ctx.Err()
				return nil
			},
			func(response *pb.DiscoverResponse) error {
				sent <- response
				return nil
			},
			nil,
		)
		started := time.Now()
		done := make(chan error, 1)
		go func() {
			done <- forwardServerDiscoveryResults(ctx, results, fwd, 100*time.Millisecond)
		}()

		response := <-sent
		require.NoError(t, <-prepared)
		assert.Equal(t, 100*time.Millisecond, time.Since(started))
		require.Len(t, response.GetDevices(), 1)
		assert.Equal(t, "server-1", response.GetDevices()[0].GetDeviceIdentifier())

		cancel()
		require.ErrorIs(t, <-done, context.Canceled)
	})
}

func TestForwardServerDiscoveryResults_FlushesImmediatelyNearDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		results := make(chan *pb.DiscoverResponse, 1)
		results <- &pb.DiscoverResponse{Devices: []*pb.Device{{DeviceIdentifier: "server-1"}}}
		sent := make(chan *pb.DiscoverResponse)
		prepared := make(chan error, 1)
		fwd := newDedupForwarder(
			func(ctx context.Context, _ []*pb.Device) error {
				prepared <- ctx.Err()
				return nil
			},
			func(response *pb.DiscoverResponse) error {
				sent <- response
				return nil
			},
			nil,
		)
		started := time.Now()
		done := make(chan error, 1)
		go func() {
			done <- forwardServerDiscoveryResults(ctx, results, fwd, 100*time.Millisecond)
		}()

		response := <-sent
		require.NoError(t, <-prepared)
		assert.Zero(t, time.Since(started))
		require.Len(t, response.GetDevices(), 1)

		cancel()
		require.ErrorIs(t, <-done, context.Canceled)
	})
}

func TestForwardServerDiscoveryResults_PreservesWarningOrder(t *testing.T) {
	results := make(chan *pb.DiscoverResponse, 3)
	results <- &pb.DiscoverResponse{Devices: []*pb.Device{{DeviceIdentifier: "before"}}}
	results <- &pb.DiscoverResponse{
		Devices: []*pb.Device{{DeviceIdentifier: "warning-device"}},
		Warning: "server warning",
	}
	results <- &pb.DiscoverResponse{Devices: []*pb.Device{{DeviceIdentifier: "after"}}}
	close(results)
	var sent []*pb.DiscoverResponse
	fwd := newDedupForwarder(nil, func(response *pb.DiscoverResponse) error {
		sent = append(sent, response)
		return nil
	}, nil)

	require.NoError(t, forwardServerDiscoveryResults(t.Context(), results, fwd, time.Hour))
	require.Len(t, sent, 3)
	require.Len(t, sent[0].GetDevices(), 1)
	require.Len(t, sent[1].GetDevices(), 1)
	require.Len(t, sent[2].GetDevices(), 1)
	assert.Equal(t, "before", sent[0].GetDevices()[0].GetDeviceIdentifier())
	assert.Equal(t, "server warning", sent[1].GetWarning())
	assert.Equal(t, "warning-device", sent[1].GetDevices()[0].GetDeviceIdentifier())
	assert.Equal(t, "after", sent[2].GetDevices()[0].GetDeviceIdentifier())
}

func TestForwardDiscoverySources_CanceledContextDoesNotDispatch(t *testing.T) {
	runner := &stubFleetNodeDiscoveryRunner{nodeIDs: []int64{7, 8}}
	h := &Handler{discovery: runner}
	serverResults := make(chan *pb.DiscoverResponse)
	close(serverResults)
	ctx, cancel := context.WithCancel(ctxWithPerms(authz.PermMinerPair))
	cancel()
	fwd := newDedupForwarder(nil, func(*pb.DiscoverResponse) error { return nil }, nil)

	require.NoError(t, h.forwardDiscoverySources(ctx, 1, serverResults, &pb.DiscoverRequest{
		Mode: &pb.DiscoverRequest_IpList{IpList: &pb.IPListModeRequest{IpAddresses: []string{"192.168.1.10"}}},
	}, fwd))

	assert.Empty(t, runner.requests)
}

func TestForwardDiscoverySources_EligibleNodeLookupFailureKeepsServerResults(t *testing.T) {
	runner := &stubFleetNodeDiscoveryRunner{eligibleErr: errors.New("lookup failed")}
	h := &Handler{discovery: runner}
	serverResults := make(chan *pb.DiscoverResponse, 1)
	serverResults <- &pb.DiscoverResponse{Devices: []*pb.Device{{DeviceIdentifier: "server"}}}
	close(serverResults)
	var sent []*pb.Device
	var warnings []string
	fwd := newDedupForwarder(nil, func(resp *pb.DiscoverResponse) error {
		sent = append(sent, resp.GetDevices()...)
		if resp.GetWarning() != "" {
			warnings = append(warnings, resp.GetWarning())
		}
		return nil
	}, nil)
	require.NoError(t, h.forwardDiscoverySources(ctxWithPerms(authz.PermMinerPair), 1, serverResults, &pb.DiscoverRequest{
		Mode: &pb.DiscoverRequest_IpList{IpList: &pb.IPListModeRequest{IpAddresses: []string{"192.168.1.10"}}},
	}, fwd))
	assert.Empty(t, runner.requests)
	require.Len(t, sent, 1)
	assert.Equal(t, "server", sent[0].GetDeviceIdentifier())
	assert.Equal(t, []string{"Fleet Nodes: unable to list connected nodes"}, warnings)
}

func TestForwardDiscoverySources_AuthenticationAndLookupValidationErrorsAreTerminal(t *testing.T) {
	for _, sourceErr := range []error{fleeterror.NewInvalidArgumentError("invalid target"), fleeterror.NewUnauthenticatedError("expired session"), fleeterror.NewForbiddenError("no permission")} {
		for _, lookup := range []bool{false, true} {
			if !lookup && fleeterror.IsInvalidArgumentError(sourceErr) {
				continue // Node-specific target policy failures are source warnings.
			}
			t.Run(fmt.Sprintf("%v/lookup-%t", sourceErr, lookup), func(t *testing.T) {
				runner := &stubFleetNodeDiscoveryRunner{nodeIDs: []int64{7}, runErr: sourceErr}
				if lookup {
					runner.eligibleErr = sourceErr
				}
				h := &Handler{discovery: runner}
				serverResults := make(chan *pb.DiscoverResponse)
				close(serverResults)
				fwd := newDedupForwarder(nil, func(resp *pb.DiscoverResponse) error { assert.Empty(t, resp.GetWarning()); return nil }, nil)
				err := h.forwardDiscoverySources(t.Context(), 1, serverResults, &pb.DiscoverRequest{Mode: &pb.DiscoverRequest_IpList{IpList: &pb.IPListModeRequest{IpAddresses: []string{"192.168.1.10"}}}}, fwd)
				require.ErrorIs(t, err, sourceErr)
			})
		}
	}
}

func TestDiscover_NodeFailureKeepsLaterServerResults(t *testing.T) {
	for _, tc := range []struct {
		name              string
		req               *pb.DiscoverRequest
		serverIP          string
		rejectCredentials bool
	}{
		{"public address", &pb.DiscoverRequest{Mode: &pb.DiscoverRequest_IpList{IpList: &pb.IPListModeRequest{IpAddresses: []string{"8.8.8.8"}, Ports: []string{"4028"}}}}, "8.8.8.8", false},
		{"miner credentials rejected", &pb.DiscoverRequest{Mode: &pb.DiscoverRequest_IpList{IpList: &pb.IPListModeRequest{IpAddresses: []string{"192.168.1.10"}, Ports: []string{"4028"}}}}, "192.168.1.10", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			warningSeen := make(chan struct{})
			ctrl := gomock.NewController(t)
			discoverer := discoverymocks.NewMockDiscoverer(ctrl)
			discoverer.EXPECT().Discover(gomock.Any(), gomock.Any(), "4028").DoAndReturn(
				func(_ context.Context, ip, _ string) (*discoverymodels.DiscoveredDevice, error) {
					if ip != tc.serverIP {
						return nil, nil
					}
					// A real server result must survive after the node warning reaches the client.
					select {
					case <-warningSeen:
						return &discoverymodels.DiscoveredDevice{Device: pb.Device{DeviceIdentifier: "server", FirmwareVersion: "1"}}, nil
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				}).AnyTimes()
			store := storemocks.NewMockDiscoveredDeviceStore(ctrl)
			store.EXPECT().SaveDirect(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, _ discoverymodels.DeviceOrgIdentifier, device *discoverymodels.DiscoveredDevice) (*discoverymodels.DiscoveredDevice, error) {
					return device, nil
				})
			caps := pairingmocks.NewMockCapabilitiesProvider(ctrl)
			caps.EXPECT().GetMinerCapabilitiesForDevice(gomock.Any(), gomock.Any()).Return(nil)
			var runner fleetNodeDiscoveryRunner = &stubFleetNodeDiscoveryRunner{nodeIDs: []int64{7}}
			if tc.rejectCredentials {
				reg := control.NewRegistry()
				nodeStream := reg.Register(7)
				nodeStream.SetDiscoveryConfig(&gatewaypb.DiscoveryConfig{Ranges: []string{"192.168.1.0/24"}})
				defer nodeStream.Unregister()
				go func() {
					select {
					case cmd := <-nodeStream.Outgoing:
						nodeStream.PublishAck(&gatewaypb.ControlAck{CommandId: cmd.GetCommandId(), Code: gatewaypb.AckCode_ACK_CODE_UNAUTHENTICATED})
					case <-ctx.Done():
					}
				}()
				runner = credentialAckDiscoveryRunner{fleetnodediscovery.NewService(reg, nil)}
			}
			client := discoveryClientForHandler(t, &Handler{
				pairingSvc: domainpairing.NewService(store, &alreadyPairedLookupStore{}, nil, nil, nil, discoverer, caps, nil, nil),
				discovery:  runner,
			})
			stream, err := client.Discover(ctx, connect.NewRequest(tc.req))
			require.NoError(t, err)
			var devices []*pb.Device
			var warnings []string
			for stream.Receive() {
				response := stream.Msg()
				if response.GetWarning() != "" {
					warnings = append(warnings, response.GetWarning())
					if len(warnings) == 1 {
						close(warningSeen)
					}
				}
				devices = append(devices, response.GetDevices()...)
			}
			require.NoError(t, stream.Err())
			require.Len(t, warnings, 1)
			assert.Contains(t, warnings[0], "Fleet Node:")
			assert.NotContains(t, warnings[0], "Fleet Node 7")
			require.Len(t, devices, 1)
			assert.Equal(t, "server", devices[0].GetDeviceIdentifier())
			assert.Equal(t, tc.serverIP, devices[0].GetIpAddress())
		})
	}
}

func TestForwardDiscoverySources_StreamInvalidArgumentStaysTerminal(t *testing.T) {
	sendErr := fleeterror.NewInvalidArgumentError("stream rejected response")
	h := &Handler{discovery: &stubFleetNodeDiscoveryRunner{nodeIDs: []int64{7}}}
	fwd := newDedupForwarder(nil, func(*pb.DiscoverResponse) error { return sendErr }, nil)
	err := h.forwardDiscoverySources(t.Context(), 1, nil, &pb.DiscoverRequest{Mode: &pb.DiscoverRequest_IpList{IpList: &pb.IPListModeRequest{IpAddresses: []string{"10.0.0.1"}}}}, fwd)
	require.ErrorIs(t, err, sendErr)
	require.ErrorIs(t, fwd.failure(), sendErr)
}

func TestDiscover_ServerDefaultsUnavailableStillScansNodes(t *testing.T) {
	for _, defaults := range [][]string{nil, {"not-a-port"}} {
		t.Run(fmt.Sprint(defaults), func(t *testing.T) {
			runner := &stubFleetNodeDiscoveryRunner{nodeIDs: []int64{7}}
			client := discoveryClientWithDefaultPorts(t, runner, defaults)
			stream, err := client.Discover(t.Context(), connect.NewRequest(&pb.DiscoverRequest{Mode: &pb.DiscoverRequest_IpList{IpList: &pb.IPListModeRequest{IpAddresses: []string{"192.168.1.10"}}}}))
			require.NoError(t, err)
			var devices []*pb.Device
			var warnings []string
			for stream.Receive() {
				devices = append(devices, stream.Msg().GetDevices()...)
				if stream.Msg().GetWarning() != "" {
					warnings = append(warnings, stream.Msg().GetWarning())
				}
			}
			require.NoError(t, stream.Err())
			require.Len(t, runner.requests, 1)
			require.Len(t, devices, 2)
			require.Len(t, warnings, 1)
			assert.Equal(t, "Fleet Server: discovery failed", warnings[0])
		})
	}
}

func TestDiscover_InvalidInputIsTerminalBeforeFanOut(t *testing.T) {
	for _, req := range []*pb.DiscoverRequest{
		{Mode: &pb.DiscoverRequest_IpList{IpList: &pb.IPListModeRequest{}}},
		{Mode: &pb.DiscoverRequest_IpList{IpList: &pb.IPListModeRequest{Ports: []string{"4028"}}}},
		{Mode: &pb.DiscoverRequest_IpList{IpList: &pb.IPListModeRequest{IpAddresses: []string{"192.168.1.10"}, Ports: []string{"bad"}}}},
		{Mode: &pb.DiscoverRequest_IpList{IpList: &pb.IPListModeRequest{IpAddresses: []string{"192.168.1.0/24"}}}},
		{Mode: &pb.DiscoverRequest_IpRange{IpRange: &pb.IPRangeModeRequest{StartIp: "10.0.0.2", EndIp: "10.0.0.1"}}},
		{Mode: &pb.DiscoverRequest_NetworkScan{NetworkScan: &pb.NetworkScanModeRequest{Target: "not/a/target"}}},
		{Mode: &pb.DiscoverRequest_NetworkScan{NetworkScan: &pb.NetworkScanModeRequest{Target: "192.168.1.0/24", UseFleetNodeLocalSubnet: true, Ports: []string{"70000"}}}},
	} {
		t.Run(req.String(), func(t *testing.T) {
			runner := &stubFleetNodeDiscoveryRunner{nodeIDs: []int64{7}}
			client := discoveryClientWithDefaultPorts(t, runner, nil)
			stream, err := client.Discover(t.Context(), connect.NewRequest(req))
			if err == nil {
				assert.False(t, stream.Receive())
				err = stream.Err()
			}
			require.Error(t, err)
			assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
			assert.Empty(t, runner.requests)
		})
	}
}

func discoveryClientWithDefaultPorts(t *testing.T, runner *stubFleetNodeDiscoveryRunner, defaults []string) pairingv1connect.PairingServiceClient {
	t.Helper()
	caps := pairingmocks.NewMockCapabilitiesProvider(gomock.NewController(t))
	caps.EXPECT().GetDefaultDiscoveryPorts(gomock.Any()).Return(defaults).AnyTimes()
	return discoveryClientForHandler(t, &Handler{pairingSvc: domainpairing.NewService(nil, &alreadyPairedLookupStore{}, nil, nil, nil, nil, caps, nil, nil), discovery: runner})
}

func discoveryClientForHandler(t *testing.T, h *Handler) pairingv1connect.PairingServiceClient {
	t.Helper()
	_, handler := pairingv1connect.NewPairingServiceHandler(h, connect.WithInterceptors(interceptors.NewErrorMappingInterceptor()))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r.WithContext(ctxWithPerms(authz.PermMinerPair)))
	}))
	t.Cleanup(server.Close)
	return pairingv1connect.NewPairingServiceClient(server.Client(), server.URL)
}

func TestSelectedDeviceIdentifiers_IncludeDevices(t *testing.T) {
	selector := &minercommandv1.DeviceSelector{
		SelectionType: &minercommandv1.DeviceSelector_IncludeDevices{
			IncludeDevices: &commonv1.DeviceIdentifierList{DeviceIdentifiers: []string{"mac:a", "mac:b"}},
		},
	}

	assert.Equal(t, []string{"mac:a", "mac:b"}, selectedDeviceIdentifiers(selector))
}

func TestSelectedDeviceIdentifiers_NonIncludeDevices(t *testing.T) {
	selector := &minercommandv1.DeviceSelector{
		SelectionType: &minercommandv1.DeviceSelector_AllDevices{AllDevices: &minercommandv1.DeviceFilter{}},
	}

	assert.Nil(t, selectedDeviceIdentifiers(selector))
}

func TestRemainingSelectedDeviceIdentifiers(t *testing.T) {
	selector := includeDevicesSelector([]string{"cloud", "node", "other-node"})
	routed := map[string]struct{}{
		"node":       {},
		"other-node": {},
	}

	assert.Equal(t, []string{"cloud"}, remainingSelectedDeviceIdentifiers(selector, routed))
}

func TestPendingSortedIdentifiers(t *testing.T) {
	sortedSelected := []string{"alpha", "bravo", "charlie"}
	pending := map[string]struct{}{
		"alpha":   {},
		"charlie": {},
	}

	assert.Equal(t, []string{"alpha", "charlie"}, pendingSortedIdentifiers(sortedSelected, pending))

	delete(pending, "alpha")
	assert.Equal(t, []string{"charlie"}, pendingSortedIdentifiers(sortedSelected, pending))

	delete(pending, "charlie")
	assert.Nil(t, pendingSortedIdentifiers(sortedSelected, pending))
}

func TestAllDevicesFilter(t *testing.T) {
	filter := &minercommandv1.DeviceFilter{
		PairingStatus: []fleetmanagementv1.PairingStatus{fleetmanagementv1.PairingStatus_PAIRING_STATUS_AUTHENTICATION_NEEDED},
	}
	selector := &minercommandv1.DeviceSelector{
		SelectionType: &minercommandv1.DeviceSelector_AllDevices{AllDevices: filter},
	}

	assert.Same(t, filter, allDevicesFilter(selector))
	assert.Nil(t, allDevicesFilter(&minercommandv1.DeviceSelector{
		SelectionType: &minercommandv1.DeviceSelector_IncludeDevices{IncludeDevices: &commonv1.DeviceIdentifierList{}},
	}))
	assert.NotNil(t, allDevicesFilter(&minercommandv1.DeviceSelector{
		SelectionType: &minercommandv1.DeviceSelector_AllDevices{AllDevices: &minercommandv1.DeviceFilter{}},
	}))
	assert.Nil(t, allDevicesFilter(includeDevicesSelector([]string{"mac:a"})))
}

func TestMergeAllDevicesPairFailuresSuppressesCloudFailuresForRemoteSuccess(t *testing.T) {
	route := fleetNodePairRoute{
		routedAllDevices: map[string]struct{}{
			"remote-ok":     {},
			"remote-failed": {},
		},
	}

	got := mergeAllDevicesPairFailures(
		[]string{"remote-failed"},
		[]string{"cloud-failed", "remote-ok", "remote-failed"},
		route,
	)

	assert.Equal(t, []string{"cloud-failed", "remote-failed"}, got)
}

func TestMergeAllDevicesPairFailuresKeepsCloudFailuresForCloudOnlyDevices(t *testing.T) {
	route := fleetNodePairRoute{routedAllDevices: map[string]struct{}{}}

	got := mergeAllDevicesPairFailures(nil, []string{"cloud-failed"}, route)

	assert.Equal(t, []string{"cloud-failed"}, got)
}

func TestRoutedTargetsFailed(t *testing.T) {
	routed := map[string]struct{}{"remote-failed": {}}

	assert.True(t, routedTargetsFailed(
		&pb.PairResponse{FailedDeviceIds: []string{"remote-failed"}},
		fleetNodePairRoute{},
		routed,
	))

	assert.False(t, routedTargetsFailed(
		&pb.PairResponse{FailedDeviceIds: []string{"remote-failed"}},
		fleetNodePairRoute{remoteSucceeded: true},
		routed,
	))

	assert.False(t, routedTargetsFailed(
		&pb.PairResponse{FailedDeviceIds: []string{"remote-failed"}},
		fleetNodePairRoute{remoteErr: errors.New("dispatch failed")},
		routed,
	))

	assert.False(t, routedTargetsFailed(
		&pb.PairResponse{},
		fleetNodePairRoute{},
		routed,
	))
}

func TestHandleAllDevicesCloudPairErrorRemoteOnlyFailures(t *testing.T) {
	resp, err := handleAllDevicesCloudPairError(
		&pb.PairResponse{FailedDeviceIds: []string{"remote-failed"}},
		fleetNodePairRoute{routedAllDevices: map[string]struct{}{"remote-failed": {}}},
		fleeterror.NewInvalidArgumentError("no devices match the selector"),
	)

	assert.Nil(t, resp)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "Failed to pair any devices")
}

func TestHandleAllDevicesCloudPairErrorReturnsPartialRemoteSuccess(t *testing.T) {
	resp, err := handleAllDevicesCloudPairError(
		&pb.PairResponse{FailedDeviceIds: []string{"remote-failed"}},
		fleetNodePairRoute{
			routedAllDevices: map[string]struct{}{
				"remote-ok":     {},
				"remote-failed": {},
			},
			remoteSucceeded: true,
		},
		fleeterror.NewInvalidArgumentError("no devices match the selector"),
	)

	assert.NoError(t, err)
	assert.Equal(t, []string{"remote-failed"}, resp.Msg.GetFailedDeviceIds())
}

func TestHandleAllDevicesCloudPairErrorReturnsCloudFailureAfterRemoteSuccess(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	const password = "test-cloud-pairing-password"
	cloudErr := fleeterror.NewInternalErrorf("cloud pairing failed: %s", password)
	resp, err := handleAllDevicesCloudPairError(
		&pb.PairResponse{FailedDeviceIds: []string{"remote-failed"}},
		fleetNodePairRoute{
			routedAllDevices: map[string]struct{}{
				"remote-ok":     {},
				"remote-failed": {},
			},
			remoteSucceeded: true,
		},
		cloudErr,
	)

	assert.Nil(t, resp)
	assert.Equal(t, cloudErr, err)
	assert.Contains(t, logs.String(), "error_code=internal")
	assert.NotContains(t, logs.String(), password)
}

func TestHandleExplicitCloudPairErrorReturnsCloudFailureAfterRemoteSuccess(t *testing.T) {
	cloudErr := fleeterror.NewInternalError("telemetry scheduler failed")

	resp, err := handleExplicitCloudPairError(
		fleetNodePairRoute{remoteSucceeded: true},
		cloudErr,
	)

	assert.Nil(t, resp)
	assert.ErrorIs(t, err, cloudErr)
}

func TestHandleExplicitCloudPairErrorReturnsRemoteFailureWhenRemoteNeverSucceeded(t *testing.T) {
	remoteErr := errors.New("fleet node dispatch failed")
	cloudErr := fleeterror.NewInternalError("cloud failed")

	resp, err := handleExplicitCloudPairError(
		fleetNodePairRoute{remoteErr: remoteErr},
		cloudErr,
	)

	assert.Nil(t, resp)
	assert.ErrorIs(t, err, remoteErr)
}

func TestIsNoCloudPairTargetsError(t *testing.T) {
	assert.True(t, isNoCloudPairTargetsError(fleeterror.NewInvalidArgumentError("no devices match the selector")))
	assert.False(t, isNoCloudPairTargetsError(fleeterror.NewInvalidArgumentError("include_devices selector requires at least one device identifier")))
	assert.False(t, isNoCloudPairTargetsError(connect.NewError(connect.CodeInvalidArgument, errors.New("no devices match the selector"))))
}

// Use the real command/ACK path while fixing node eligibility for the RPC test.
type credentialAckDiscoveryRunner struct {
	*fleetnodediscovery.Service
}

func (credentialAckDiscoveryRunner) DiscoveryNodeIDs(context.Context, int64) ([]int64, error) {
	return []int64{7}, nil
}
