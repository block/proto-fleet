package reconciler

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/authn"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	mdk "github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/domain/command"
	"github.com/block/proto-fleet/server/internal/domain/curtailment"
	"github.com/block/proto-fleet/server/internal/domain/curtailment/models"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	minerservice "github.com/block/proto-fleet/server/internal/domain/miner"
	"github.com/block/proto-fleet/server/internal/domain/miner/interfaces"
	minermodels "github.com/block/proto-fleet/server/internal/domain/miner/models"
	"github.com/block/proto-fleet/server/internal/domain/plugins"
	"github.com/block/proto-fleet/server/internal/domain/plugins/mappers"
	"github.com/block/proto-fleet/server/internal/domain/session"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	"github.com/block/proto-fleet/server/internal/domain/telemetry"
	modelsV2 "github.com/block/proto-fleet/server/internal/domain/telemetry/models/v2"
	"github.com/block/proto-fleet/server/internal/infrastructure/encrypt"
	"github.com/block/proto-fleet/server/internal/infrastructure/files"
	"github.com/block/proto-fleet/server/internal/infrastructure/queue"
	"github.com/block/proto-fleet/server/internal/infrastructure/timescaledb"
	"github.com/block/proto-fleet/server/internal/testutil"
	"github.com/block/proto-fleet/server/internal/testutil/ct1sim"
	"github.com/block/proto-fleet/server/internal/testutil/dbtest"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

const (
	simulatedContainer = "ct1-curtail"
	stubbedRig         = "rig"
	// Fleet stored this version at pairing. The controller is newer now.
	pairedVersion = "0.2.35"
)

// stubMiner is a conventional miner at the site of the container.
type stubMiner struct {
	interfaces.Miner
	orgID, siteID int64
	curtailed     atomic.Bool
	refusal       error
}

func (m *stubMiner) GetOrgID() int64                   { return m.orgID }
func (m *stubMiner) GetSiteID() int64                  { return m.siteID }
func (*stubMiner) GetID() minermodels.DeviceIdentifier { return stubbedRig }
func (m *stubMiner) Curtail(context.Context, sdk.CurtailRequest) error {
	if m.refusal == nil {
		m.curtailed.Store(true)
	}
	return m.refusal
}
func (m *stubMiner) Uncurtail(context.Context, sdk.UncurtailRequest) error {
	m.curtailed.Store(false)
	return nil
}

// simulatedMiners resolves the container as production does. Thus each command passes
// the write admission, which accepts only the kind of command that the queue holds.
type simulatedMiners struct {
	*minerservice.Service
	rigID int64
	rig   *stubMiner
}

func (m simulatedMiners) GetMinerForCommand(ctx context.Context, id int64) (interfaces.Miner, error) {
	if id == m.rigID {
		return m.rig, nil
	}
	return m.Service.GetMinerForCommand(ctx, id)
}

// containerCurtailment joins the CT1 simulator and the Proto plugin to Fleet's
// real database, command queue, curtailment service and reconciler.
type containerCurtailment struct {
	t                               *testing.T
	conn                            *sql.DB
	orgID, siteID, userID, deviceID int64
	rigID                           int64
	rig                             *stubMiner
	device                          sdk.Device
	controller                      *grpc.ClientConn
	telemetry                       *timescaledb.TimescaleTelemetryStore
	store                           *sqlstores.SQLCurtailmentStore
	service                         *curtailment.Service
	commands                        *command.Service
	reconciler                      *Reconciler
	now                             time.Time
	// Fleet stores the status and the mining-group mode apart from the metrics,
	// so each can be missing or old.
	skipStatus, skipMode bool
}

func newContainerCurtailment(t *testing.T, env ...string) *containerCurtailment {
	t.Helper()
	info, manager := startCurtailmentSimulator(t, env...)
	conn := dbtest.GetTestDB(t)
	q := sqlc.New(conn)
	f := &containerCurtailment{t: t, conn: conn, now: time.Now()}
	var err error
	f.controller, err = grpc.NewClient(net.JoinHostPort(info.Host, strconv.Itoa(int(info.RPCPort))), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.controller.Close() })
	f.orgID, err = q.CreateOrganization(t.Context(), sqlc.CreateOrganizationParams{OrgID: "ct1", Name: "CT1"})
	require.NoError(t, err)
	f.userID, err = q.CreateUser(t.Context(), sqlc.CreateUserParams{UserID: "ct1", Username: "ct1", PasswordHash: "unused", CreatedAt: time.Now()})
	require.NoError(t, err)
	site, err := q.CreateSite(t.Context(), sqlc.CreateSiteParams{OrgID: f.orgID, Name: "Site A", Slug: "site-a"})
	require.NoError(t, err)
	f.siteID = site.ID
	pair := func(identifier, model string, class int32, address, mac string) int64 {
		discovered, err := q.UpsertDiscoveredDevice(t.Context(), sqlc.UpsertDiscoveredDeviceParams{
			OrgID: f.orgID, DeviceIdentifier: identifier, DriverName: "proto", DeviceClass: class, IpAddress: address, Port: "8080", UrlScheme: "http", IsActive: true,
			Model: sql.NullString{String: model, Valid: true}, Manufacturer: sql.NullString{String: "Proto", Valid: true}, FirmwareVersion: sql.NullString{String: pairedVersion, Valid: true},
		})
		require.NoError(t, err)
		id, err := q.InsertDevice(t.Context(), sqlc.InsertDeviceParams{OrgID: f.orgID, DiscoveredDeviceID: discovered, DeviceIdentifier: identifier, MacAddress: mac})
		require.NoError(t, err)
		_, err = q.UpsertDevicePairing(t.Context(), sqlc.UpsertDevicePairingParams{DeviceID: id, PairingStatus: sqlc.PairingStatusEnumPAIRED})
		require.NoError(t, err)
		_, err = conn.ExecContext(t.Context(), `UPDATE device SET site_id=$1 WHERE id=$2`, f.siteID, id)
		require.NoError(t, err)
		return id
	}
	f.deviceID = pair(simulatedContainer, "CT1", 2, "192.0.2.10", "00:11:22:33:44:55")
	_, err = conn.ExecContext(t.Context(), `UPDATE discovered_device SET ip_address=$2, port=$3, rpc_port=$4 WHERE device_identifier=$1`, simulatedContainer, info.Host, strconv.Itoa(int(info.Port)), info.RPCPort)
	require.NoError(t, err)
	f.rigID = pair(stubbedRig, "Rig", 1, "192.0.2.11", "00:11:22:33:44:56")
	f.rig = &stubMiner{orgID: f.orgID, siteID: f.siteID}

	plugin, ok := manager.GetPluginByDriverName("proto")
	require.True(t, ok)
	// The plugin keeps one handle for each ID, and the commands use the one of the container.
	handle, err := plugin.Driver.NewDevice(t.Context(), "observer", info, sdk.SecretBundle{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = handle.Device.Close(context.Background()) })
	f.device = handle.Device
	pluginService := plugins.NewService(manager)
	testConfig, err := testutil.GetTestConfig()
	require.NoError(t, err)
	encryption, err := encrypt.NewService(&encrypt.Config{ServiceMasterKey: testConfig.ServiceMasterKey})
	require.NoError(t, err)
	fileStore, err := files.NewService(files.Config{})
	require.NoError(t, err)
	containers := minerservice.NewMinerService(conn, sqlstores.NewSQLUserStore(conn), encryption, fileStore, manager)

	f.telemetry, err = timescaledb.NewTelemetryStore(conn, timescaledb.DefaultConfig())
	require.NoError(t, err)
	messages := queue.NewDatabaseMessageQueue(&queue.Config{DequeLimit: 10, MaxFailureRetries: 3}, conn)
	config := &command.Config{MaxWorkers: 2, MasterPollingInterval: 20 * time.Millisecond, WorkerExecutionTimeout: 30 * time.Second, BatchStatusUpdatePollingInterval: 50 * time.Millisecond, DequeueRetries: 3}
	execution := command.NewExecutionService(config, conn, messages, nil, simulatedMiners{Service: containers, rigID: f.rigID, rig: f.rig}, nil, nil, nil)
	require.NoError(t, execution.Start(t.Context()))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = execution.Stop(ctx)
	})
	f.commands = command.NewService(config, conn, execution, messages, command.NewStatusService(conn, messages), nil, nil, nil, nil, nil, nil, pluginService, nil)
	f.store = sqlstores.NewSQLCurtailmentStore(conn)
	f.commands.RegisterFilter(command.NewCurtailmentActiveFilter(f.store))
	f.commands.RegisterFilter(command.NewContainerCurtailFilter(conn, nil))
	f.service = curtailment.NewService(f.store)
	f.reconciler = New(Config{}, f.store, f.commands, WithDispatchPermissionResolver(allowDispatchForTest()))
	f.reconciler.now = func() time.Time { return f.now }
	return f
}

func startCurtailmentSimulator(t *testing.T, env ...string) (sdk.DeviceInfo, *plugins.Manager) {
	t.Helper()
	simulator, pluginDir := ct1sim.Build(t)
	process := exec.CommandContext(t.Context(), simulator)
	process.Env = append(os.Environ(), "HTTP_PORT=0", "GRPC_PORT=0", "LISTEN_ADDRESS=127.0.0.1", "SERVER_ID="+simulatedContainer, "CT1_DEMO_MODULE_STATES=false")
	process.Env = append(process.Env, env...)
	stderr, err := process.StderrPipe()
	require.NoError(t, err)
	require.NoError(t, process.Start())
	t.Cleanup(func() { _ = process.Process.Kill(); _ = process.Wait() })
	ports := make(chan [2]string, 2)
	go func() {
		for scanner := bufio.NewScanner(stderr); scanner.Scan(); {
			for _, kind := range []string{"HTTP", "gRPC"} {
				if _, address, ok := strings.Cut(scanner.Text(), kind+" server listening on "); ok {
					if _, port, err := net.SplitHostPort(address); err == nil {
						ports <- [2]string{kind, port}
					}
				}
			}
		}
	}()
	listening := map[string]int32{}
	for len(listening) < 2 {
		select {
		case port := <-ports:
			number, err := strconv.ParseInt(port[1], 10, 32)
			require.NoError(t, err)
			listening[port[0]] = int32(number)
		case <-time.After(15 * time.Second):
			t.Fatal("the simulator did not start both listeners")
		}
	}
	manager := plugins.NewManager(&plugins.Config{Enabled: true, PluginsDir: pluginDir, MaxStartupTimeSeconds: 10, ShutdownGracePeriodSeconds: 5, LogLevel: "error"})
	t.Cleanup(func() { require.NoError(t, manager.Shutdown(context.Background())) })
	require.NoError(t, manager.LoadPlugins(t.Context()))
	return sdk.DeviceInfo{DeviceClass: sdk.DeviceClassContainer, Host: "127.0.0.1", Port: listening["HTTP"], URLScheme: "http", RPCPort: listening["gRPC"], SerialNumber: simulatedContainer, Manufacturer: "Proto", Model: "CT1", FirmwareVersion: pairedVersion}, manager
}

// poll stores one observation, as the telemetry service and the mining-group
// worker do, and returns the facility power of the container in kW.
func (f *containerCurtailment) poll() float64 {
	f.t.Helper()
	observed, err := f.device.Status(f.t.Context())
	require.NoError(f.t, err)
	metrics := mappers.SDKDeviceMetricsToV2(observed)
	metrics.DeviceIdentifier = simulatedContainer
	require.NoError(f.t, f.telemetry.StoreDeviceMetrics(f.t.Context(), metrics))
	_, err = f.conn.ExecContext(f.t.Context(), `UPDATE discovered_device SET firmware_version=$2 WHERE device_identifier=$1 AND $2<>''`, simulatedContainer, metrics.FirmwareVersion)
	require.NoError(f.t, err)
	if !f.skipStatus {
		f.setStopped(f.deviceID, observed.Health == sdk.HealthHealthyInactive)
	}
	power, hashRate := 3500.0, 200e12
	if f.rig.curtailed.Load() {
		power, hashRate = 60, 0
	}
	_, err = f.conn.ExecContext(f.t.Context(), `INSERT INTO device_metrics(time,device_identifier,power_w,hash_rate_hs) VALUES(clock_timestamp(),$1,$2,$3)`, stubbedRig, power, hashRate)
	require.NoError(f.t, err)
	f.setStopped(f.rigID, f.rig.curtailed.Load())
	if !f.skipMode {
		mode, err := json.Marshal(f.groups(sdk.MiningGroupRequest{Action: "observe"}))
		require.NoError(f.t, err)
		_, err = f.conn.ExecContext(f.t.Context(), `INSERT INTO container_mining_group_state(device_id,organization_id,observed) VALUES($1,$2,$3) ON CONFLICT(device_id) DO UPDATE SET observed=EXCLUDED.observed`, f.deviceID, f.orgID, mode)
		require.NoError(f.t, err)
	}
	require.NotNil(f.t, observed.PowerW)
	return observed.PowerW.Value / 1000
}

func (f *containerCurtailment) setStopped(id int64, stopped bool) {
	f.t.Helper()
	status := sqlc.DeviceStatusEnumACTIVE
	if stopped {
		status = sqlc.DeviceStatusEnumINACTIVE
	}
	_, err := f.conn.ExecContext(f.t.Context(), `INSERT INTO device_status(device_id,status,status_timestamp) VALUES($1,$2,now()) ON CONFLICT(device_id) DO UPDATE SET status=EXCLUDED.status`, id, status)
	require.NoError(f.t, err)
}

func (f *containerCurtailment) start() *models.Event {
	return f.startFor(curtailment.Scope{Type: models.ScopeTypeSite, SiteID: f.siteID})
}

// startDeviceList starts an event that locks only its targets, not the site.
func (f *containerCurtailment) startDeviceList() *models.Event {
	return f.startFor(curtailment.Scope{Type: models.ScopeTypeDeviceList, DeviceIdentifiers: []string{simulatedContainer, stubbedRig}})
}

func (f *containerCurtailment) startFor(scope curtailment.Scope) *models.Event {
	f.t.Helper()
	scope.SchemaVersion = curtailment.ScopeSchemaVersionCurrent
	plan, err := f.service.Start(f.t.Context(), curtailment.StartRequest{
		PreviewRequest: curtailment.PreviewRequest{OrgID: f.orgID, Mode: models.ModeFullFleet, Level: models.LevelFull, Priority: models.PriorityNormal,
			Scope: scope},
		Reason: "test", AllowUnbounded: true, SourceActorType: models.SourceActorUser, CreatedByUserID: f.userID,
	})
	require.NoError(f.t, err)
	event, err := f.store.GetEventByUUID(f.t.Context(), f.orgID, *plan.EventUUID)
	require.NoError(f.t, err)
	return event
}

// tick runs reconciler passes until done, with telemetry after each pass.
func (f *containerCurtailment) tick(event *models.Event, passes int, done func(*models.Event, []*models.Target) bool) {
	f.t.Helper()
	for range passes {
		f.reconciler.runTick(f.t.Context())
		f.settle()
		f.now = f.now.Add(30 * time.Second)
		latest, err := f.store.GetEventByUUID(f.t.Context(), f.orgID, event.EventUUID)
		require.NoError(f.t, err)
		targets, err := f.store.ListTargetsByEvent(f.t.Context(), f.orgID, event.EventUUID)
		require.NoError(f.t, err)
		if done(latest, targets) {
			return
		}
	}
	f.t.Fatalf("event did not settle in %d passes", passes)
}

func (f *containerCurtailment) settle() {
	f.t.Helper()
	require.Eventually(f.t, func() bool {
		var open int
		require.NoError(f.t, f.conn.QueryRowContext(f.t.Context(), `SELECT count(*) FROM queue_message WHERE status IN ('PENDING','PROCESSING')`).Scan(&open))
		return open == 0
	}, 30*time.Second, 20*time.Millisecond)
	f.poll()
}

func (f *containerCurtailment) stop(event *models.Event) {
	f.t.Helper()
	_, err := f.service.Stop(f.t.Context(), curtailment.StopRequest{OrgID: f.orgID, EventUUID: event.EventUUID, Force: true})
	require.NoError(f.t, err)
	f.tick(event, 60, func(latest *models.Event, _ []*models.Target) bool { return latest.State.IsTerminal() })
}

func allConfirmed(_ *models.Event, targets []*models.Target) bool {
	return len(targets) > 0 && !slices.ContainsFunc(targets, func(target *models.Target) bool { return target.State != models.TargetStateConfirmed })
}

// operator sends a container command, as the container menu does.
func (f *containerCurtailment) operator(request sdk.ContainerMiningRequest) error {
	f.t.Helper()
	ctx := authn.SetInfo(f.t.Context(), &session.Info{UserID: f.userID, OrganizationID: f.orgID, ExternalUserID: "ct1", Username: "ct1"})
	_, err := f.commands.SetContainerMining(ctx, simulatedContainer, request, func(context.Context, *int64, sdk.ContainerMiningRequest) error { return nil })
	if err == nil {
		f.settle()
	}
	return err //nolint:wrapcheck // The test inspects the service error.
}

func (f *containerCurtailment) commandsSent() (sent []string) {
	f.t.Helper()
	rows, err := f.conn.QueryContext(f.t.Context(), `SELECT command_type::text||' '||status::text FROM queue_message WHERE device_id=$1 ORDER BY id`, f.deviceID)
	require.NoError(f.t, err)
	defer rows.Close()
	for rows.Next() {
		var line string
		require.NoError(f.t, rows.Scan(&line))
		sent = append(sent, line)
	}
	require.NoError(f.t, rows.Err())
	return sent
}

func (f *containerCurtailment) groups(request sdk.MiningGroupRequest) sdk.MiningGroupResult {
	f.t.Helper()
	controller, ok := f.device.(sdk.DeviceMiningGroups)
	require.True(f.t, ok)
	result, err := controller.MiningGroups(f.t.Context(), request)
	require.NoError(f.t, err)
	require.False(f.t, result.RevisionConflict)
	return result
}

// enableGroups gives a third of the boards each to the default group and one
// client, which both mine, and to a client that is paused.
func (f *containerCurtailment) enableGroups() {
	f.t.Helper()
	observe := func() sdk.MiningGroupResult { return f.groups(sdk.MiningGroupRequest{Action: "observe"}) }
	group := func(id string) sdk.MiningGroup {
		for _, candidate := range observe().Groups {
			if candidate.ID == id {
				return candidate
			}
		}
		f.t.Fatalf("mining group %q is missing", id)
		return sdk.MiningGroup{}
	}
	f.groups(sdk.MiningGroupRequest{Action: "stop_legacy", Key: "stop"})
	f.groups(sdk.MiningGroupRequest{Action: "activate", Revision: observe().Revision, Key: "activate"})
	boards := group("default").MACs
	third := len(boards) / 3
	for i, name := range []string{"mining", "paused"} {
		id := f.groups(sdk.MiningGroupRequest{Action: "create", ConfigID: name, Key: "create-" + name}).Group.ID
		f.groups(sdk.MiningGroupRequest{Action: "replace_pools", GroupID: id, Revision: group(id).Revision, Key: "pools-" + name, PoolIDs: []int32{0},
			Pools: []sdk.MiningGroupPoolInput{{URL: "stratum+tcp://pool.example.com:3333", Username: name, Password: "x"}}})
		f.groups(sdk.MiningGroupRequest{Action: "transfer", SourceID: "default", SourceRevision: group("default").Revision, GroupID: id, Revision: group(id).Revision, MACs: boards[i*third : (i+1)*third], Key: "transfer-" + name})
		if name == "mining" {
			f.groups(sdk.MiningGroupRequest{Action: "start", GroupID: id, Revision: group(id).Revision, Key: "start-" + name})
		}
	}
	require.NoError(f.t, f.operator(sdk.ContainerMiningRequest{Action: "set_mining", Mining: new(true)}))
}

// boards describes each board's mining state, so a restore can be compared.
func (f *containerCurtailment) boards() string {
	f.t.Helper()
	wire, err := mdk.NewHashboardServiceClient(f.controller).GetContainerMap(f.t.Context(), &mdk.GetContainerMapRequest{})
	require.NoError(f.t, err)
	var out strings.Builder
	for _, tank := range wire.ContainerMap.Tanks {
		for _, module := range tank.Modules {
			for _, slot := range module.Slots {
				fmt.Fprintf(&out, "%s=%s ", slot.GetHashboard().GetMacAddress(), slot.GetHashboard().GetMiningState())
			}
		}
	}
	return out.String()
}

func TestCT1CurtailmentStopsAndRestoresTheWholeSite(t *testing.T) {
	for _, groups := range []bool{false, true} {
		t.Run(fmt.Sprintf("mining groups %t", groups), func(t *testing.T) {
			f := newContainerCurtailment(t)
			if groups {
				f.enableGroups()
			}
			before, boards := f.poll(), f.boards()
			require.Contains(t, boards, "MINING_STATE_MINING")
			sent := len(f.commandsSent())

			event := f.start()
			f.tick(event, 5, allConfirmed)
			require.NotContains(t, f.boards(), "MINING_STATE_MINING", "client boards must stop too")
			require.Less(t, f.poll(), before/10)
			require.True(t, f.rig.curtailed.Load())
			for _, start := range []sdk.ContainerMiningRequest{{Action: "set_mining", Mining: new(true)}, {Action: sdk.ContainerMiningResume}} {
				require.ErrorContains(t, f.operator(start), "active curtailment")
			}

			f.stop(event)
			require.Equal(t, boards, f.boards(), "each group must return to its own mining state")
			require.InDelta(t, before, f.poll(), before/20)
			require.False(t, f.rig.curtailed.Load())
			require.Equal(t, []string{"Curtail SUCCESS", "Uncurtail SUCCESS"}, f.commandsSent()[sent:])
			latest, err := f.store.GetEventByUUID(t.Context(), f.orgID, event.EventUUID)
			require.NoError(t, err)
			require.Equal(t, models.EventStateCompleted, latest.State)
		})
	}
}

// An aborted event sends no restore. The wake action changes only the default
// group, so the operator needs a control that ends the suspension.
func TestCT1ResumesAfterAnAbortedCurtailment(t *testing.T) {
	f := newContainerCurtailment(t)
	f.enableGroups()
	boards := f.boards()
	event := f.start()
	f.tick(event, 5, allConfirmed)
	_, err := f.service.ForceRelease(t.Context(), curtailment.ForceReleaseRequest{OrgID: f.orgID, EventUUID: event.EventUUID, Reason: "test"})
	require.NoError(t, err)

	require.NoError(t, f.operator(sdk.ContainerMiningRequest{Action: "set_mining", Mining: new(true)}))
	require.NotContains(t, f.boards(), "MINING_STATE_MINING")
	require.NoError(t, f.operator(sdk.ContainerMiningRequest{Action: sdk.ContainerMiningResume}))
	require.Equal(t, boards, f.boards())
}

// The plant uses more power than a few boards, so the power of the container
// cannot fall by half. Without other evidence, Fleet repeats the command for 25
// minutes and holds back the next wave of miners.
func TestCT1WithFewMiningBoardsIsConfirmedByItsReportedState(t *testing.T) {
	f := newContainerCurtailment(t)
	var macs []string
	for _, board := range strings.Fields(f.boards()) {
		mac, _, _ := strings.Cut(board, "=")
		macs = append(macs, mac)
	}
	running, spare := macs[:4], macs[4:]
	mining, scope := mdk.NewMiningServiceClient(f.controller), &mdk.BoardScope{Identifiers: spare}
	_, err := mining.SetIsolation(t.Context(), &mdk.SetIsolationRequest{Isolated: true, Scope: scope})
	require.NoError(t, err)
	_, err = mining.StopMiningScoped(t.Context(), &mdk.StopMiningScopedRequest{Scope: scope})
	require.NoError(t, err)
	before, boards := f.poll(), f.boards()

	event := f.start()
	f.tick(event, 3, allConfirmed)
	require.Greater(t, f.poll(), before/2)
	for range 3 {
		f.tick(event, 1, allConfirmed) // The next passes must not read the plant power as a restart.
	}
	require.Equal(t, []string{"Curtail SUCCESS"}, f.commandsSent())
	f.stop(event)
	require.Equal(t, boards, f.boards())

	// The controller accepts the next restore, but no board starts.
	event = f.start()
	f.tick(event, 3, allConfirmed)
	_, err = mining.SetIsolation(t.Context(), &mdk.SetIsolationRequest{Isolated: true, Scope: &mdk.BoardScope{Identifiers: running}})
	require.NoError(t, err)
	f.stop(event)
	targets, err := f.store.ListTargetsByEvent(t.Context(), f.orgID, event.EventUUID)
	require.NoError(t, err)
	for _, target := range targets {
		if target.DeviceIdentifier == simulatedContainer {
			require.Equal(t, models.TargetStateRestoreFailed, target.State, "Fleet must not report a stopped container as restored")
		}
	}
	require.Len(t, targets, 2)
}

// The status that Fleet stores can be older than the metrics. If it decided, Fleet
// would not see that the container mines again.
func TestCT1ThatMinesAgainIsStoppedAgain(t *testing.T) {
	f := newContainerCurtailment(t)
	event := f.start()
	f.tick(event, 5, allConfirmed)
	f.skipStatus = true
	_, err := mdk.NewMiningServiceClient(f.controller).StartMining(t.Context(), &mdk.StartMiningRequest{})
	require.NoError(t, err)
	f.poll()
	f.tick(event, 5, func(*models.Event, []*models.Target) bool { return len(f.commandsSent()) == 2 })
	require.NotContains(t, f.boards(), "MINING_STATE_MINING")
}

// Fleet reads the mining-group mode once per minute. Until then, only the plugin
// can see that this controller could fail to start the container again.
func TestCT1WithAnOldControllerIsNeverSuspended(t *testing.T) {
	f := newContainerCurtailment(t, "CT1_VERSION=0.2.35")
	f.enableGroups()
	boards := f.boards()
	f.skipMode = true
	_, err := f.conn.ExecContext(t.Context(), `DELETE FROM container_mining_group_state WHERE device_id=$1`, f.deviceID)
	require.NoError(t, err)
	event, sent := f.startDeviceList(), len(f.commandsSent())
	f.tick(event, 2, func(_ *models.Event, targets []*models.Target) bool {
		return slices.ContainsFunc(targets, func(target *models.Target) bool {
			return target.State == models.TargetStateRestoreFailed && target.LastError != nil && strings.Contains(*target.LastError, "0.2.36")
		})
	})
	require.Equal(t, boards, f.boards())
	require.True(t, f.rig.curtailed.Load(), "the other miners must stop as usual")
	require.Equal(t, []string{"Curtail FAILED"}, f.commandsSent()[sent:], "the refusal is final")
	// Fleet did not stop the container, so the operator can.
	require.NoError(t, f.operator(sdk.ContainerMiningRequest{Action: "set_mining", Mining: new(false)}))
	require.Equal(t, "ContainerMining SUCCESS", f.commandsSent()[sent+1])
	stopped := f.boards()
	f.stop(event)
	require.Equal(t, stopped, f.boards())
}

// Fleet cannot ask the firmware of a miner that a Fleet Node owns. The node answers
// after dispatch, and the event must not wait for this miner.
func TestMinerThatANodeCannotStopFailsAtOnce(t *testing.T) {
	f := newContainerCurtailment(t)
	f.poll()
	f.rig.refusal = devicewrite.UncertainDelivery(fleeterror.NewUnimplementedErrorf("command not supported: [unsupported] pause"))
	event := f.startDeviceList()
	f.tick(event, 3, func(latest *models.Event, _ []*models.Target) bool { return latest.State == models.EventStateActive })
	targets, err := f.store.ListTargetsByEvent(t.Context(), f.orgID, event.EventUUID)
	require.NoError(t, err)
	states := map[string]string{}
	for _, target := range targets {
		states[target.DeviceIdentifier] = string(target.State)
	}
	require.Equal(t, map[string]string{simulatedContainer: "confirmed", stubbedRig: "restore_failed"}, states)
}

// The readings that select a container can be a minute old. An operator can stop it,
// or suspend it on the controller, after the last one.
func TestCT1StoppedJustBeforeTheEventStaysStopped(t *testing.T) {
	for _, groups := range []bool{false, true} {
		t.Run(fmt.Sprintf("mining groups %t", groups), func(t *testing.T) {
			f := newContainerCurtailment(t)
			if groups {
				f.enableGroups()
			}
			f.poll()
			if groups {
				client := mdk.NewMiningGroupServiceClient(f.controller)
				capability, err := client.GetMiningGroupCapability(t.Context(), &mdk.GetMiningGroupCapabilityRequest{})
				require.NoError(t, err)
				_, err = client.SetContainerMiningSuspended(t.Context(), &mdk.SetContainerMiningSuspendedRequest{Suspended: true, ExpectedStateRevision: capability.Capability.StateRevision, IdempotencyKey: "operator"})
				require.NoError(t, err)
			} else {
				_, err := mdk.NewMiningServiceClient(f.controller).StopMining(t.Context(), &mdk.StopMiningRequest{})
				require.NoError(t, err)
			}
			event := f.start()
			f.tick(event, 5, allConfirmed)
			f.stop(event)
			require.NotContains(t, f.boards(), "MINING_STATE_MINING", "the restore must not start a container that the event did not stop")
			require.False(t, slices.ContainsFunc(f.commandsSent(), func(command string) bool { return strings.HasPrefix(command, "Uncurtail") }))
			latest, err := f.store.GetEventByUUID(t.Context(), f.orgID, event.EventUUID)
			require.NoError(t, err)
			require.Equal(t, models.EventStateCompleted, latest.State)
		})
	}
}

// sleepBySchedule sends the container command of a schedule that the user created.
func (f *containerCurtailment) sleepBySchedule() {
	f.t.Helper()
	ctx := authn.SetInfo(f.t.Context(), &session.Info{UserID: f.userID, OrganizationID: f.orgID, ExternalUserID: "scheduler", Username: "scheduler", Actor: session.ActorScheduler})
	_, err := f.commands.SleepContainer(ctx, simulatedContainer)
	require.NoError(f.t, err)
	f.settle()
}

func (f *containerCurtailment) grantAllPermissions() {
	f.t.Helper()
	q := sqlc.New(f.conn)
	roles, err := authz.SeedOrgBuiltins(f.t.Context(), q, f.orgID)
	require.NoError(f.t, err)
	_, err = q.AssignRole(f.t.Context(), sqlc.AssignRoleParams{UserID: f.userID, OrganizationID: f.orgID, RoleID: roles[authz.BuiltinKeySuperAdmin], ScopeType: "org"})
	require.NoError(f.t, err)
}

// The schedule reports the container as one device, so no mining group can mine on.
func TestCT1PutToSleepByAScheduleWakesOnlyForTheOperator(t *testing.T) {
	for _, groups := range []bool{false, true} {
		t.Run(fmt.Sprintf("mining groups %t", groups), func(t *testing.T) {
			f := newContainerCurtailment(t)
			f.grantAllPermissions()
			wake := sdk.ContainerMiningRequest{Action: "set_mining", Mining: new(true)}
			if groups {
				f.enableGroups()
				wake = sdk.ContainerMiningRequest{Action: sdk.ContainerMiningResume}
			}
			boards := f.boards()
			require.Contains(t, boards, "MINING_STATE_MINING")

			sent := len(f.commandsSent())
			f.sleepBySchedule()
			f.sleepBySchedule()
			require.NotContains(t, f.boards(), "MINING_STATE_MINING")
			require.Equal(t, []string{"ContainerMining SUCCESS", "ContainerMining SUCCESS"}, f.commandsSent()[sent:], "a container that still sleeps is not an error")

			event := f.start()
			f.tick(event, 5, allConfirmed)
			f.stop(event)
			require.NotContains(t, f.boards(), "MINING_STATE_MINING", "the end of an event must not wake the container")

			require.NoError(t, f.operator(wake))
			require.Equal(t, boards, f.boards())
		})
	}
}

// An operator must see why the container still mines after the schedule ran.
func TestCT1WithAnOldControllerRefusesTheSleepOfASchedule(t *testing.T) {
	f := newContainerCurtailment(t, "CT1_VERSION=0.2.35")
	f.grantAllPermissions()
	f.enableGroups()
	boards := f.boards()
	f.sleepBySchedule()
	require.Equal(t, boards, f.boards())
	var reason string
	require.NoError(t, f.conn.QueryRowContext(t.Context(), `SELECT error_info FROM queue_message WHERE device_id=$1 ORDER BY id DESC LIMIT 1`, f.deviceID).Scan(&reason))
	require.Contains(t, reason, "update it to 0.2.36 or later")
}

// The controller reports a container as mining while an isolated board runs. If
// an event selected it, the restore would start every other board.
func TestCT1StoppedByAnOperatorStaysStopped(t *testing.T) {
	for _, oldStatus := range []bool{false, true} {
		t.Run(fmt.Sprintf("old status %t", oldStatus), func(t *testing.T) {
			f := newContainerCurtailment(t)
			f.poll()
			mining := mdk.NewMiningServiceClient(f.controller)
			board, _, _ := strings.Cut(f.boards(), "=")
			_, err := mining.SetIsolation(t.Context(), &mdk.SetIsolationRequest{Isolated: true, Scope: &mdk.BoardScope{Identifiers: []string{board}}})
			require.NoError(t, err)
			f.skipStatus = oldStatus
			require.NoError(t, f.operator(sdk.ContainerMiningRequest{Action: "set_mining", Mining: new(false)}))
			status, err := mining.GetMiningStatus(t.Context(), &mdk.GetMiningStatusRequest{})
			require.NoError(t, err)
			require.True(t, status.Mining)
			boards := f.boards()

			event := f.start()
			f.tick(event, 3, allConfirmed)
			f.stop(event)
			require.Equal(t, []string{"ContainerMining SUCCESS"}, f.commandsSent(), "the event must not send a command to the container")
			require.Equal(t, boards, f.boards())
		})
	}
}

// Isolated boards mine on in a container that reports a stop. A quarter of the boards
// is too much load to miss, so Fleet must not say that the container is curtailed.
func TestCT1WithManyIsolatedBoardsIsNotConfirmed(t *testing.T) {
	f := newContainerCurtailment(t)
	var macs []string
	for _, board := range strings.Fields(f.boards()) {
		mac, _, _ := strings.Cut(board, "=")
		macs = append(macs, mac)
	}
	_, err := mdk.NewMiningServiceClient(f.controller).SetIsolation(t.Context(), &mdk.SetIsolationRequest{Isolated: true, Scope: &mdk.BoardScope{Identifiers: macs[:len(macs)/4]}})
	require.NoError(t, err)
	before, boards := f.poll(), f.boards()
	event := f.startDeviceList()
	// More stop commands cannot reach the isolated boards, so the attempt must end.
	// A pending event uses two passes for each attempt.
	f.tick(event, 2*isolatedBoardsStopAttempts, func(_ *models.Event, targets []*models.Target) bool {
		require.False(t, allConfirmed(nil, targets), "%.0f of %.0f kW remain", f.poll(), before)
		return slices.ContainsFunc(targets, func(target *models.Target) bool {
			return target.State == models.TargetStateRestoreFailed && target.LastError != nil && strings.Contains(*target.LastError, "isolated boards")
		})
	})
	require.Len(t, f.commandsSent(), isolatedBoardsStopAttempts)
	require.True(t, f.rig.curtailed.Load(), "the other miners must stop as usual")
	// Fleet gave up, but its stop worked and the restore follows. Until then, an
	// operator must not start the container.
	stopped := f.boards()
	require.NoError(t, f.operator(sdk.ContainerMiningRequest{Action: "set_mining", Mining: new(true)}))
	require.Equal(t, "ContainerMining FAILED", f.commandsSent()[isolatedBoardsStopAttempts])
	require.Equal(t, stopped, f.boards())
	f.stop(event)
	require.Equal(t, boards, f.boards())
}

// The plant alone draws more than half of a small baseline, so power cannot show
// if the boards of the container run. Half of a large baseline is a load that Fleet
// must not miss. The confirmation paths, drift and the fans must agree.
func TestAContainerIsConfirmedByItsReportedState(t *testing.T) {
	r, now := &Reconciler{cfg: Config{DriftThresholdFactor: 0.5}, now: time.Now}, time.Now()
	for name, tc := range map[string]struct {
		container, stopped  bool
		power, baseline     float64
		hashRate            float64
		curtailed, restored bool
	}{
		"stopped container":                 {true, true, 27_000, 40_000, 0, true, false},
		"stopped, but isolated boards mine": {true, true, 27_000, 40_000, 200e12, false, false},
		"stopped, a few boards isolated":    {true, true, 60_000, 954_000, 2e15, true, false},
		"stopped, a third isolated":         {true, true, 320_000, 954_000, 20e15, false, false},
		"mining container":                  {true, false, 27_000, 40_000, 800e12, false, true},
		"one of six tanks mines":            {true, false, 181_000, 954_000, 10e15, false, false},
		"two boards do not stop":            {true, false, 34_000, 954_000, 400e12, true, false},
		"miner that still draws power":      {false, true, 27_000, 40_000, 0, false, true},
		"miner at a fifth of its power":     {false, false, 700, 3_500, 10e12, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			power, baseline := tc.power, tc.baseline
			stored := &models.Candidate{IsContainer: tc.container, ContainerStopped: tc.container && tc.stopped, LatestMetricsAt: &now, LatestPowerW: &power, LatestHashRateHS: &tc.hashRate}
			live := telemetry.SampleResult{FlightStart: now, Metrics: modelsV2.DeviceMetrics{Health: modelsV2.HealthHealthyActive, PowerW: &modelsV2.MetricValue{Value: power}, HashrateHS: &modelsV2.MetricValue{Value: tc.hashRate}}}
			if tc.stopped {
				live.Metrics.Health = modelsV2.HealthHealthyInactive
			}
			if tc.container {
				live.Metrics.Container = &sdk.ContainerSnapshot{}
			}
			target := &models.Target{BaselinePowerW: &baseline}
			confirms := func(desired string) bool {
				_, ok := r.confirmationUpdateFromSample(models.ConfirmationTarget{DesiredState: desired, BaselinePowerW: &baseline}, live, now.Add(-time.Second))
				return ok
			}
			require.Equal(t, tc.curtailed, candidateCurtailed(stored, target, 0.5, true))
			require.Equal(t, tc.curtailed, candidateCurtailed(stored, target, 0.5, false))
			require.Equal(t, tc.curtailed, hasFreshCurtailedFanEvidence(stored, target, 0.5))
			require.Equal(t, tc.curtailed, confirms(models.DesiredStateCurtailed))
			require.Equal(t, tc.restored, candidateRestored(stored, target, 0.5))
			require.Equal(t, tc.restored, confirms(models.DesiredStateActive))
		})
	}
}
