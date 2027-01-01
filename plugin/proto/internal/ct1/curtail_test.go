package ct1

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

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
	mdk.UnimplementedHashboardServiceServer
	stopped       bool
	statusErr     error
	peerBoardMAC  string // the only board that mines, if set
	isolated      []*mdk.IsolatedBoard
	isolationErr  error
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
	f.stopped = false
	return &mdk.StartMiningResponse{}, nil
}
func (f *curtailFixture) StopMining(context.Context, *mdk.StopMiningRequest) (*mdk.StopMiningResponse, error) {
	f.writes = append(f.writes, "stop")
	f.stopped = true
	return &mdk.StopMiningResponse{}, nil
}
func (f *curtailFixture) GetMiningStatus(context.Context, *mdk.GetMiningStatusRequest) (*mdk.GetMiningStatusResponse, error) {
	if f.stopped {
		return &mdk.GetMiningStatusResponse{}, f.statusErr
	}
	return &mdk.GetMiningStatusResponse{Mining: true, BoardsByState: map[string]int32{"MINING_STATE_MINING": 1}}, f.statusErr
}
func (f *curtailFixture) GetContainerMap(context.Context, *mdk.GetContainerMapRequest) (*mdk.GetContainerMapResponse, error) {
	board := &mdk.Hashboard{MiningState: mdk.MiningState_MINING_STATE_MINING, Source: mdk.HashboardSource_HASHBOARD_SOURCE_LOCAL}
	if f.peerBoardMAC != "" {
		board.MacAddress, board.Source = f.peerBoardMAC, mdk.HashboardSource_HASHBOARD_SOURCE_REMOTE
	}
	if f.stopped {
		board.MiningState = mdk.MiningState_MINING_STATE_IDLE
	}
	return &mdk.GetContainerMapResponse{ContainerMap: &mdk.ContainerMap{Tanks: []*mdk.Tank{{Id: 1, Modules: []*mdk.Module{{Id: 1, Slots: []*mdk.Slot{{Occupied: true, Hashboard: board}}}}}}}}, nil
}
func (f *curtailFixture) ListIsolation(context.Context, *mdk.ListIsolationRequest) (*mdk.ListIsolationResponse, error) {
	return &mdk.ListIsolationResponse{Boards: f.isolated}, f.isolationErr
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
	mdk.RegisterHashboardServiceServer(server, f)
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

func TestSleepStopsTheWholeContainer(t *testing.T) {
	for name, tc := range map[string]struct {
		groups  bool
		version string
		writes  []string
		refusal string
	}{
		"groups disabled":     {writes: []string{"stop", "stop"}},
		"groups enabled":      {groups: true, writes: []string{"suspend"}},
		"an older controller": {groups: true, version: "0.2.35", refusal: "update it to 0.2.36 or later"},
	} {
		t.Run(name, func(t *testing.T) {
			d, f := newCurtailFixture(t, &mdk.MiningGroupCapability{Enabled: tc.groups, StateRevision: 7})
			f.version = tc.version
			for range 2 {
				_, err := d.ContainerMining(t.Context(), sdk.ContainerMiningRequest{Action: sdk.ContainerMiningSleep})
				if tc.refusal == "" {
					require.NoError(t, err, "a container that still sleeps is not an error")
					continue
				}
				require.ErrorContains(t, err, tc.refusal)
				require.Equal(t, codes.FailedPrecondition, status.Code(err), "the command queue must not repeat the command")
				require.Equal(t, sdk.WriteNotDispatched, sdk.WriteEvidence(err).GetReason())
			}
			require.Equal(t, tc.writes, f.writes)
		})
	}
	t.Run("another writer changed the state", func(t *testing.T) {
		d, f := newCurtailFixture(t, &mdk.MiningGroupCapability{Enabled: true, StateRevision: 7})
		f.suspendErr = status.Error(codes.Aborted, "mining group state changed")
		_, err := d.ContainerMining(t.Context(), sdk.ContainerMiningRequest{Action: sdk.ContainerMiningSleep})
		require.Equal(t, sdk.WriteNotDispatched, sdk.WriteEvidence(err).GetReason())
		require.NotEqual(t, codes.FailedPrecondition, status.Code(err), "the command queue must repeat the command")
	})
}

// StopMining reaches only the default group here, so client boards would run.
func TestCurtailSuspendsEveryMiningGroupOnce(t *testing.T) {
	d, f := newCurtailFixture(t, &mdk.MiningGroupCapability{Enabled: true, StateRevision: 7})
	require.NoError(t, d.Curtail(t.Context(), fullCurtailment))
	for range 2 {
		requireAlreadyStopped(t, d.Curtail(t.Context(), fullCurtailment))
	}
	for range 3 {
		require.NoError(t, d.Uncurtail(t.Context(), sdk.UncurtailRequest{}))
	}
	require.Equal(t, []string{"suspend", "resume"}, f.writes, "a repeated command must not advance the controller's revision")
	require.Equal(t, []int64{7, 8}, f.revisions)
	require.Len(t, f.keys, 2, "each change needs its own idempotency key")
}

// Fleet reads this answer as evidence that the command did not stop the container.
func requireAlreadyStopped(t *testing.T, err error) {
	t.Helper()
	require.ErrorContains(t, err, "already stopped")
	require.Equal(t, sdk.WriteNotDispatched, sdk.WriteEvidence(err).GetReason())
	require.Equal(t, codes.FailedPrecondition, status.Code(err), "the command queue must not repeat the command")
}

// Fleet can select a container that an operator stopped a moment ago. If the driver
// hid that, the end of the event would start the container.
func TestCurtailRefusesAContainerThatIsAlreadyStopped(t *testing.T) {
	const peer = "02:c1:00:00:00:02"
	unavailable := status.Error(codes.Unavailable, "peer read failed")
	for name, tc := range map[string]struct {
		setUp func(*curtailFixture)
		want  string
	}{
		"no board mines":                     {func(f *curtailFixture) { f.stopped = true }, "already stopped"},
		"only an isolated board mines":       {func(f *curtailFixture) { f.peerBoardMAC, f.isolated = peer, []*mdk.IsolatedBoard{{MacAddress: peer}} }, "already stopped"},
		"the isolation list is unavailable":  {func(f *curtailFixture) { f.peerBoardMAC, f.isolationErr = peer, unavailable }, "read isolation list"},
		"another board mines":                {func(f *curtailFixture) { f.peerBoardMAC = peer }, ""},
		"the list is not necessary to check": {func(f *curtailFixture) { f.isolationErr = unavailable }, ""},
		"the status is unavailable":          {func(f *curtailFixture) { f.stopped, f.statusErr = true, unavailable }, "mining status unavailable"},
		"the map shows that a board mines":   {func(f *curtailFixture) { f.statusErr = unavailable }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			d, f := newCurtailFixture(t, &mdk.MiningGroupCapability{})
			tc.setUp(f)
			err := d.Curtail(t.Context(), fullCurtailment)
			if tc.want == "" {
				require.NoError(t, err)
				require.Equal(t, []string{"stop"}, f.writes)
				return
			}
			require.ErrorContains(t, err, tc.want)
			require.Equal(t, sdk.WriteNotDispatched, sdk.WriteEvidence(err).GetReason())
			require.Empty(t, f.writes)
		})
	}
}

// An older controller can fail to end a suspension, so the plugin must not start
// one. It must still end one.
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
	requireAlreadyStopped(t, d.Curtail(t.Context(), fullCurtailment))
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
// stopped the container must not find it started by the end of an event. In all
// uncertain conditions, the container is active: a wrong stop could hide its load,
// and the stop command checks again. An isolated board needs a fresh hashrate,
// because the server confirms a stop without a hashrate at any power.
func TestAStoppedContainerIsNotActive(t *testing.T) {
	const peerMAC, noReading = "02:c1:00:00:00:02", "null"
	reading := func(age time.Duration) string {
		return fmt.Sprintf(`{"timestamp":%q,"hashrate":200}`, time.Now().Add(-age).UTC().Format(time.RFC3339Nano))
	}
	board := func(state string, isolated bool, health string) string {
		return fmt.Sprintf(`{"serial":"%s-%t","source":"HASHBOARD_SOURCE_LOCAL","miningState":"MINING_STATE_%s","isolated":%t,"health":%s}`, state, isolated, state, isolated, health)
	}
	idle, mines, isolated := board("IDLE", false, noReading), board("MINING", false, reading(0)), board("MINING", true, reading(0))
	// The map does not report isolation for a board of the other controller.
	peer := func(health string) string {
		return fmt.Sprintf(`{"macAddress":%q,"source":"HASHBOARD_SOURCE_REMOTE","miningState":"MINING_STATE_MINING","health":%s}`, peerMAC, health)
	}
	peerIsolated := fmt.Sprintf(`{"boards":[{"macAddress":%q}]}`, peerMAC)
	const stopped, unavailable = `{"mining":false}`, ""
	mining := func(boards int) string {
		return fmt.Sprintf(`{"mining":true,"boardsByState":{"MINING_STATE_MINING":%d}}`, boards)
	}
	for name, tc := range map[string]struct {
		boards            []string
		status, isolation string
		active            bool
	}{
		"no board mines":                              {[]string{idle}, stopped, unavailable, false},
		"no board mines, no status":                   {[]string{idle}, unavailable, unavailable, true},
		"only an isolated board mines":                {[]string{idle, isolated}, mining(1), unavailable, false},
		"only an isolated board mines, no status":     {[]string{idle, isolated}, unavailable, unavailable, true},
		"the isolated board has no reading":           {[]string{idle, board("MINING", true, noReading)}, mining(1), unavailable, true},
		"the isolated board has an old reading":       {[]string{idle, board("MINING", true, reading(healthMaxAge))}, mining(1), unavailable, true},
		"the status does not show the isolated board": {[]string{idle, board("MINING", true, noReading)}, stopped, unavailable, true},
		"another board mines":                         {[]string{mines, isolated}, mining(2), unavailable, true},
		"the map does not show the other board":       {[]string{idle, isolated}, mining(2), unavailable, true},
		"the status does not show the other board":    {[]string{mines}, stopped, unavailable, true},
		"no board state supports it yet":              {[]string{idle}, mining(0), unavailable, true},
		"only an isolated board of a peer mines":      {[]string{idle, peer(reading(0))}, mining(1), peerIsolated, false},
		"the isolated board of a peer has no reading": {[]string{idle, peer(noReading)}, mining(1), peerIsolated, true},
		"a board of a peer mines":                     {[]string{idle, peer(reading(0))}, mining(1), `{"boards":[]}`, true},
		"a board of each controller mines":            {[]string{mines, peer(reading(0))}, mining(2), peerIsolated, true},
		"the isolation list is unavailable":           {[]string{idle, peer(reading(0))}, mining(1), unavailable, true},
	} {
		t.Run(name, func(t *testing.T) {
			var slots []string
			for i, board := range tc.boards {
				slots = append(slots, fmt.Sprintf(`{"occupied":true,"configuredLocation":{"hashboardPosition":%d},"hashboard":%s}`, i+1, board))
			}
			client := fixtureClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				answer := func(body string) {
					if body == unavailable {
						w.WriteHeader(http.StatusServiceUnavailable)
					}
					_, _ = w.Write([]byte(body))
				}
				switch r.URL.Path {
				case "/api/v2/container/map":
					_, _ = fmt.Fprintf(w, `{"containerMap":{"tanks":[{"id":1,"modules":[{"id":1,"slots":[%s]}]}]}}`, strings.Join(slots, ","))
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
