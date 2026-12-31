package ct1

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"

	mdk "github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// curtailFixture is a controller that records each mining write in order.
type curtailFixture struct {
	mdk.UnimplementedSystemServiceServer
	mdk.UnimplementedMiningServiceServer
	mdk.UnimplementedMiningGroupServiceServer
	capability    *mdk.MiningGroupCapability
	capabilityErr error
	suspendErr    error
	groups        []*mdk.MiningGroupRecord
	version       string
	ignoreSuspend bool
	writes        []string
	revisions     []int64
	keys          map[string]bool
}

func (f *curtailFixture) GetSystemInfo(context.Context, *mdk.GetSystemInfoRequest) (*mdk.GetSystemInfoResponse, error) {
	return &mdk.GetSystemInfoResponse{Info: &mdk.SystemInfo{Id: "ct1", Model: "CT1", Version: f.version}}, nil
}
func (f *curtailFixture) StartMining(context.Context, *mdk.StartMiningRequest) (*mdk.StartMiningResponse, error) {
	f.writes = append(f.writes, "start")
	return &mdk.StartMiningResponse{}, nil
}
func (f *curtailFixture) StopMining(context.Context, *mdk.StopMiningRequest) (*mdk.StopMiningResponse, error) {
	f.writes = append(f.writes, "stop")
	return &mdk.StopMiningResponse{}, nil
}
func (f *curtailFixture) GetMiningGroupCapability(context.Context, *mdk.GetMiningGroupCapabilityRequest) (*mdk.GetMiningGroupCapabilityResponse, error) {
	return &mdk.GetMiningGroupCapabilityResponse{Capability: f.capability}, f.capabilityErr
}
func (f *curtailFixture) ListMiningGroups(context.Context, *mdk.ListMiningGroupsRequest) (*mdk.ListMiningGroupsResponse, error) {
	return &mdk.ListMiningGroupsResponse{Groups: f.groups}, nil
}
func (f *curtailFixture) SetContainerMiningSuspended(_ context.Context, r *mdk.SetContainerMiningSuspendedRequest) (*mdk.SetContainerMiningSuspendedResponse, error) {
	if f.suspendErr != nil {
		return nil, f.suspendErr
	}
	name := "resume"
	if r.Suspended {
		name = "suspend"
	}
	f.writes = append(f.writes, name)
	f.revisions = append(f.revisions, r.ExpectedStateRevision)
	f.keys[r.IdempotencyKey] = true
	if !f.ignoreSuspend {
		f.capability.Suspended = r.Suspended
	}
	f.capability.StateRevision++
	return &mdk.SetContainerMiningSuspendedResponse{Capability: f.capability}, nil
}

func newCurtailFixture(t *testing.T, capability *mdk.MiningGroupCapability) (*Device, *curtailFixture) {
	t.Helper()
	f := &curtailFixture{capability: capability, keys: map[string]bool{}, groups: []*mdk.MiningGroupRecord{{Id: "default", DesiredMining: true}}}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := grpc.NewServer()
	mdk.RegisterSystemServiceServer(server, f)
	mdk.RegisterMiningServiceServer(server, f)
	mdk.RegisterMiningGroupServiceServer(server, f)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	host, portText, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	port, err := sdk.ParsePort(portText)
	require.NoError(t, err)
	d, err := NewDevice(t.Context(), "ct1", sdk.DeviceInfo{Host: host, Port: 8080, RPCPort: port, URLScheme: "http", SerialNumber: "ct1"}, sdk.UsernamePassword{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, d.Close(context.Background())) })
	return d, f
}

var fullCurtailment = sdk.CurtailRequest{Level: sdk.CurtailLevelFull}

func TestCurtailUsesContainerStartAndStopWithoutMiningGroups(t *testing.T) {
	for name, capabilityErr := range map[string]error{
		"groups disabled":                  nil,
		"controller without group support": status.Error(codes.Unimplemented, "unknown service"),
	} {
		t.Run(name, func(t *testing.T) {
			d, f := newCurtailFixture(t, &mdk.MiningGroupCapability{StateRevision: 4})
			f.capabilityErr = capabilityErr
			require.NoError(t, d.Curtail(t.Context(), fullCurtailment))
			require.NoError(t, d.Uncurtail(t.Context(), sdk.UncurtailRequest{}))
			require.Equal(t, []string{"stop", "start"}, f.writes)
		})
	}
}

// StopMining reaches only the default group here, so client boards would run.
func TestCurtailSuspendsEveryMiningGroupOnce(t *testing.T) {
	d, f := newCurtailFixture(t, &mdk.MiningGroupCapability{Enabled: true, StateRevision: 7})
	for range 3 {
		require.NoError(t, d.Curtail(t.Context(), fullCurtailment))
	}
	for range 3 {
		require.NoError(t, d.Uncurtail(t.Context(), sdk.UncurtailRequest{}))
	}
	require.Equal(t, []string{"suspend", "resume"}, f.writes, "a repeated command must not advance the controller's revision")
	require.Equal(t, []int64{7, 8}, f.revisions)
	require.Len(t, f.keys, 2, "each change needs its own idempotency key")
}

// An older controller can fail to end a suspension, so the plugin must not start
// one. It must still end one, and it must accept a container that is suspended.
func TestCurtailNeverSuspendsAnOlderController(t *testing.T) {
	d, f := newCurtailFixture(t, &mdk.MiningGroupCapability{Enabled: true, StateRevision: 7})
	f.version = "0.2.35"
	err := d.Curtail(t.Context(), fullCurtailment)
	require.ErrorContains(t, err, "update it to 0.2.36 or later")
	require.Equal(t, sdk.WriteNotDispatched, sdk.WriteEvidence(err).GetReason())
	var refusal sdk.SDKError
	require.ErrorAs(t, err, &refusal)
	require.Equal(t, sdk.ErrCodeCurtailCapabilityNotSupported, refusal.Code, "the command queue must not repeat a final refusal")
	require.Empty(t, f.writes)

	f.capability.Suspended = true
	require.NoError(t, d.Curtail(t.Context(), fullCurtailment))
	require.NoError(t, d.Uncurtail(t.Context(), sdk.UncurtailRequest{}))
	require.Equal(t, []string{"resume"}, f.writes)

	f.capability.Enabled = false
	require.NoError(t, d.Curtail(t.Context(), fullCurtailment))
	require.Equal(t, []string{"resume", "stop"}, f.writes, "stop and start work on every version")
}

// The controllers of a pair share a suspension. If the primary fails during the
// event, the other one must start the container.
func TestCurtailChecksBothControllersOfAPair(t *testing.T) {
	for name, tc := range map[string]struct {
		standby string
		offline bool
		refused bool
	}{
		"both are current":          {standby: "0.2.36"},
		"the standby is older":      {standby: "0.2.35", refused: true},
		"the standby does not work": {standby: "0.2.35", offline: true},
	} {
		t.Run(name, func(t *testing.T) {
			groups := &curtailFixture{capability: &mdk.MiningGroupCapability{Enabled: true, StateRevision: 7}, keys: map[string]bool{}}
			a, b := startHAGroupServer(t, "a", "b", groups), startHAGroupServer(t, "b", "a", groups)
			a.primary.Store(true)
			a.version, b.version = "0.2.36", tc.standby
			d, err := NewDevice(t.Context(), "container", haInfo(a, b), sdk.UsernamePassword{})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, d.Close(context.Background())) })
			if tc.offline {
				b.server.Stop()
			}
			err = d.Curtail(t.Context(), fullCurtailment)
			if tc.refused {
				require.ErrorContains(t, err, "controller software 0.2.35")
				require.Empty(t, groups.writes)
				return
			}
			require.NoError(t, err)
			require.Equal(t, []string{"suspend"}, groups.writes)
		})
	}
}

// Someone enables mining groups on the controller after Fleet stopped the
// container. No suspension exists, and the default group does not mine.
func TestRestoreReportsThatNoMiningGroupStarts(t *testing.T) {
	d, f := newCurtailFixture(t, &mdk.MiningGroupCapability{StateRevision: 7})
	require.NoError(t, d.Curtail(t.Context(), fullCurtailment))
	f.capability.Enabled = true
	f.groups[0].DesiredMining = false
	err := d.Uncurtail(t.Context(), sdk.UncurtailRequest{})
	require.ErrorContains(t, err, "wake the default mining group")
	require.Equal(t, sdk.WriteNotDispatched, sdk.WriteEvidence(err).GetReason())

	f.groups[0].DesiredMining = true
	require.NoError(t, d.Uncurtail(t.Context(), sdk.UncurtailRequest{}))
	require.Equal(t, []string{"stop"}, f.writes, "Fleet must not start a group that an operator can have paused")
}

// Resume must not start a group, or a whole container, that was stopped on
// purpose. Uncurtail does start a container without mining groups.
func TestResumeEndsOnlyASuspension(t *testing.T) {
	resume := sdk.ContainerMiningRequest{Action: sdk.ContainerMiningResume}
	t.Run("suspended", func(t *testing.T) {
		d, f := newCurtailFixture(t, &mdk.MiningGroupCapability{Enabled: true, Suspended: true, StateRevision: 7})
		for range 2 {
			_, err := d.ContainerMining(t.Context(), resume)
			require.NoError(t, err)
		}
		require.Equal(t, []string{"resume"}, f.writes)
	})
	t.Run("groups disabled", func(t *testing.T) {
		d, f := newCurtailFixture(t, &mdk.MiningGroupCapability{})
		_, err := d.ContainerMining(t.Context(), resume)
		require.Error(t, err)
		require.Equal(t, sdk.WriteNotDispatched, sdk.WriteEvidence(err).GetReason())
		require.Empty(t, f.writes)
	})
}

// The controller counts a board under individual test as mining. An operator who
// stopped the container must not find it started by the end of an event. A read
// that fails must not have that result either.
func TestAStoppedContainerIsNotActive(t *testing.T) {
	const peerMAC = "02:c1:00:00:00:02"
	board := func(state string, isolated bool) string {
		return fmt.Sprintf(`{"occupied":true,"hashboard":{"serial":"%s-%t","source":"HASHBOARD_SOURCE_LOCAL","miningState":"MINING_STATE_%s","isolated":%t}}`, state, isolated, state, isolated)
	}
	// The map does not report isolation for a board of the other controller.
	peerBoard := fmt.Sprintf(`{"occupied":true,"hashboard":{"macAddress":%q,"source":"HASHBOARD_SOURCE_REMOTE","miningState":"MINING_STATE_MINING"}}`, peerMAC)
	peerIsolated := fmt.Sprintf(`{"boards":[{"macAddress":%q}]}`, peerMAC)
	const mining, unavailable = `{"mining":true}`, ""
	for name, tc := range map[string]struct {
		slots             []string
		status, isolation string
		active            bool
	}{
		"only an isolated board mines":           {[]string{board("IDLE", false), board("MINING", true)}, mining, unavailable, false},
		"another board mines":                    {[]string{board("MINING", false), board("MINING", true)}, mining, unavailable, true},
		"no board state supports it yet":         {[]string{board("IDLE", false)}, mining, unavailable, true},
		"only an isolated board of a peer mines": {[]string{board("IDLE", false), peerBoard}, mining, peerIsolated, false},
		"a board of a peer mines":                {[]string{board("IDLE", false), peerBoard}, mining, `{"boards":[]}`, true},
		"a board of each controller mines":       {[]string{board("MINING", false), peerBoard}, mining, peerIsolated, true},
		"the isolation list is unavailable":      {[]string{board("IDLE", false), peerBoard}, mining, unavailable, false},
		"no status, and no board mines":          {[]string{board("IDLE", false)}, unavailable, unavailable, false},
		"no status, and an isolated board mines": {[]string{board("IDLE", false), board("MINING", true)}, unavailable, unavailable, false},
		"no status, and another board mines":     {[]string{board("MINING", false)}, unavailable, unavailable, true},
	} {
		t.Run(name, func(t *testing.T) {
			client := fixtureClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				answer := func(body string) {
					if body == unavailable {
						w.WriteHeader(http.StatusServiceUnavailable)
					}
					_, _ = w.Write([]byte(body))
				}
				switch r.URL.Path {
				case "/api/v2/container/map":
					_, _ = fmt.Fprintf(w, `{"containerMap":{"tanks":[{"id":1,"modules":[{"id":1,"slots":[%s]}]}]}}`, strings.Join(tc.slots, ","))
				case "/api/v2/mining/status":
					answer(tc.status)
				case "/api/v2/mining/isolation":
					answer(tc.isolation)
				default:
					http.NotFound(w, r)
				}
			}))
			got, err := client.Collect(t.Context(), "controller")
			require.NoError(t, err)
			require.Equal(t, tc.active, got.Health != sdk.HealthHealthyInactive, "got %v", got.Health)
		})
	}
}

func TestCurtailFailsClosedWhenModeOrResultIsUncertain(t *testing.T) {
	enabled := func() *mdk.MiningGroupCapability {
		return &mdk.MiningGroupCapability{Enabled: true, StateRevision: 7}
	}
	t.Run("mode cannot be read", func(t *testing.T) {
		d, f := newCurtailFixture(t, enabled())
		f.capabilityErr = status.Error(codes.Unavailable, "restarting")
		err := d.Curtail(t.Context(), fullCurtailment)
		require.Error(t, err)
		require.Equal(t, sdk.WriteNotDispatched, sdk.WriteEvidence(err).GetReason())
		require.Empty(t, f.writes, "a stop would leave client groups running")
	})
	t.Run("mode is missing", func(t *testing.T) {
		d, f := newCurtailFixture(t, nil)
		require.Error(t, d.Curtail(t.Context(), fullCurtailment))
		require.Empty(t, f.writes)
	})
	t.Run("another writer changed the state", func(t *testing.T) {
		d, f := newCurtailFixture(t, enabled())
		f.suspendErr = status.Error(codes.Aborted, "mining group state changed")
		require.Error(t, d.Curtail(t.Context(), fullCurtailment))
		require.Empty(t, f.writes)
	})
	t.Run("controller does not confirm", func(t *testing.T) {
		d, f := newCurtailFixture(t, enabled())
		f.ignoreSuspend = true
		require.ErrorContains(t, d.Curtail(t.Context(), fullCurtailment), "did not confirm")
	})
	t.Run("efficiency level", func(t *testing.T) {
		d, f := newCurtailFixture(t, enabled())
		err := d.Curtail(t.Context(), sdk.CurtailRequest{Level: sdk.CurtailLevelEfficiency})
		require.Error(t, err)
		require.Equal(t, sdk.WriteNotDispatched, sdk.WriteEvidence(err).GetReason())
		require.Empty(t, f.writes)
	})
}
