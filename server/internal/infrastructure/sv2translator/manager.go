package sv2translator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/block/proto-fleet/server/internal/domain/sv2"
	"github.com/block/proto-fleet/server/internal/infrastructure/networking"
)

const (
	localPoolPassword       = "x"
	defaultListenAddress    = "0.0.0.0"
	defaultStartWait        = 10 * time.Second
	defaultReconcile        = 30 * time.Second
	defaultIdleGrace        = 2 * time.Minute
	defaultPortQuarantine   = 7 * 24 * time.Hour
	pollInterval            = 25 * time.Millisecond
	startupConfirmWindow    = 25 * time.Millisecond
	initialStartupRetryWait = 50 * time.Millisecond
	restartBackoff          = 2 * time.Second
	stopGracePeriod         = 2 * time.Second
	maxConcurrentRouteStart = 8
	defaultProcessPath      = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

	// Braiins Pool requires aggregated translator channels on a single upstream
	// SV2 connection; other SV2 pools use non-aggregated per-miner channels so
	// per-worker identities work even when extension 0x0002 is unsupported.
	braiinsPoolAddress      = "stratum.braiins.com"
	braiinsPoolAuthorityKey = "9awtMD5KQgvRUh2yFbjVeT7b6hjipWcAsQHd6wEhgtDT9soosna"
)

// ProcessStarter launches a translator_sv2 process for configPath and returns wait/stop callbacks.
type ProcessStarter func(binaryPath, configPath string) (wait func() error, stop func(), err error)

type readyState struct {
	ch   chan struct{}
	err  error
	once sync.Once
}

func newReadyState() *readyState {
	return &readyState{ch: make(chan struct{})}
}

func (r *readyState) finish(err error) {
	r.once.Do(func() {
		r.err = err
		close(r.ch)
	})
}

type activeRoute struct {
	route      Route
	checksum   string
	readyState *readyState
	stopped    chan struct{}
	cancel     context.CancelFunc
	lastUsed   time.Time
}

type routeKey struct {
	organizationID int64
	upstreamURL    string
	username       string
}

type routeGate struct {
	sem  chan struct{}
	refs int
}

type Manager struct {
	cfg               Config
	routes            RouteStore
	binaryPath        string
	dataDir           string
	listenAddress     string
	advertiseHost     string
	autoAdvertiseNets []*net.IPNet
	portMin           int32
	portMax           int32
	enforcePortRange  bool
	idleGrace         time.Duration
	portQuarantine    time.Duration
	restartDelay      time.Duration
	starter           ProcessStarter

	allocMu    sync.Mutex
	gateMu     sync.Mutex
	routeGates map[routeKey]*routeGate
	mu         sync.Mutex
	stopped    bool
	active     map[int32]*activeRoute
	stopping   map[int32]*activeRoute
}

func NewManager(cfg Config, routes RouteStore) (*Manager, error) {
	return newManager(cfg, routes, nil)
}

func newManager(cfg Config, routes RouteStore, starter ProcessStarter) (*Manager, error) {
	if routes == nil {
		return nil, errors.New("SV2 translator route store is required")
	}
	if cfg.StartTimeout <= 0 {
		cfg.StartTimeout = defaultStartWait
	}
	if cfg.ReconcileInterval <= 0 {
		cfg.ReconcileInterval = defaultReconcile
	}
	dataDir := strings.TrimSpace(cfg.DataDir)
	if dataDir == "" {
		dataDir = filepath.Join(os.TempDir(), "proto-fleet-sv2-translator")
	}
	listenAddress := strings.Trim(strings.TrimSpace(cfg.ListenAddress), "[]")
	if listenAddress == "" {
		listenAddress = defaultListenAddress
	}
	listenIP := net.ParseIP(listenAddress)
	if listenIP == nil {
		return nil, fmt.Errorf("SV2 translator listen address %q must be a valid IP address", cfg.ListenAddress)
	}
	var advertiseHost string
	if strings.TrimSpace(cfg.AdvertiseHost) != "" {
		var err error
		advertiseHost, err = normalizeHost(cfg.AdvertiseHost)
		if err != nil {
			return nil, err
		}
	}
	if !listenIP.IsUnspecified() {
		if advertiseHost == "" {
			advertiseHost = listenAddress
		} else if advertiseHost != listenAddress {
			return nil, fmt.Errorf("SV2_TRANSLATOR_ADVERTISE_HOST (%q) must match non-wildcard SV2_TRANSLATOR_LISTEN_ADDRESS (%q)", advertiseHost, listenAddress)
		}
	} else if advertiseHost != "" {
		if advIP := net.ParseIP(advertiseHost); advIP != nil && (advIP.To4() != nil) != (listenIP.To4() != nil) {
			return nil, fmt.Errorf("SV2_TRANSLATOR_ADVERTISE_HOST (%q) address family does not match SV2_TRANSLATOR_LISTEN_ADDRESS (%q)", advertiseHost, listenAddress)
		}
	}
	autoAdvertiseNets, err := parseAutoAdvertiseSubnets(cfg.AutoAdvertiseSubnets)
	if err != nil {
		return nil, err
	}
	portMin, portMax, err := resolvePortRange(cfg.PortMin, cfg.PortMax)
	if err != nil {
		return nil, err
	}
	enforcePortRange := cfg.PortMin != 0 || cfg.PortMax != 0
	var binaryPath string
	if cfg.Enabled {
		rawBin := strings.TrimSpace(cfg.BinaryPath)
		if rawBin == "" {
			rawBin = "translator_sv2"
		}
		if starter != nil {
			binaryPath = rawBin
		} else if resolved, err := exec.LookPath(rawBin); err == nil {
			binaryPath = resolved
		} else {
			slog.Info("SV2 translation bridge disabled: translator_sv2 executable not found", "binary", rawBin)
		}
	}
	if binaryPath != "" {
		if err := os.MkdirAll(dataDir, 0o750); err != nil {
			return nil, fmt.Errorf("create SV2 translator data directory: %w", err)
		}
	}
	if starter == nil {
		starter = execProcessStarter
	}
	return &Manager{
		cfg:               cfg,
		routes:            routes,
		binaryPath:        binaryPath,
		dataDir:           dataDir,
		listenAddress:     listenAddress,
		advertiseHost:     advertiseHost,
		autoAdvertiseNets: autoAdvertiseNets,
		portMin:           portMin,
		portMax:           portMax,
		enforcePortRange:  enforcePortRange,
		idleGrace:         defaultIdleGrace,
		portQuarantine:    defaultPortQuarantine,
		restartDelay:      restartBackoff,
		starter:           starter,
		routeGates:        make(map[routeKey]*routeGate),
		active:            make(map[int32]*activeRoute),
		stopping:          make(map[int32]*activeRoute),
	}, nil
}

// Available reports whether on-demand SV1-to-SV2 translation is ready on this server.
func (m *Manager) Available() bool {
	return m != nil && m.cfg.Enabled && m.binaryPath != ""
}

// EnsureRoute allocates or reuses a stable local SV1 port for (orgID, upstreamURL, username),
// ensures SRI translator_sv2 is listening on it, and returns the miner-reachable SV1 URL.
func (m *Manager) EnsureRoute(
	ctx context.Context,
	organizationID int64,
	upstreamURL string,
	username string,
	minerIP string,
) (string, string, error) {
	if !m.Available() {
		return "", "", errors.New("Stratum V2 translation bridge is unavailable")
	}
	if err := sv2.ValidatePoolURL(upstreamURL); err != nil {
		return "", "", err
	}
	host, err := m.advertiseHostForMiner(minerIP)
	if err != nil {
		return "", "", err
	}
	route, err := m.allocateAndEnsureProcess(ctx, organizationID, upstreamURL, username)
	if err != nil {
		return "", "", err
	}
	return formatLocalURL(host, route.ListenPort), localPoolPassword, nil
}

func (m *Manager) acquireRouteGate(ctx context.Context, key routeKey) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("waiting for SV2 translation bridge route allocation: %w", err)
	}
	m.gateMu.Lock()
	gate := m.routeGates[key]
	if gate == nil {
		gate = &routeGate{sem: make(chan struct{}, 1)}
		gate.sem <- struct{}{}
		m.routeGates[key] = gate
	}
	gate.refs++
	m.gateMu.Unlock()

	select {
	case <-gate.sem:
		var once sync.Once
		return func() {
			once.Do(func() {
				gate.sem <- struct{}{}
				m.gateMu.Lock()
				gate.refs--
				if gate.refs == 0 {
					delete(m.routeGates, key)
				}
				m.gateMu.Unlock()
			})
		}, nil
	case <-ctx.Done():
		m.gateMu.Lock()
		gate.refs--
		if gate.refs == 0 {
			delete(m.routeGates, key)
		}
		m.gateMu.Unlock()
		return nil, fmt.Errorf("waiting for SV2 translation bridge route allocation: %w", ctx.Err())
	}
}

func (m *Manager) allocateStoreRoute(
	ctx context.Context,
	organizationID int64,
	upstreamURL string,
	username string,
	excluded []int32,
) (Route, bool, error) {
	m.allocMu.Lock()
	defer m.allocMu.Unlock()
	return m.routes.Allocate(ctx, organizationID, upstreamURL, username, excluded)
}

func (m *Manager) releaseStoreNewPort(
	ctx context.Context,
	organizationID int64,
	upstreamURL string,
	username string,
	listenPort int32,
) error {
	m.allocMu.Lock()
	defer m.allocMu.Unlock()
	return m.routes.ReleaseNewPort(ctx, organizationID, upstreamURL, username, listenPort)
}

func (m *Manager) isPortActive(port int32) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry := m.active[port]
	if entry == nil {
		return false
	}
	select {
	case <-entry.stopped:
		return false
	default:
		return true
	}
}

func (m *Manager) allocateAndEnsureProcess(
	ctx context.Context,
	organizationID int64,
	upstreamURL string,
	username string,
) (Route, error) {
	releaseGate, err := m.acquireRouteGate(ctx, routeKey{
		organizationID: organizationID,
		upstreamURL:    upstreamURL,
		username:       username,
	})
	if err != nil {
		return Route{}, err
	}
	defer releaseGate()

	var excluded []int32
	for {
		route, newlyAllocated, err := m.allocateStoreRoute(ctx, organizationID, upstreamURL, username, excluded)
		if err != nil {
			return Route{}, fmt.Errorf("allocate SV2 translator route: %w", err)
		}
		if m.enforcePortRange && (route.ListenPort < m.portMin || route.ListenPort > m.portMax) {
			if newlyAllocated {
				releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				_ = m.releaseStoreNewPort(releaseCtx, organizationID, upstreamURL, username, route.ListenPort)
				cancel()
			}
			return Route{}, fmt.Errorf("allocated SV2 translator port %d is outside configured range %d-%d", route.ListenPort, m.portMin, m.portMax)
		}
		if !newlyAllocated {
			// Preserve port mappings that already exist in the route store because
			// miners or earlier attempts may already reference them.
			if err := m.ensureRouteProcess(ctx, route); err != nil {
				return Route{}, err
			}
			return route, nil
		}
		startErr := m.ensureRouteProcess(ctx, route)
		if startErr == nil {
			return route, nil
		}
		if ctx.Err() == nil && (isAddrInUse(startErr) || (!m.isPortActive(route.ListenPort) && isAddrInUse(m.checkPortAvailable(route.ListenPort)))) {
			releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			releaseErr := m.releaseStoreNewPort(releaseCtx, organizationID, upstreamURL, username, route.ListenPort)
			cancel()
			if releaseErr != nil {
				return Route{}, fmt.Errorf("release occupied SV2 translator port %d: %w", route.ListenPort, releaseErr)
			}
			excluded = append(excluded, route.ListenPort)
			continue
		}
		return Route{}, startErr
	}
}

// ExpectedEndpoint returns the local SV1 endpoint previously allocated for an SV2 route,
// allowing pool verification and CheckConfiguration to validate SV1 miner readback.
func (m *Manager) ExpectedEndpoint(
	ctx context.Context,
	organizationID int64,
	upstreamURL string,
	username string,
	minerIP string,
) (string, string, bool, error) {
	if m == nil || !sv2.IsSV2URL(upstreamURL) {
		return "", "", false, nil
	}
	route, ok, err := m.routes.Get(ctx, organizationID, upstreamURL, username)
	if err != nil || !ok {
		return "", "", false, err
	}
	host, err := m.advertiseHostForMiner(minerIP)
	if err != nil {
		return "", "", false, err
	}
	return formatLocalURL(host, route.ListenPort), localPoolPassword, true, nil
}

// Run reconciles active and idle translator_sv2 child processes until ctx is canceled.
func (m *Manager) Run(ctx context.Context) {
	if !m.Available() {
		<-ctx.Done()
		return
	}
	m.mu.Lock()
	m.stopped = false
	m.mu.Unlock()

	m.reconcile(ctx)
	ticker := time.NewTicker(m.cfg.ReconcileInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			m.stopAll()
			return
		case <-ticker.C:
			m.reconcile(ctx)
		}
	}
}

func (m *Manager) reconcile(ctx context.Context) {
	desiredRoutes, err := m.routes.ListActive(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.WarnContext(ctx, "failed to list active SV2 translator routes", "error", err)
		}
		return
	}
	desiredByPort := make(map[int32]Route, len(desiredRoutes))
	for _, r := range desiredRoutes {
		desiredByPort[r.ListenPort] = r
	}

	if len(desiredRoutes) > 0 {
		sem := make(chan struct{}, min(maxConcurrentRouteStart, len(desiredRoutes)))
		var wg sync.WaitGroup
		for _, r := range desiredRoutes {
			if ctx.Err() != nil {
				break
			}
			sem <- struct{}{}
			wg.Add(1)
			go func(route Route) {
				defer wg.Done()
				defer func() { <-sem }()
				if startErr := m.ensureRouteProcess(ctx, route); startErr != nil && ctx.Err() == nil {
					slog.WarnContext(ctx, "failed to start active SV2 translator route", "port", route.ListenPort, "error", startErr)
				}
			}(r)
		}
		wg.Wait()
		if ctx.Err() != nil {
			return
		}
		// Refresh active routes after starting pending translators so routes
		// added via EnsureRoute during a slow start pass are not mistakenly
		// evicted as idle.
		refreshed, refreshErr := m.routes.ListActive(ctx)
		if refreshErr != nil {
			if ctx.Err() == nil {
				slog.WarnContext(ctx, "failed to refresh active SV2 translator routes before idle cleanup", "error", refreshErr)
			}
			return
		}
		desiredByPort = make(map[int32]Route, len(refreshed))
		for _, r := range refreshed {
			desiredByPort[r.ListenPort] = r
		}
	}

	now := time.Now()
	var stale []*activeRoute
	var stalePorts []int32
	m.mu.Lock()
	for port, entry := range m.active {
		if _, needed := desiredByPort[port]; needed {
			entry.lastUsed = now
			continue
		}
		if now.Sub(entry.lastUsed) < m.idleGrace {
			continue
		}
		delete(m.active, port)
		m.stopping[port] = entry
		stale = append(stale, entry)
		stalePorts = append(stalePorts, port)
	}
	m.mu.Unlock()

	for i, entry := range stale {
		entry.cancel()
		<-entry.stopped
		port := stalePorts[i]
		// Hold m.mu across cleanup and config removal so an EnsureRoute call
		// that reactivated this port cannot lose its config file on disk.
		m.mu.Lock()
		if m.stopping[port] == entry {
			delete(m.stopping, port)
		}
		if _, reactivated := m.active[port]; !reactivated {
			_ = os.Remove(m.configPath(port))
		}
		m.mu.Unlock()
	}

	if ctx.Err() == nil {
		if pruneErr := m.routes.PruneIdle(ctx, now.Add(-m.idleGrace), now.Add(-m.portQuarantine)); pruneErr != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "failed to prune idle SV2 translator routes", "error", pruneErr)
		}
	}
}

func (m *Manager) stopAll() {
	m.mu.Lock()
	m.stopped = true
	entries := make([]*activeRoute, 0, len(m.active)+len(m.stopping))
	for port, entry := range m.active {
		entries = append(entries, entry)
		delete(m.active, port)
	}
	for port, entry := range m.stopping {
		entries = append(entries, entry)
		delete(m.stopping, port)
	}
	m.mu.Unlock()

	for _, entry := range entries {
		entry.cancel()
		<-entry.stopped
	}
}

func (m *Manager) ensureRouteProcess(ctx context.Context, route Route) error {
	cfgBytes, err := renderConfig(route, m.listenAddress)
	if err != nil {
		return err
	}
	checksum := configChecksum(cfgBytes)
	configPath := m.configPath(route.ListenPort)

	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return errors.New("SV2 translator manager is stopping")
	}
	existing := m.active[route.ListenPort]
	if existing != nil {
		select {
		case <-existing.stopped:
			delete(m.active, route.ListenPort)
			existing = nil
		default:
		}
	}
	if existing != nil && existing.checksum == checksum {
		existing.lastUsed = time.Now()
		rs := existing.readyState
		m.mu.Unlock()
		return waitRouteReady(ctx, rs)
	}
	if existing != nil {
		delete(m.active, route.ListenPort)
		m.stopping[route.ListenPort] = existing
	}
	prevStopping := m.stopping[route.ListenPort]
	if writeErr := writeConfigAtomically(m.dataDir, configPath, cfgBytes, checksum); writeErr != nil {
		m.mu.Unlock()
		if existing != nil {
			existing.cancel()
			<-existing.stopped
			m.mu.Lock()
			if m.stopping[route.ListenPort] == existing {
				delete(m.stopping, route.ListenPort)
			}
			m.mu.Unlock()
		}
		return writeErr
	}

	supCtx, cancel := context.WithCancel(context.Background())
	initialReady := newReadyState()
	entry := &activeRoute{
		route:      route,
		checksum:   checksum,
		readyState: initialReady,
		stopped:    make(chan struct{}),
		cancel:     cancel,
		lastUsed:   time.Now(),
	}
	m.active[route.ListenPort] = entry
	m.mu.Unlock()

	if existing != nil {
		existing.cancel()
	}

	go m.superviseRoute(supCtx, entry, prevStopping, initialReady, configPath, cfgBytes)
	return waitRouteReady(ctx, initialReady)
}

func waitRouteReady(ctx context.Context, rs *readyState) error {
	select {
	case <-rs.ch:
		return rs.err
	case <-ctx.Done():
		return fmt.Errorf("waiting for SV2 translation bridge startup: %w", ctx.Err())
	}
}

func (m *Manager) superviseRoute(supCtx context.Context, entry, prevStopping *activeRoute, rs *readyState, configPath string, cfgBytes []byte) {
	defer close(entry.stopped)
	defer func() {
		rs.finish(errors.New("SV2 translation bridge supervisor stopped"))
	}()
	defer func() {
		m.mu.Lock()
		if m.active[entry.route.ListenPort] == entry {
			delete(m.active, entry.route.ListenPort)
		}
		if m.stopping[entry.route.ListenPort] == entry {
			delete(m.stopping, entry.route.ListenPort)
		}
		m.mu.Unlock()
	}()

	// Wait for any previous supervisor on the same port (e.g., idle shutdown or
	// checksum replacement) to release the TCP listener before probing/starting.
	if prevStopping != nil {
		select {
		case <-prevStopping.stopped:
		case <-supCtx.Done():
			rs.finish(supCtx.Err())
			return
		}
	}

	startWaiter := func(waitFn func() error) <-chan error {
		ch := make(chan error, 1)
		go func() {
			ch <- waitFn()
			close(ch)
		}()
		return ch
	}

	launch := func() (func(), <-chan error, error) {
		if err := m.checkPortAvailable(entry.route.ListenPort); err != nil {
			return nil, nil, err
		}
		wait, stopFn, err := m.starter(m.binaryPath, configPath)
		if err != nil {
			return nil, nil, fmt.Errorf("start translator_sv2 on port %d: %w", entry.route.ListenPort, err)
		}
		exitCh := startWaiter(wait)
		if readyErr := m.waitUntilListening(supCtx, entry.route.ListenPort, exitCh); readyErr != nil {
			if stopFn != nil {
				stopFn()
			}
			<-exitCh
			return nil, nil, readyErr
		}
		return stopFn, exitCh, nil
	}

	stop, exitCh, err := launch()
	wasLive := err == nil
	if err != nil {
		if !isAddrNotAvailable(err) {
			rs.finish(err)
			return
		}
		// In HA VIP mode, the first reconciliation can run before keepalived
		// assigns the virtual IP (EADDRNOTAVAIL). Retry startup with bounded
		// backoff instead of exiting the supervisor and waiting for the next
		// 30-second reconciliation tick.
		maxBackoff := m.restartDelay
		if maxBackoff <= 0 {
			maxBackoff = restartBackoff
		}
		backoff := min(initialStartupRetryWait, maxBackoff)
		startupDeadline := time.NewTimer(m.cfg.StartTimeout)
		deadlineExpired := false
		for err != nil && isAddrNotAvailable(err) && !deadlineExpired {
			slog.Info("waiting for SV2 translator listen address to become available", "address", m.listenAddress, "port", entry.route.ListenPort, "backoff", backoff)
			retryTimer := time.NewTimer(backoff)
			select {
			case <-supCtx.Done():
				retryTimer.Stop()
				startupDeadline.Stop()
				rs.finish(supCtx.Err())
				return
			case <-startupDeadline.C:
				retryTimer.Stop()
				deadlineExpired = true
			case <-retryTimer.C:
			}
			if deadlineExpired {
				break
			}
			if writeErr := writeConfigAtomically(m.dataDir, configPath, cfgBytes, entry.checksum); writeErr != nil {
				err = writeErr
				break
			}
			stop, exitCh, err = launch()
			backoff = min(backoff*2, maxBackoff)
		}
		startupDeadline.Stop()
		if err == nil {
			rs.finish(nil)
			wasLive = true
		} else {
			rs.finish(err)
			if !isAddrNotAvailable(err) {
				return
			}
			// Keep supervising in the background with bounded backoff so the route
			// binds promptly even if VIP assignment exceeds StartTimeout.
			wasLive = false
		}
	} else {
		rs.finish(nil)
	}

	for {
		if wasLive {
			select {
			case <-supCtx.Done():
				if stop != nil {
					stop()
				}
				<-exitCh
				return
			case exitErr := <-exitCh:
				if supCtx.Err() != nil {
					return
				}
				slog.Warn("translator_sv2 exited unexpectedly; restarting", "port", entry.route.ListenPort, "error", exitErr)
				// Invalidate cached readiness immediately so EnsureRoute cannot
				// return stale success while the route is down.
				rs = newReadyState()
				m.mu.Lock()
				entry.readyState = rs
				m.mu.Unlock()
				wasLive = false
			}
		}

		timer := time.NewTimer(m.restartDelay)
		select {
		case <-supCtx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}

		// When retrying after a previously failed restart, publish a fresh
		// pending readyState for the new attempt.
		select {
		case <-rs.ch:
			rs = newReadyState()
			m.mu.Lock()
			entry.readyState = rs
			m.mu.Unlock()
		default:
		}

		// Ensure the route config file still exists on disk before restarting.
		if writeErr := writeConfigAtomically(m.dataDir, configPath, cfgBytes, entry.checksum); writeErr != nil {
			slog.Warn("failed to rewrite translator_sv2 config before restart", "port", entry.route.ListenPort, "error", writeErr)
			stop = nil
			rs.finish(writeErr)
			continue
		}

		nextStop, nextExitCh, restartErr := launch()
		if restartErr != nil {
			slog.Warn("failed to restart translator_sv2", "port", entry.route.ListenPort, "error", restartErr)
			stop = nil
			rs.finish(restartErr)
			continue
		}
		stop, exitCh = nextStop, nextExitCh
		rs.finish(nil)
		wasLive = true
	}
}

func (m *Manager) checkPortAvailable(port int32) error {
	addr := net.JoinHostPort(m.listenAddress, strconv.Itoa(int(port)))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("SV2 translator port %d on %s is already in use or unavailable: %w", port, m.listenAddress, err)
	}
	_ = ln.Close()
	return nil
}

func isAddrInUse(err error) bool {
	return err != nil && errors.Is(err, syscall.EADDRINUSE)
}

func isAddrNotAvailable(err error) bool {
	return err != nil && errors.Is(err, syscall.EADDRNOTAVAIL)
}

func routeExitedDuringStartupErr(port int32, exitErr error) error {
	if exitErr != nil {
		return fmt.Errorf("Stratum V2 translation bridge on port %d exited during startup: %w", port, exitErr)
	}
	return fmt.Errorf("Stratum V2 translation bridge on port %d exited before listening", port)
}

func (m *Manager) waitUntilListening(supCtx context.Context, port int32, exitCh <-chan error) error {
	deadline := time.NewTimer(m.cfg.StartTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	probeHost := m.listenAddress
	switch probeHost {
	case "", "0.0.0.0":
		probeHost = "127.0.0.1"
	case "::":
		probeHost = "::1"
	}
	addr := net.JoinHostPort(probeHost, strconv.Itoa(int(port)))
	for {
		// Always check cancellation and process exit before probing so an
		// already-failed translator can never be masked by an unrelated listener.
		select {
		case <-supCtx.Done():
			return fmt.Errorf("SV2 translation bridge startup canceled: %w", supCtx.Err())
		case exitErr := <-exitCh:
			return routeExitedDuringStartupErr(port, exitErr)
		default:
		}
		conn, dialErr := net.DialTimeout("tcp", addr, pollInterval)
		if dialErr == nil {
			_ = conn.Close()
			// Confirm the started translator stays alive instead of exiting
			// (for example with EADDRINUSE) while an unrelated listener answered.
			confirm := time.NewTimer(startupConfirmWindow)
			select {
			case <-supCtx.Done():
				confirm.Stop()
				return fmt.Errorf("SV2 translation bridge startup canceled: %w", supCtx.Err())
			case exitErr := <-exitCh:
				confirm.Stop()
				return routeExitedDuringStartupErr(port, exitErr)
			case <-confirm.C:
				return nil
			}
		}
		select {
		case <-supCtx.Done():
			return fmt.Errorf("SV2 translation bridge startup canceled: %w", supCtx.Err())
		case exitErr := <-exitCh:
			return routeExitedDuringStartupErr(port, exitErr)
		case <-deadline.C:
			return fmt.Errorf("Stratum V2 translation bridge on port %d did not become ready within %s", port, m.cfg.StartTimeout)
		case <-ticker.C:
		}
	}
}

func (m *Manager) advertiseHostForMiner(minerIP string) (string, error) {
	if m.advertiseHost != "" {
		return m.advertiseHost, nil
	}
	listenIP := net.ParseIP(m.listenAddress)
	wantV4 := listenIP == nil || listenIP.To4() != nil

	trimmed := strings.Trim(strings.TrimSpace(minerIP), "[]")
	ip := net.ParseIP(trimmed)
	if len(m.autoAdvertiseNets) > 0 {
		if ip == nil {
			return "", fmt.Errorf("cannot auto-detect SV2 translator advertise host for miner %q; set SV2_TRANSLATOR_ADVERTISE_HOST to a host address reachable by the miner", minerIP)
		}
		if !ip.IsLoopback() && !ipInSubnets(ip, m.autoAdvertiseNets) {
			return "", fmt.Errorf("miner %q is outside auto-advertised subnets (%s); set SV2_TRANSLATOR_ADVERTISE_HOST to a host address reachable by the miner", minerIP, m.cfg.AutoAdvertiseSubnets)
		}
	}
	if ip != nil {
		if (ip.To4() != nil) != wantV4 {
			return "", fmt.Errorf("miner address %q address family does not match SV2 translator listen address %q", minerIP, m.listenAddress)
		}
		if ip.IsLoopback() {
			if wantV4 {
				return "127.0.0.1", nil
			}
			return "::1", nil
		}
		conn, err := net.Dial("udp", net.JoinHostPort(ip.String(), "80"))
		if err == nil {
			localAddr, ok := conn.LocalAddr().(*net.UDPAddr)
			_ = conn.Close()
			if ok && localAddr.IP != nil && !localAddr.IP.IsUnspecified() && (localAddr.IP.To4() != nil) == wantV4 {
				return localAddr.IP.String(), nil
			}
		}
	}
	info, err := networking.GetLocalNetworkInfo()
	if err != nil {
		return "", fmt.Errorf("auto-detect SV2 translator advertise address: %w", err)
	}
	if wantV4 {
		if info.LocalIP != "" {
			return info.LocalIP, nil
		}
		return "", fmt.Errorf("auto-detect SV2 translator advertise address: no usable IPv4 address for listen address %q", m.listenAddress)
	}
	if info.LocalIPv6 != "" {
		return info.LocalIPv6, nil
	}
	return "", fmt.Errorf("auto-detect SV2 translator advertise address: no usable IPv6 address for listen address %q", m.listenAddress)
}

func parseAutoAdvertiseSubnets(raw string) ([]*net.IPNet, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var nets []*net.IPNet
	for part := range strings.SplitSeq(raw, ",") {
		cidr := strings.TrimSpace(part)
		if cidr == "" {
			continue
		}
		_, ipNet, err := net.ParseCIDR(cidr)
		if err != nil {
			return nil, fmt.Errorf("invalid SV2_TRANSLATOR_AUTO_ADVERTISE_SUBNETS entry %q: %w", cidr, err)
		}
		nets = append(nets, ipNet)
	}
	return nets, nil
}

func ipInSubnets(ip net.IP, nets []*net.IPNet) bool {
	for _, n := range nets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func (m *Manager) configPath(listenPort int32) string {
	return filepath.Join(m.dataDir, fmt.Sprintf("route-%d.toml", listenPort))
}

func renderConfig(route Route, listenAddress string) ([]byte, error) {
	if route.ListenPort < 1 || route.ListenPort > 65535 {
		return nil, fmt.Errorf("invalid SV2 translator listen port %d", route.ListenPort)
	}
	if listenAddress == "" {
		listenAddress = defaultListenAddress
	}
	u, err := url.Parse(route.UpstreamURL)
	if err != nil {
		return nil, fmt.Errorf("parse SV2 pool URL: %w", err)
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || port == 0 {
		return nil, fmt.Errorf("SV2 pool URL %q has an invalid port", route.UpstreamURL)
	}
	authorityKey, err := sv2.CanonicalAuthorityPublicKeyFromURL(route.UpstreamURL)
	if err != nil {
		return nil, fmt.Errorf("normalize SV2 authority key: %w", err)
	}
	downstreamAddr, err := tomlString(listenAddress)
	if err != nil {
		return nil, err
	}
	address, err := tomlString(u.Hostname())
	if err != nil {
		return nil, err
	}
	authority, err := tomlString(authorityKey)
	if err != nil {
		return nil, err
	}
	identity, err := tomlString(route.Username)
	if err != nil {
		return nil, err
	}

	aggregateChannels := shouldAggregateChannels(u.Hostname(), authorityKey)

	config := fmt.Sprintf(`# Generated by Proto Fleet. Managed automatically.
downstream_address = %s
downstream_port = %d
max_supported_version = 2
min_supported_version = 2
downstream_extranonce2_size = 4
verify_payout = false
aggregate_channels = %t
supported_extensions = [0x0002]
required_extensions = []

[downstream_difficulty_config]
min_individual_miner_hashrate = 500_000_000_000.0
shares_per_minute = 6.0
enable_vardiff = true
job_keepalive_interval_secs = 60

[[upstreams]]
address = %s
port = %d
authority_pubkey = %s
user_identity = %s
`, downstreamAddr, route.ListenPort, aggregateChannels, address, port, authority, identity)
	return []byte(config), nil
}

func shouldAggregateChannels(hostname, authorityKey string) bool {
	return strings.EqualFold(strings.TrimSpace(hostname), braiinsPoolAddress) &&
		authorityKey == braiinsPoolAuthorityKey
}

func tomlString(value string) (string, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("encode translator config string: %w", err)
	}
	return string(encoded), nil
}

func configChecksum(config []byte) string {
	sum := sha256.Sum256(config)
	return hex.EncodeToString(sum[:])
}

func writeConfigAtomically(dir, targetPath string, content []byte, checksum string) error {
	existing, err := os.ReadFile(targetPath)
	if err == nil && configChecksum(existing) == checksum {
		return nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read translator config: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".route-*.toml")
	if err != nil {
		return fmt.Errorf("create temporary translator config: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()

	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write translator config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close translator config: %w", err)
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return fmt.Errorf("publish translator config: %w", err)
	}
	return nil
}

func formatLocalURL(host string, port int32) string {
	return "stratum+tcp://" + net.JoinHostPort(host, strconv.Itoa(int(port)))
}

func normalizeHost(raw string) (string, error) {
	host := strings.Trim(strings.TrimSpace(raw), "[]")
	if host == "" {
		return "", errors.New("SV2 translator advertise host cannot be empty")
	}
	if strings.ContainsAny(host, "/?#[] \t\r\n") || (strings.Contains(host, ":") && net.ParseIP(host) == nil) {
		return "", fmt.Errorf("SV2 translator advertise host %q is invalid", raw)
	}
	return host, nil
}

var allowedTranslatorEnvKeys = []string{
	"HOME",
	"TMPDIR",
	"SSL_CERT_FILE",
	"SSL_CERT_DIR",
	"RUST_LOG",
	"RUST_BACKTRACE",
}

func translatorProcessEnv(lookup func(string) (string, bool)) []string {
	pathVal, ok := lookup("PATH")
	if !ok || strings.TrimSpace(pathVal) == "" {
		pathVal = defaultProcessPath
	}
	env := make([]string, 0, 1+len(allowedTranslatorEnvKeys))
	env = append(env, "PATH="+pathVal)
	for _, key := range allowedTranslatorEnvKeys {
		if val, exists := lookup(key); exists && val != "" {
			env = append(env, key+"="+val)
		}
	}
	return env
}

func execProcessStarter(binaryPath, configPath string) (func() error, func(), error) {
	cmd := exec.Command(binaryPath, "-c", configPath)
	cmd.Env = translatorProcessEnv(os.LookupEnv)
	if err := cmd.Start(); err != nil {
		return nil, nil, fmt.Errorf("exec %s: %w", binaryPath, err)
	}
	done := make(chan struct{})
	var waitErr error
	go func() {
		if err := cmd.Wait(); err != nil {
			waitErr = fmt.Errorf("translator_sv2 exited: %w", err)
		}
		close(done)
	}()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			if cmd.Process == nil {
				return
			}
			_ = cmd.Process.Signal(syscall.SIGTERM)
			timer := time.NewTimer(stopGracePeriod)
			defer timer.Stop()
			select {
			case <-done:
			case <-timer.C:
				_ = cmd.Process.Kill()
				<-done
			}
		})
	}
	wait := func() error {
		<-done
		return waitErr
	}
	return wait, stop, nil
}
