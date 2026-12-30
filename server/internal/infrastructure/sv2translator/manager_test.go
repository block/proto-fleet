package sv2translator

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	"github.com/block/proto-fleet/server/internal/infrastructure/encrypt"
	"github.com/block/proto-fleet/server/internal/testutil"
	"github.com/block/proto-fleet/server/internal/testutil/dbtest"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testAuthorityKey = "9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72"

var (
	downstreamPortPattern = regexp.MustCompile(`(?m)^downstream_port = (\d+)$`)
	testPortCursor        atomic.Int32
)

func init() {
	testPortCursor.Store(25100)
}

// reserveBridgeTestPort finds an unused TCP port inside the SQL route table's
// valid range [24000, 28999] (starting above dev compose's 24000-24049 range).
func reserveBridgeTestPort(t *testing.T) int32 {
	t.Helper()
	for range 200 {
		candidate := testPortCursor.Add(1)
		if candidate > DefaultPortMax-10 {
			testPortCursor.Store(25100)
			candidate = testPortCursor.Add(1)
		}
		ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(candidate))))
		if err != nil {
			continue
		}
		require.NoError(t, ln.Close())
		return candidate
	}
	t.Fatal("failed to reserve free bridge test port in 25100-28989")
	return 0
}

// newTestPGStore returns a real PostgreSQL SQLRouteStore bound to a reserved
// port range plus a freshly created organization ID.
func newTestPGStore(t *testing.T) (*SQLRouteStore, int64, int32) {
	t.Helper()
	conn := dbtest.GetTestDB(t)
	q := sqlc.New(conn)
	orgID, err := q.CreateOrganization(t.Context(), sqlc.CreateOrganizationParams{
		OrgID: uuid.NewString(),
		Name:  "SV2 Manager Test Org",
	})
	require.NoError(t, err)
	port := reserveBridgeTestPort(t)
	store, err := NewSQLRouteStoreWithPortRange(conn, port, port+5)
	require.NoError(t, err)
	return store, orgID, port
}

func tcpFakeStarter(t *testing.T, starts *atomic.Int32) ProcessStarter {
	t.Helper()
	return func(_, configPath string) (func() error, func(), error) {
		raw, err := os.ReadFile(configPath)
		if err != nil {
			return nil, nil, fmt.Errorf("read config: %w", err)
		}
		matches := downstreamPortPattern.FindSubmatch(raw)
		if len(matches) != 2 {
			return nil, nil, fmt.Errorf("missing downstream_port in %s", configPath)
		}
		port, err := strconv.Atoi(string(matches[1]))
		if err != nil {
			return nil, nil, fmt.Errorf("parse downstream_port: %w", err)
		}
		ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			return nil, nil, fmt.Errorf("listen tcp: %w", err)
		}
		if starts != nil {
			starts.Add(1)
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				conn, acceptErr := ln.Accept()
				if acceptErr != nil {
					return
				}
				_ = conn.Close()
			}
		}()
		var once sync.Once
		stop := func() {
			once.Do(func() {
				_ = ln.Close()
				<-done
			})
		}
		wait := func() error {
			<-done
			return nil
		}
		return wait, stop, nil
	}
}

func TestManagerEnsureRouteAndExpectedEndpoint(t *testing.T) {
	store, orgID, port := newTestPGStore(t)
	var starts atomic.Int32
	dataDir := t.TempDir()

	mgr, err := newManager(Config{
		Enabled:       true,
		BinaryPath:    "translator_sv2",
		DataDir:       dataDir,
		AdvertiseHost: "192.168.10.5",
		StartTimeout:  2 * time.Second,
	}, store, tcpFakeStarter(t, &starts))
	require.NoError(t, err)
	t.Cleanup(mgr.stopAll)
	require.True(t, mgr.Available())

	upstreamURL := "stratum2+tcp://v2.pool.example.com:3336/" + testAuthorityKey
	localURL, localPassword, err := mgr.EnsureRoute(t.Context(), orgID, upstreamURL, "alice", "192.168.10.42")
	require.NoError(t, err)
	assert.Equal(t, fmt.Sprintf("stratum+tcp://192.168.10.5:%d", port), localURL)
	assert.Equal(t, "x", localPassword)
	assert.Equal(t, int32(1), starts.Load())

	// Second call for the same route reuses the running listener without restarting.
	localURL2, _, err := mgr.EnsureRoute(t.Context(), orgID, upstreamURL, "alice", "192.168.10.43")
	require.NoError(t, err)
	assert.Equal(t, localURL, localURL2)
	assert.Equal(t, int32(1), starts.Load())

	// ExpectedEndpoint resolves the exact same local endpoint for verification/readback.
	expectedURL, expectedPass, ok, err := mgr.ExpectedEndpoint(t.Context(), orgID, upstreamURL, "alice", "192.168.10.42")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, localURL, expectedURL)
	assert.Equal(t, "x", expectedPass)

	// Verify rendered SRI v0.9.2 TOML config content.
	published, err := os.ReadFile(filepath.Join(dataDir, fmt.Sprintf("route-%d.toml", port)))
	require.NoError(t, err)
	text := string(published)
	assert.Contains(t, text, fmt.Sprintf("downstream_port = %d", port))
	assert.Contains(t, text, `aggregate_channels = false`)
	assert.Contains(t, text, `supported_extensions = [0x0002]`)
	assert.Contains(t, text, fmt.Sprintf(`authority_pubkey = %q`, testAuthorityKey))
	assert.Contains(t, text, `user_identity = "alice"`)
}

func TestManagerAutoSelectsLoopbackForVirtualMiners(t *testing.T) {
	store, orgID, port := newTestPGStore(t)

	mgr, err := newManager(Config{
		Enabled:      true,
		BinaryPath:   "translator_sv2",
		DataDir:      t.TempDir(),
		StartTimeout: 2 * time.Second,
	}, store, tcpFakeStarter(t, nil))
	require.NoError(t, err)
	t.Cleanup(mgr.stopAll)

	upstreamURL := "stratum2+tcp://v2.pool.example.com:3336/" + testAuthorityKey
	localURL, _, err := mgr.EnsureRoute(t.Context(), orgID, upstreamURL, "worker", "127.0.0.12")
	require.NoError(t, err)
	assert.Equal(t, fmt.Sprintf("stratum+tcp://127.0.0.1:%d", port), localURL)
}

func TestManagerFailsFastWhenProcessExitsDuringStartup(t *testing.T) {
	store, orgID, _ := newTestPGStore(t)
	crashStarter := func(_, _ string) (func() error, func(), error) {
		return func() error { return errors.New("upstream handshake failed") }, func() {}, nil
	}

	mgr, err := newManager(Config{
		Enabled:      true,
		BinaryPath:   "translator_sv2",
		DataDir:      t.TempDir(),
		StartTimeout: 5 * time.Second,
	}, store, crashStarter)
	require.NoError(t, err)
	t.Cleanup(mgr.stopAll)

	start := time.Now()
	_, _, err = mgr.EnsureRoute(t.Context(), orgID, "stratum2+tcp://v2.pool.example.com:3336/"+testAuthorityKey, "alice", "127.0.0.1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exited during startup")
	assert.Less(t, time.Since(start), 2*time.Second)
}

func TestManagerReconcileStartsDesiredAndStopsIdleRoutes(t *testing.T) {
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	ctx := t.Context()
	conn := database.DB

	user := database.CreateSuperAdminUser()
	orgID := user.OrganizationID
	userID := user.DatabaseID
	device := database.CreateDevice(orgID, "antminer")
	target := poolconfigurations.AssignmentTarget{
		Kind:     poolconfigurations.TargetDevice,
		ID:       device.DatabaseID,
		DeviceID: device.DatabaseID,
	}

	cipher, err := encrypt.NewService(&encrypt.Config{
		ServiceMasterKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
	})
	require.NoError(t, err)
	repo := poolconfigurations.NewRepository(cipher)
	scope := poolconfigurations.Scope{OrganizationID: orgID}

	port := reserveBridgeTestPort(t)
	store, err := NewSQLRouteStoreWithPortRange(conn, port, port+5)
	require.NoError(t, err)

	upstreamURL := "stratum2+tcp://v2.reconcile.example.com:3336/" + testAuthorityKey
	route, err := store.GetOrCreate(ctx, orgID, upstreamURL, "alice")
	require.NoError(t, err)
	assert.Equal(t, port, route.ListenPort)

	sv2Cfg, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, q, scope, poolconfigurations.RevisionOptions{
			Name:  "Reconcile SV2 Pool",
			Slots: []poolconfigurations.SlotOptions{{URL: upstreamURL, Username: "alice"}},
		})
	})
	require.NoError(t, err)
	op, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, q, scope, userID, sv2Cfg.ID, sv2Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ExpectedVersion: 0,
			ReviewedBinding: `{"sv2_bridge":true}`,
		}})
	})
	require.NoError(t, err)
	att, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (int32, error) {
		return repo.ClaimTarget(ctx, q, scope, op.ID, target)
	})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(q sqlc.Querier) error {
		return repo.FinishTarget(ctx, q, scope, op.ID, target, att, "verified", "")
	}))

	var starts atomic.Int32
	dataDir := t.TempDir()
	mgr, err := newManager(Config{
		Enabled:           true,
		BinaryPath:        "translator_sv2",
		DataDir:           dataDir,
		StartTimeout:      2 * time.Second,
		ReconcileInterval: 20 * time.Millisecond,
	}, store, tcpFakeStarter(t, &starts))
	require.NoError(t, err)
	mgr.idleGrace = 10 * time.Millisecond
	mgr.portQuarantine = 10 * time.Millisecond

	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		mgr.Run(runCtx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	require.Eventually(t, func() bool {
		return starts.Load() == 1
	}, 2*time.Second, 15*time.Millisecond)

	// Clear the bridged assignment in PostgreSQL; reconcile stops the listener,
	// removes its config file, and prunes the expired route row from Postgres.
	completeTestClear(t, conn, repo, scope, userID, sv2Cfg, target, 1, `{"sv2_bridge":true}`)
	configFile := filepath.Join(dataDir, fmt.Sprintf("route-%d.toml", port))
	require.Eventually(t, func() bool {
		_, statErr := os.Stat(configFile)
		return os.IsNotExist(statErr)
	}, 2*time.Second, 15*time.Millisecond)

	require.Eventually(t, func() bool {
		_, ok, getErr := store.Get(ctx, orgID, upstreamURL, "alice")
		return getErr == nil && !ok
	}, 2*time.Second, 15*time.Millisecond)
}

func TestManagerReconcilePreservesConfigAndWaitsWhenReusedDuringStop(t *testing.T) {
	store, orgID, port := newTestPGStore(t)
	upstreamURL := "stratum2+tcp://v2.pool.example.com:3336/" + testAuthorityKey
	dataDir := t.TempDir()

	stopGate := make(chan struct{})
	stopStarted := make(chan struct{})
	var call atomic.Int32
	baseStarter := tcpFakeStarter(t, nil)
	racyStarter := func(bin, cfg string) (func() error, func(), error) {
		n := call.Add(1)
		wait, stop, err := baseStarter(bin, cfg)
		if err != nil || n > 1 {
			return wait, stop, err
		}
		wrappedStop := func() {
			close(stopStarted)
			<-stopGate
			stop()
		}
		return wait, wrappedStop, nil
	}

	mgr, err := newManager(Config{
		Enabled:       true,
		BinaryPath:    "translator_sv2",
		DataDir:       dataDir,
		ListenAddress: "127.0.0.1",
		StartTimeout:  2 * time.Second,
	}, store, racyStarter)
	require.NoError(t, err)
	mgr.idleGrace = 0
	t.Cleanup(mgr.stopAll)

	_, _, err = mgr.EnsureRoute(t.Context(), orgID, upstreamURL, "alice", "127.0.0.1")
	require.NoError(t, err)

	// Start reconcile to reap the now-idle route; it blocks inside stop() while
	// the old listener STILL owns the port.
	reconcileDone := make(chan struct{})
	go func() {
		defer close(reconcileDone)
		mgr.reconcile(t.Context())
	}()
	<-stopStarted

	// Concurrently re-activate the same route BEFORE the old listener closes.
	// EnsureRoute must wait for the old supervisor to stop instead of failing
	// checkPortAvailable with "already in use".
	reactivateErrCh := make(chan error, 1)
	go func() {
		_, _, reactivateErr := mgr.EnsureRoute(t.Context(), orgID, upstreamURL, "alice", "127.0.0.1")
		reactivateErrCh <- reactivateErr
	}()

	// Let the replacement register while the old listener is still closing, then release stop().
	time.Sleep(30 * time.Millisecond)
	close(stopGate)

	require.NoError(t, <-reactivateErrCh)
	<-reconcileDone

	configFile := filepath.Join(dataDir, fmt.Sprintf("route-%d.toml", port))
	raw, err := os.ReadFile(configFile)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `downstream_address = "127.0.0.1"`)
}

func TestManagerRejectsInvalidListenAddress(t *testing.T) {
	store, _, _ := newTestPGStore(t)
	_, err := newManager(Config{
		Enabled:       true,
		BinaryPath:    "translator_sv2",
		DataDir:       t.TempDir(),
		ListenAddress: "not-an-ip",
	}, store, tcpFakeStarter(t, nil))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "valid IP address")
}

func TestRenderConfigAggregatesChannelsOnlyForBraiinsPool(t *testing.T) {
	braiinsCfg, err := renderConfig(Route{
		OrganizationID: 1,
		UpstreamURL:    "stratum2+tcp://stratum.braiins.com:3333/" + braiinsPoolAuthorityKey,
		Username:       "alice",
		ListenPort:     24000,
	}, "0.0.0.0")
	require.NoError(t, err)
	assert.Contains(t, string(braiinsCfg), "aggregate_channels = true")

	// Spoofed address with non-Braiins key must not trigger aggregation.
	spoofedCfg, err := renderConfig(Route{
		OrganizationID: 1,
		UpstreamURL:    "stratum2+tcp://stratum.braiins.com:3333/" + testAuthorityKey,
		Username:       "alice",
		ListenPort:     24001,
	}, "0.0.0.0")
	require.NoError(t, err)
	assert.Contains(t, string(spoofedCfg), "aggregate_channels = false")

	otherCfg, err := renderConfig(Route{
		OrganizationID: 1,
		UpstreamURL:    "stratum2+tcp://blitzpool.yourdevice.ch:3333/" + testAuthorityKey,
		Username:       "alice",
		ListenPort:     34002,
	}, "0.0.0.0")
	require.NoError(t, err)
	assert.Contains(t, string(otherCfg), "aggregate_channels = false")
}

func TestManagerListenAddressAdvertiseHostValidation(t *testing.T) {
	store, _, _ := newTestPGStore(t)

	// Non-wildcard listen address defaults advertise host to itself.
	mgr, err := newManager(Config{
		Enabled:       true,
		BinaryPath:    "translator_sv2",
		DataDir:       t.TempDir(),
		ListenAddress: "127.0.0.1",
	}, store, tcpFakeStarter(t, nil))
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1", mgr.advertiseHost)

	// Non-wildcard listen address rejects a mismatched advertise host.
	_, err = newManager(Config{
		Enabled:       true,
		BinaryPath:    "translator_sv2",
		DataDir:       t.TempDir(),
		ListenAddress: "127.0.0.1",
		AdvertiseHost: "192.168.10.5",
	}, store, tcpFakeStarter(t, nil))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must match non-wildcard")

	// Wildcard listen address permits an explicit advertise host.
	mgrWildcard, err := newManager(Config{
		Enabled:       true,
		BinaryPath:    "translator_sv2",
		DataDir:       t.TempDir(),
		ListenAddress: "0.0.0.0",
		AdvertiseHost: "192.168.10.5",
	}, store, tcpFakeStarter(t, nil))
	require.NoError(t, err)
	assert.Equal(t, "192.168.10.5", mgrWildcard.advertiseHost)
}

func TestManagerSuperviseRestartsAndRewritesDeletedConfigUnderRace(t *testing.T) {
	store, orgID, port := newTestPGStore(t)
	dataDir := t.TempDir()

	var attempts atomic.Int32
	firstExit := make(chan struct{})
	restarted := make(chan struct{})
	baseStarter := tcpFakeStarter(t, nil)
	restartingStarter := func(bin, cfg string) (func() error, func(), error) {
		n := attempts.Add(1)
		wait, stop, err := baseStarter(bin, cfg)
		if err != nil {
			return nil, nil, err
		}
		if n == 1 {
			go func() {
				<-firstExit
				stop()
			}()
		} else if n == 2 {
			close(restarted)
		}
		return wait, stop, nil
	}

	mgr, err := newManager(Config{
		Enabled:      true,
		BinaryPath:   "translator_sv2",
		DataDir:      dataDir,
		StartTimeout: 2 * time.Second,
	}, store, restartingStarter)
	require.NoError(t, err)
	mgr.restartDelay = 10 * time.Millisecond
	t.Cleanup(mgr.stopAll)

	_, _, err = mgr.EnsureRoute(t.Context(), orgID, "stratum2+tcp://v2.pool.example.com:3336/"+testAuthorityKey, "alice", "127.0.0.1")
	require.NoError(t, err)

	// Delete the config file on disk, then trigger a crash to confirm restart rewrites it.
	configFile := filepath.Join(dataDir, fmt.Sprintf("route-%d.toml", port))
	require.NoError(t, os.Remove(configFile))
	close(firstExit)

	select {
	case <-restarted:
	case <-time.After(2 * time.Second):
		t.Fatal("translator was not restarted after unexpected exit")
	}
	_, statErr := os.Stat(configFile)
	require.NoError(t, statErr)
}

func TestManagerSuperviseHandlesRestartFailureAndCancelWithoutPanic(t *testing.T) {
	store, orgID, _ := newTestPGStore(t)
	dataDir := t.TempDir()

	var attempts atomic.Int32
	firstExit := make(chan struct{})
	restartFailed := make(chan struct{})
	baseStarter := tcpFakeStarter(t, nil)
	flakyStarter := func(bin, cfg string) (func() error, func(), error) {
		n := attempts.Add(1)
		if n == 1 {
			wait, stop, err := baseStarter(bin, cfg)
			if err != nil {
				return nil, nil, err
			}
			go func() {
				<-firstExit
				stop()
			}()
			return wait, stop, nil
		}
		if n == 2 {
			close(restartFailed)
		}
		return nil, nil, errors.New("restart failed")
	}

	mgr, err := newManager(Config{
		Enabled:      true,
		BinaryPath:   "translator_sv2",
		DataDir:      dataDir,
		StartTimeout: 2 * time.Second,
	}, store, flakyStarter)
	require.NoError(t, err)
	mgr.restartDelay = 10 * time.Millisecond

	_, _, err = mgr.EnsureRoute(t.Context(), orgID, "stratum2+tcp://v2.pool.example.com:3336/"+testAuthorityKey, "alice", "127.0.0.1")
	require.NoError(t, err)

	close(firstExit)
	<-restartFailed

	// Cancelling while stop is nil after a failed restart must not panic or deadlock.
	mgr.stopAll()
}

func TestExecProcessStarterBroadcastsExitToWaitAndStop(t *testing.T) {
	// Spawn a lightweight shell script that traps SIGTERM and exits immediately.
	// Using background sleep + wait ensures POSIX sh handles SIGTERM immediately
	// instead of deferring trap execution until a foreground sleep completes.
	scriptPath := filepath.Join(t.TempDir(), "fake-translator.sh")
	err := os.WriteFile(scriptPath, []byte("#!/bin/sh\ntrap 'kill $pid 2>/dev/null; exit 0' TERM\nsleep 30 &\npid=$!\nwait $pid\n"), 0o700)
	require.NoError(t, err)

	wait, stop, err := execProcessStarter(scriptPath, "unused.toml")
	require.NoError(t, err)

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- wait()
	}()

	// Give the shell a moment to register its SIGTERM trap.
	time.Sleep(50 * time.Millisecond)

	start := time.Now()
	stop()
	elapsed := time.Since(start)
	assert.Less(t, elapsed, stopGracePeriod/2, "stop() must observe process exit immediately without waiting out the full grace period")

	select {
	case <-waitDone:
	case <-time.After(time.Second):
		t.Fatal("wait() deadlocked after stop() returned")
	}

	// Subsequent stop() and wait() calls remain safe and non-blocking.
	stop()
	_ = wait()
}

func TestManagerAddressFamilyValidation(t *testing.T) {
	store, _, _ := newTestPGStore(t)

	// Explicit IPv6 advertise host is incompatible with IPv4 wildcard listener.
	_, err := newManager(Config{
		Enabled:       true,
		BinaryPath:    "translator_sv2",
		DataDir:       t.TempDir(),
		ListenAddress: "0.0.0.0",
		AdvertiseHost: "fd00::1",
	}, store, tcpFakeStarter(t, nil))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "address family")

	// Explicit IPv4 advertise host is incompatible with IPv6 wildcard listener.
	_, err = newManager(Config{
		Enabled:       true,
		BinaryPath:    "translator_sv2",
		DataDir:       t.TempDir(),
		ListenAddress: "::",
		AdvertiseHost: "192.168.10.5",
	}, store, tcpFakeStarter(t, nil))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "address family")

	// IPv4 listener rejects IPv6 miners during auto-detection.
	mgrV4, err := newManager(Config{
		Enabled:       true,
		BinaryPath:    "translator_sv2",
		DataDir:       t.TempDir(),
		ListenAddress: "0.0.0.0",
	}, store, tcpFakeStarter(t, nil))
	require.NoError(t, err)

	_, err = mgrV4.advertiseHostForMiner("fd00::10")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "address family")

	_, err = mgrV4.advertiseHostForMiner("::1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "address family")

	// IPv6 wildcard listener rejects IPv4 miners and resolves IPv6 loopback.
	mgrV6, err := newManager(Config{
		Enabled:       true,
		BinaryPath:    "translator_sv2",
		DataDir:       t.TempDir(),
		ListenAddress: "::",
	}, store, tcpFakeStarter(t, nil))
	require.NoError(t, err)

	_, err = mgrV6.advertiseHostForMiner("127.0.0.1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "address family")

	hostV6, err := mgrV6.advertiseHostForMiner("::1")
	require.NoError(t, err)
	assert.Equal(t, "::1", hostV6)
}

func TestManagerAutoAdvertiseSubnets(t *testing.T) {
	store, _, _ := newTestPGStore(t)

	// Invalid CIDR fails fast at startup.
	_, err := newManager(Config{
		Enabled:              true,
		BinaryPath:           "translator_sv2",
		DataDir:              t.TempDir(),
		ListenAddress:        "0.0.0.0",
		AutoAdvertiseSubnets: "not-a-cidr",
	}, store, tcpFakeStarter(t, nil))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "SV2_TRANSLATOR_AUTO_ADVERTISE_SUBNETS")

	// Dev bridge subnet guard blocks LAN miners when AdvertiseHost is unset,
	// while still allowing loopback and simulated bridge-network miners.
	mgr, err := newManager(Config{
		Enabled:              true,
		BinaryPath:           "translator_sv2",
		DataDir:              t.TempDir(),
		ListenAddress:        "0.0.0.0",
		AutoAdvertiseSubnets: "192.168.2.0/24",
	}, store, tcpFakeStarter(t, nil))
	require.NoError(t, err)

	host, err := mgr.advertiseHostForMiner("127.0.0.1")
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1", host)

	_, err = mgr.advertiseHostForMiner("192.168.1.6")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "SV2_TRANSLATOR_ADVERTISE_HOST")

	_, err = mgr.advertiseHostForMiner("")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "SV2_TRANSLATOR_ADVERTISE_HOST")

	// Explicit AdvertiseHost overrides the subnet guard for physical LAN miners.
	mgrExplicit, err := newManager(Config{
		Enabled:              true,
		BinaryPath:           "translator_sv2",
		DataDir:              t.TempDir(),
		ListenAddress:        "0.0.0.0",
		AdvertiseHost:        "192.168.1.66",
		AutoAdvertiseSubnets: "192.168.2.0/24",
	}, store, tcpFakeStarter(t, nil))
	require.NoError(t, err)

	host, err = mgrExplicit.advertiseHostForMiner("192.168.1.6")
	require.NoError(t, err)
	assert.Equal(t, "192.168.1.66", host)
}

func TestManagerRejectsInvalidPortRange(t *testing.T) {
	store, _, _ := newTestPGStore(t)

	_, err := newManager(Config{
		Enabled:    true,
		BinaryPath: "translator_sv2",
		DataDir:    t.TempDir(),
		PortMin:    24050,
		PortMax:    24049,
	}, store, tcpFakeStarter(t, nil))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "port range")
}

func TestManagerRejectsOccupiedPortBeforeStart(t *testing.T) {
	conn := dbtest.GetTestDB(t)
	q := sqlc.New(conn)
	orgID, err := q.CreateOrganization(t.Context(), sqlc.CreateOrganizationParams{
		OrgID: uuid.NewString(),
		Name:  "SV2 Single Occupied Port Org",
	})
	require.NoError(t, err)
	port := reserveBridgeTestPort(t)
	store, err := NewSQLRouteStoreWithPortRange(conn, port, port)
	require.NoError(t, err)

	// Occupy the only candidate port in the configured range.
	occupied, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))))
	require.NoError(t, err)
	defer func() { _ = occupied.Close() }()

	var started atomic.Bool
	mgr, err := newManager(Config{
		Enabled:       true,
		BinaryPath:    "translator_sv2",
		DataDir:       t.TempDir(),
		ListenAddress: "127.0.0.1",
		PortMin:       port,
		PortMax:       port,
		StartTimeout:  time.Second,
	}, store, func(_, _ string) (func() error, func(), error) {
		started.Store(true)
		return func() error { return errors.New("address already in use") }, func() {}, nil
	})
	require.NoError(t, err)
	t.Cleanup(mgr.stopAll)

	_, _, err = mgr.EnsureRoute(t.Context(), orgID, "stratum2+tcp://v2.pool.example.com:3336/"+testAuthorityKey, "alice", "127.0.0.1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no free Stratum V2 translation bridge ports")
	assert.False(t, started.Load(), "translator must not start on an already-occupied port")
}

func TestWaitUntilListeningRejectsUnrelatedListenerWhenProcessExits(t *testing.T) {
	store, _, _ := newTestPGStore(t)
	unrelated, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = unrelated.Close() }()
	unrelatedAddr, ok := unrelated.Addr().(*net.TCPAddr)
	require.True(t, ok)
	port := int32(unrelatedAddr.Port) // #nosec G115 -- TCP port is in [1, 65535].

	mgr, err := newManager(Config{
		Enabled:       true,
		BinaryPath:    "translator_sv2",
		DataDir:       t.TempDir(),
		ListenAddress: "127.0.0.1",
		StartTimeout:  time.Second,
	}, store, tcpFakeStarter(t, nil))
	require.NoError(t, err)

	// Already-failed exitCh must win even though an unrelated listener answers TCP dials.
	exitCh := make(chan error, 1)
	exitCh <- errors.New("bind: address already in use")
	err = mgr.waitUntilListening(t.Context(), port, exitCh)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exited during startup")

	// A process that exits immediately after a dial race must also be rejected.
	delayedExit := make(chan error, 1)
	go func() {
		time.Sleep(5 * time.Millisecond)
		delayedExit <- errors.New("bind: address already in use")
	}()
	err = mgr.waitUntilListening(t.Context(), port, delayedExit)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exited during startup")
}

func TestManagerEnsureRouteRejectsCrashedRouteWhenRestartFails(t *testing.T) {
	store, orgID, _ := newTestPGStore(t)
	upstreamURL := "stratum2+tcp://v2.pool.example.com:3336/" + testAuthorityKey

	var attempts atomic.Int32
	crashFirst := make(chan struct{})
	restartFailed := make(chan struct{})
	baseStarter := tcpFakeStarter(t, nil)
	starter := func(bin, cfg string) (func() error, func(), error) {
		n := attempts.Add(1)
		if n == 1 {
			wait, stop, err := baseStarter(bin, cfg)
			if err != nil {
				return nil, nil, err
			}
			go func() {
				<-crashFirst
				stop()
			}()
			return wait, stop, nil
		}
		if n == 2 {
			close(restartFailed)
		}
		return nil, nil, errors.New("restart failed: binary missing")
	}

	mgr, err := newManager(Config{
		Enabled:       true,
		BinaryPath:    "translator_sv2",
		DataDir:       t.TempDir(),
		ListenAddress: "127.0.0.1",
		StartTimeout:  2 * time.Second,
	}, store, starter)
	require.NoError(t, err)
	mgr.restartDelay = 50 * time.Millisecond
	t.Cleanup(mgr.stopAll)

	// Initial startup succeeds.
	_, _, err = mgr.EnsureRoute(t.Context(), orgID, upstreamURL, "alice", "127.0.0.1")
	require.NoError(t, err)

	// Force crash and wait until restart fails.
	close(crashFirst)
	<-restartFailed
	time.Sleep(15 * time.Millisecond)

	// EnsureRoute must NOT return cached nil while no process is listening.
	_, _, err = mgr.EnsureRoute(t.Context(), orgID, upstreamURL, "alice", "127.0.0.1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "restart failed")
}

func TestManagerEnsureRouteWaitsForRestartedListener(t *testing.T) {
	store, orgID, port := newTestPGStore(t)
	upstreamURL := "stratum2+tcp://v2.pool.example.com:3336/" + testAuthorityKey

	var attempts atomic.Int32
	crashFirst := make(chan struct{})
	secondListening := make(chan struct{})
	baseStarter := tcpFakeStarter(t, nil)
	starter := func(bin, cfg string) (func() error, func(), error) {
		n := attempts.Add(1)
		wait, stop, err := baseStarter(bin, cfg)
		if err != nil {
			return nil, nil, err
		}
		if n == 1 {
			go func() {
				<-crashFirst
				stop()
			}()
		} else if n == 2 {
			close(secondListening)
		}
		return wait, stop, nil
	}

	mgr, err := newManager(Config{
		Enabled:       true,
		BinaryPath:    "translator_sv2",
		DataDir:       t.TempDir(),
		ListenAddress: "127.0.0.1",
		StartTimeout:  2 * time.Second,
	}, store, starter)
	require.NoError(t, err)
	mgr.restartDelay = 120 * time.Millisecond
	t.Cleanup(mgr.stopAll)

	_, _, err = mgr.EnsureRoute(t.Context(), orgID, upstreamURL, "alice", "127.0.0.1")
	require.NoError(t, err)

	// Crash first process and wait briefly so supervisor invalidates readyState.
	close(crashFirst)
	require.Eventually(t, func() bool {
		conn, dialErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 10*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			return false
		}
		return true
	}, time.Second, 5*time.Millisecond)

	// EnsureRoute must wait until the restarted process is actually listening.
	_, _, err = mgr.EnsureRoute(t.Context(), orgID, upstreamURL, "alice", "127.0.0.1")
	require.NoError(t, err)
	select {
	case <-secondListening:
	default:
		t.Fatal("EnsureRoute returned before the restarted process started listening")
	}
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
	require.NoError(t, err)
	_ = conn.Close()
}

func TestManagerReconcileRefreshesActiveRoutesBeforeStoppingIdle(t *testing.T) {
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	ctx := t.Context()
	conn := database.DB

	const (
		upstreamA = "stratum2+tcp://slow-start.example.com:3336/" + testAuthorityKey
		upstreamB = "stratum2+tcp://mid-pass.example.com:3336/" + testAuthorityKey
	)

	user := database.CreateSuperAdminUser()
	orgID := user.OrganizationID
	userID := user.DatabaseID
	device := database.CreateDevice(orgID, "antminer")
	enc, err := encrypt.NewService(&encrypt.Config{ServiceMasterKey: base64.StdEncoding.EncodeToString(make([]byte, 32))})
	require.NoError(t, err)
	repo := poolconfigurations.NewRepository(enc)
	scope := poolconfigurations.Scope{OrganizationID: orgID}
	target := poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: device.DatabaseID, DeviceID: device.DatabaseID}
	port := reserveBridgeTestPort(t)
	store, err := NewSQLRouteStoreWithPortRange(conn, port, port+5)
	require.NoError(t, err)

	cfgA, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, tq, scope, poolconfigurations.RevisionOptions{
			Name:  "SV2 A",
			Slots: []poolconfigurations.SlotOptions{{URL: upstreamA, Username: "alice"}},
		})
	})
	require.NoError(t, err)
	cfgB, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, tq, scope, poolconfigurations.RevisionOptions{
			Name:  "SV2 B",
			Slots: []poolconfigurations.SlotOptions{{URL: upstreamB, Username: "bob"}},
		})
	})
	require.NoError(t, err)
	_, err = store.GetOrCreate(ctx, orgID, upstreamA, "alice")
	require.NoError(t, err)
	_, err = db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, tq, scope, userID, cfgA.ID, cfgA.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ReviewedBinding: `{"sv2_bridge":true}`,
		}})
	})
	require.NoError(t, err)

	baseStarter := tcpFakeStarter(t, nil)
	startedA := make(chan struct{})
	releaseA := make(chan struct{})
	var aHooked atomic.Bool
	starter := func(bin, cfgPath string) (func() error, func(), error) {
		raw, readErr := os.ReadFile(cfgPath)
		if readErr == nil && regexp.MustCompile(`slow-start\.example\.com`).Match(raw) && aHooked.CompareAndSwap(false, true) {
			close(startedA)
			<-releaseA
		}
		return baseStarter(bin, cfgPath)
	}

	mgr, err := newManager(Config{
		Enabled:       true,
		BinaryPath:    "translator_sv2",
		DataDir:       t.TempDir(),
		ListenAddress: "127.0.0.1",
		StartTimeout:  2 * time.Second,
	}, store, starter)
	require.NoError(t, err)
	mgr.idleGrace = 40 * time.Millisecond
	t.Cleanup(mgr.stopAll)

	reconcileDone := make(chan struct{})
	go func() {
		defer close(reconcileDone)
		mgr.reconcile(ctx)
	}()

	// Wait until reconcile is inside the start phase for route A, then add route B
	// via EnsureRoute and activate it in PostgreSQL while aging past idleGrace.
	<-startedA
	_, _, err = mgr.EnsureRoute(ctx, orgID, upstreamB, "bob", "127.0.0.1")
	require.NoError(t, err)
	routeB, ok, err := store.Get(ctx, orgID, upstreamB, "bob")
	require.NoError(t, err)
	require.True(t, ok)
	_, err = db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, tq, scope, userID, cfgB.ID, cfgB.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ExpectedVersion: 1,
			ReviewedBinding: `{"sv2_bridge":true}`,
		}})
	})
	require.NoError(t, err)

	time.Sleep(60 * time.Millisecond)
	close(releaseA)
	<-reconcileDone

	// Route B must still be running after reconcile refreshed active routes before idle eviction.
	mgr.mu.Lock()
	_, stillActive := mgr.active[routeB.ListenPort]
	mgr.mu.Unlock()
	assert.True(t, stillActive, "route added during a slow reconcile start pass must not be evicted")
}

func TestConfigDefaultIsOptInDisabled(t *testing.T) {
	store, _, _ := newTestPGStore(t)
	var defaultCfg Config
	assert.False(t, defaultCfg.Enabled, "SV2_TRANSLATOR_ENABLED must default to false (opt-in)")

	mgr, err := newManager(defaultCfg, store, tcpFakeStarter(t, nil))
	require.NoError(t, err)
	assert.False(t, mgr.Available())
}

func TestExecProcessStarterSanitizesEnvironment(t *testing.T) {
	t.Setenv("DB_PASSWORD", "super-secret-db-password")
	t.Setenv("DB_DSN", "postgresql://fleet:super-secret@127.0.0.1:5432/fleet")
	t.Setenv("AUTH_CLIENT_SECRET_KEY", "super-secret-auth-client-key-0123456789")
	t.Setenv("ENCRYPT_SERVICE_MASTER_KEY", "super-secret-master-key-0123456789")
	t.Setenv("RUST_LOG", "warn")

	dir := t.TempDir()
	envOut := filepath.Join(dir, "child.env")
	cfgPath := filepath.Join(dir, "route.toml")
	require.NoError(t, os.WriteFile(cfgPath, []byte("# test\n"), 0o600))

	wrapperPath := filepath.Join(dir, "run.sh")
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nenv > %q\n", envOut)
	require.NoError(t, os.WriteFile(wrapperPath, []byte(script), 0o755)) //nolint:gosec // Test executable wrapper.

	wait, stop, err := execProcessStarter(wrapperPath, cfgPath)
	require.NoError(t, err)
	defer stop()
	require.NoError(t, wait())

	capturedBytes, err := os.ReadFile(envOut)
	require.NoError(t, err)
	captured := string(capturedBytes)
	assert.Contains(t, captured, "PATH=")
	assert.Contains(t, captured, "RUST_LOG=warn")
	for _, secretKey := range []string{
		"DB_PASSWORD=",
		"DB_DSN=",
		"AUTH_CLIENT_SECRET_KEY=",
		"ENCRYPT_SERVICE_MASTER_KEY=",
		"super-secret",
	} {
		assert.NotContains(t, captured, secretKey)
	}
}

func TestManagerEnsureRouteRetriesOccupiedFirstCandidateAndPreservesExistingMapping(t *testing.T) {
	conn := dbtest.GetTestDB(t)
	q := sqlc.New(conn)
	orgID, err := q.CreateOrganization(t.Context(), sqlc.CreateOrganizationParams{
		OrgID: uuid.NewString(),
		Name:  "SV2 Occupied Candidate Org",
	})
	require.NoError(t, err)

	// Reserve three consecutive candidate ports.
	basePort := reserveBridgeTestPort(t)
	for range 20 {
		ln1, err1 := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(basePort+1))))
		ln2, err2 := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(basePort+2))))
		if err1 != nil {
			basePort = reserveBridgeTestPort(t)
			if err2 == nil {
				_ = ln2.Close()
			}
			continue
		}
		if err2 != nil {
			_ = ln1.Close()
			basePort = reserveBridgeTestPort(t)
			continue
		}
		_ = ln1.Close()
		_ = ln2.Close()
		break
	}
	existingPort := basePort
	occupiedCandidatePort := basePort + 1
	freeCandidatePort := basePort + 2

	store, err := NewSQLRouteStoreWithPortRange(conn, basePort, basePort+4)
	require.NoError(t, err)

	// 1. Pre-allocate an existing route on existingPort, then occupy both existingPort
	// and occupiedCandidatePort on the host.
	existingUpstream := "stratum2+tcp://existing-mapping.example.com:3336/" + testAuthorityKey
	existingRoute, newlyAllocated, err := store.Allocate(t.Context(), orgID, existingUpstream, "bob", nil)
	require.NoError(t, err)
	require.True(t, newlyAllocated)
	require.Equal(t, existingPort, existingRoute.ListenPort)

	occupiedExistingLn, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(existingPort))))
	require.NoError(t, err)
	t.Cleanup(func() { _ = occupiedExistingLn.Close() })

	occupiedFirstCandidateLn, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(occupiedCandidatePort))))
	require.NoError(t, err)
	t.Cleanup(func() { _ = occupiedFirstCandidateLn.Close() })

	mgr, err := newManager(Config{
		Enabled:       true,
		BinaryPath:    "translator_sv2",
		DataDir:       t.TempDir(),
		ListenAddress: "127.0.0.1",
		PortMin:       basePort,
		PortMax:       basePort + 4,
		StartTimeout:  2 * time.Second,
	}, store, tcpFakeStarter(t, nil))
	require.NoError(t, err)
	t.Cleanup(mgr.stopAll)

	// Already-stored mapping must NOT be reassigned to another port when occupied.
	_, _, err = mgr.EnsureRoute(t.Context(), orgID, existingUpstream, "bob", "127.0.0.1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already in use")
	preserved, ok, err := store.Get(t.Context(), orgID, existingUpstream, "bob")
	require.NoError(t, err)
	require.True(t, ok, "already-stored route mapping must be preserved")
	assert.Equal(t, existingPort, preserved.ListenPort)

	// 2. Brand-new route skips occupiedFirstCandidateLn (basePort+1) and binds freeCandidatePort (basePort+2).
	newUpstream := "stratum2+tcp://occupied-skip.example.com:3336/" + testAuthorityKey
	localURL, _, err := mgr.EnsureRoute(t.Context(), orgID, newUpstream, "alice", "127.0.0.1")
	require.NoError(t, err)
	assert.Equal(t, fmt.Sprintf("stratum+tcp://127.0.0.1:%d", freeCandidatePort), localURL)

	saved, ok, err := store.Get(t.Context(), orgID, newUpstream, "alice")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, freeCandidatePort, saved.ListenPort)
}

func TestManagerRetriesStartupWhenVIPAddressBecomesAvailable(t *testing.T) {
	store, orgID, port := newTestPGStore(t)
	upstreamURL := "stratum2+tcp://vip-acquire.example.com:3336/" + testAuthorityKey

	var attempts atomic.Int32
	baseStarter := tcpFakeStarter(t, nil)
	vipStarter := func(bin, cfg string) (func() error, func(), error) {
		if attempts.Add(1) < 3 {
			return nil, nil, &net.OpError{
				Op:  "listen",
				Net: "tcp",
				Err: os.NewSyscallError("bind", syscall.EADDRNOTAVAIL),
			}
		}
		return baseStarter(bin, cfg)
	}

	mgr, err := newManager(Config{
		Enabled:       true,
		BinaryPath:    "translator_sv2",
		DataDir:       t.TempDir(),
		ListenAddress: "127.0.0.1",
		StartTimeout:  3 * time.Second,
	}, store, vipStarter)
	require.NoError(t, err)
	mgr.restartDelay = 40 * time.Millisecond
	t.Cleanup(mgr.stopAll)

	localURL, _, err := mgr.EnsureRoute(t.Context(), orgID, upstreamURL, "alice", "127.0.0.1")
	require.NoError(t, err)
	assert.Equal(t, fmt.Sprintf("stratum+tcp://127.0.0.1:%d", port), localURL)
	assert.GreaterOrEqual(t, attempts.Load(), int32(3))
}

func TestManagerSlowRouteStartupDoesNotBlockUnrelatedLiveRoutesOrContextCancellation(t *testing.T) {
	conn := dbtest.GetTestDB(t)
	q := sqlc.New(conn)
	orgID, err := q.CreateOrganization(t.Context(), sqlc.CreateOrganizationParams{
		OrgID: uuid.NewString(),
		Name:  "SV2 Concurrent Startup Org",
	})
	require.NoError(t, err)

	basePort := reserveBridgeTestPort(t)
	for range 20 {
		ln, listenErr := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(basePort+1))))
		if listenErr == nil {
			_ = ln.Close()
			break
		}
		basePort = reserveBridgeTestPort(t)
	}
	store, err := NewSQLRouteStoreWithPortRange(conn, basePort, basePort+4)
	require.NoError(t, err)

	liveUpstream := "stratum2+tcp://live-route.example.com:3336/" + testAuthorityKey
	slowUpstream := "stratum2+tcp://slow-route.example.com:3336/" + testAuthorityKey

	slowEntered := make(chan struct{})
	releaseSlow := make(chan struct{})
	baseStarter := tcpFakeStarter(t, nil)
	starter := func(bin, cfgPath string) (func() error, func(), error) {
		raw, readErr := os.ReadFile(cfgPath) // #nosec G304 -- test-created temp config path.
		if readErr == nil && strings.Contains(string(raw), "slow-route.example.com") {
			close(slowEntered)
			<-releaseSlow
		}
		return baseStarter(bin, cfgPath)
	}

	mgr, err := newManager(Config{
		Enabled:       true,
		BinaryPath:    "translator_sv2",
		DataDir:       t.TempDir(),
		ListenAddress: "127.0.0.1",
		PortMin:       basePort,
		PortMax:       basePort + 4,
		StartTimeout:  3 * time.Second,
	}, store, starter)
	require.NoError(t, err)
	t.Cleanup(mgr.stopAll)

	// 1. Start the live route first so it is already listening.
	liveURL, _, err := mgr.EnsureRoute(t.Context(), orgID, liveUpstream, "alice", "127.0.0.1")
	require.NoError(t, err)

	// 2. Launch a brand-new slow route that blocks for >500ms during startup.
	slowDone := make(chan error, 1)
	go func() {
		_, _, slowErr := mgr.EnsureRoute(t.Context(), orgID, slowUpstream, "bob", "127.0.0.1")
		slowDone <- slowErr
	}()
	<-slowEntered

	// 3. A request for the unrelated already-live route with a 100ms deadline
	// must complete immediately without queuing behind the slow startup.
	liveCtx, cancelLive := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancelLive()
	startLive := time.Now()
	gotLiveURL, _, err := mgr.EnsureRoute(liveCtx, orgID, liveUpstream, "alice", "127.0.0.1")
	liveElapsed := time.Since(startLive)
	require.NoError(t, err)
	assert.Equal(t, liveURL, gotLiveURL)
	assert.Less(t, liveElapsed, 100*time.Millisecond)

	// 4. A concurrent caller for the SAME slow route with a 80ms deadline must
	// observe its own context cancellation promptly instead of blocking until releaseSlow.
	sameCtx, cancelSame := context.WithTimeout(t.Context(), 80*time.Millisecond)
	defer cancelSame()
	startSame := time.Now()
	_, _, sameErr := mgr.EnsureRoute(sameCtx, orgID, slowUpstream, "bob", "127.0.0.1")
	sameElapsed := time.Since(startSame)
	require.ErrorIs(t, sameErr, context.DeadlineExceeded)
	assert.Less(t, sameElapsed, 250*time.Millisecond)

	// 5. Release the slow route and confirm the original startup finishes cleanly.
	close(releaseSlow)
	require.NoError(t, <-slowDone)
}
