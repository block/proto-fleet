package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	_ "net/http/pprof" // #nosec G108 -- pprof endpoint intentionally exposed for debugging
	"os"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"

	"github.com/block/proto-fleet/server/generated/grpc/poolconfigurations/v1/poolconfigurationsv1connect"
	"github.com/block/proto-fleet/server/internal/domain/poolapplications"
	poolconfigurationsDomain "github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	poolconfigurationsHandler "github.com/block/proto-fleet/server/internal/handlers/poolconfigurations"

	frigateupdatev1connect "github.com/block/proto-fleet/server/generated/grpc/frigateupdate/v1/frigateupdatev1connect"
	mininggroupsv1connect "github.com/block/proto-fleet/server/generated/grpc/mininggroups/v1/mininggroupsv1connect"
	frigateReleaseDomain "github.com/block/proto-fleet/server/internal/domain/frigaterelease"
	frigateUpdateDomain "github.com/block/proto-fleet/server/internal/domain/frigateupdate"
	mininggroupsDomain "github.com/block/proto-fleet/server/internal/domain/mininggroups"
	frigateUpdateHandler "github.com/block/proto-fleet/server/internal/handlers/frigateupdate"
	mininggroupsHandler "github.com/block/proto-fleet/server/internal/handlers/mininggroups"

	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/domain/ipscanner"
	marketdataDomain "github.com/block/proto-fleet/server/internal/domain/marketdata"
	"github.com/block/proto-fleet/server/internal/domain/miner"
	"github.com/block/proto-fleet/server/internal/domain/miner/models"
	"github.com/block/proto-fleet/server/internal/domain/plugins"
	sessionDomain "github.com/block/proto-fleet/server/internal/domain/session"

	"github.com/block/proto-fleet/server/internal/infrastructure/files"

	"github.com/block/proto-fleet/server/internal/handlers/health"

	"github.com/block/proto-fleet/server/internal/infrastructure/queue"
	"github.com/block/proto-fleet/server/internal/infrastructure/sv2translator"
	"github.com/block/proto-fleet/server/internal/infrastructure/sysmon"
	"github.com/block/proto-fleet/server/internal/infrastructure/timescaledb"

	"connectrpc.com/connect"
	"connectrpc.com/grpcreflect"
	"connectrpc.com/validate"
	"github.com/alecthomas/kong"
	"github.com/block/proto-fleet/server/internal/infrastructure/encrypt"
	fleet_telemetry "github.com/block/proto-fleet/server/internal/infrastructure/fleet-telemetry"
	"github.com/block/proto-fleet/server/internal/infrastructure/logging"
	"github.com/block/proto-fleet/server/internal/infrastructure/metrics"
	"github.com/block/proto-fleet/server/internal/infrastructure/runtimemetrics"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"

	"github.com/block/proto-fleet/server/generated/grpc/activity/v1/activityv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/alerts/v1/alertsv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/apikey/v1/apikeyv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/auth/v1/authv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/authz/v1/authzv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/buildings/v1/buildingsv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/collection/v1/collectionv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/containers/v1/containersv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/curtailment/v1/curtailmentv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/device_set/v1/device_setv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/devicewrite/v1/devicewritev1connect"
	"github.com/block/proto-fleet/server/generated/grpc/errors/v1/errorsv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/fleetinventory/v1/fleetinventoryv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/fleetmanagement/v1/fleetmanagementv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/fleetnodeadmin/v1/fleetnodeadminv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1/fleetnodegatewayv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/foremanimport/v1/foremanimportv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/hosted/v1/hostedv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/infrastructure/v1/infrastructurev1connect"
	"github.com/block/proto-fleet/server/generated/grpc/instance/v1/instancev1connect"
	"github.com/block/proto-fleet/server/generated/grpc/inventory/v1/inventoryv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/invitation/v1/invitationv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/maintenance/v1/maintenancev1connect"
	"github.com/block/proto-fleet/server/generated/grpc/marketdata/v1/marketdatav1connect"
	"github.com/block/proto-fleet/server/generated/grpc/minercommand/v1/minercommandv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/networkinfo/v1/networkinfov1connect"
	"github.com/block/proto-fleet/server/generated/grpc/onboarding/v1/onboardingv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/pairing/v1/pairingv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/rollout/v1/rolloutv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/schedule/v1/schedulev1connect"
	"github.com/block/proto-fleet/server/generated/grpc/serverlog/v1/serverlogv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/sitemap/v1/sitemapv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/sites/v1/sitesv1connect"
	"github.com/block/proto-fleet/server/generated/grpc/telemetry/v1/telemetryv1connect"
	activityDomain "github.com/block/proto-fleet/server/internal/domain/activity"
	alertsDomain "github.com/block/proto-fleet/server/internal/domain/alerts"
	apikeyDomain "github.com/block/proto-fleet/server/internal/domain/apikey"
	authDomain "github.com/block/proto-fleet/server/internal/domain/auth"
	buildingsDomain "github.com/block/proto-fleet/server/internal/domain/buildings"
	collectionDomain "github.com/block/proto-fleet/server/internal/domain/collection"
	commandDomain "github.com/block/proto-fleet/server/internal/domain/command"
	containersDomain "github.com/block/proto-fleet/server/internal/domain/containers"
	curtailmentDomain "github.com/block/proto-fleet/server/internal/domain/curtailment"
	"github.com/block/proto-fleet/server/internal/domain/curtailment/mqttingest"
	curtailmentReconciler "github.com/block/proto-fleet/server/internal/domain/curtailment/reconciler"
	"github.com/block/proto-fleet/server/internal/domain/deviceresolver"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/block/proto-fleet/server/internal/domain/diagnostics"
	fleetInventoryDomain "github.com/block/proto-fleet/server/internal/domain/fleetinventory"
	fleetmanagementDomain "github.com/block/proto-fleet/server/internal/domain/fleetmanagement"
	fleetnodeauth "github.com/block/proto-fleet/server/internal/domain/fleetnode/auth"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/control"
	fleetnodediscovery "github.com/block/proto-fleet/server/internal/domain/fleetnode/discovery"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/enrollment"
	fleetnodeha "github.com/block/proto-fleet/server/internal/domain/fleetnode/ha"
	fleetnodepairing "github.com/block/proto-fleet/server/internal/domain/fleetnode/pairing"
	fleetnoderecovery "github.com/block/proto-fleet/server/internal/domain/fleetnode/recovery"
	"github.com/block/proto-fleet/server/internal/domain/fleetoptions"
	foremanImportDomain "github.com/block/proto-fleet/server/internal/domain/foremanimport"
	hostedaccountsDomain "github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	infrastructureDomain "github.com/block/proto-fleet/server/internal/domain/infrastructure"
	inventoryDomain "github.com/block/proto-fleet/server/internal/domain/inventory"
	maintenanceDomain "github.com/block/proto-fleet/server/internal/domain/maintenance"
	onboardingDomain "github.com/block/proto-fleet/server/internal/domain/onboarding"
	pairingDomain "github.com/block/proto-fleet/server/internal/domain/pairing"
	poolsDomain "github.com/block/proto-fleet/server/internal/domain/pools"
	rolloutDomain "github.com/block/proto-fleet/server/internal/domain/rollout"
	scheduleDomain "github.com/block/proto-fleet/server/internal/domain/schedule"
	sitemapDomain "github.com/block/proto-fleet/server/internal/domain/sitemap"
	sitesDomain "github.com/block/proto-fleet/server/internal/domain/sites"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	"github.com/block/proto-fleet/server/internal/domain/telemetry"
	"github.com/block/proto-fleet/server/internal/domain/telemetry/scheduler"
	updatesDomain "github.com/block/proto-fleet/server/internal/domain/updates"
	"github.com/block/proto-fleet/server/internal/ha"
	"github.com/block/proto-fleet/server/internal/ha/deployment"
	"github.com/block/proto-fleet/server/internal/ha/readiness"
	activityHandler "github.com/block/proto-fleet/server/internal/handlers/activity"
	"github.com/block/proto-fleet/server/internal/handlers/alertmanagerwebhook"
	alertsHandler "github.com/block/proto-fleet/server/internal/handlers/alerts"
	apikeyHandler "github.com/block/proto-fleet/server/internal/handlers/apikey"
	"github.com/block/proto-fleet/server/internal/handlers/auth"
	authzHandler "github.com/block/proto-fleet/server/internal/handlers/authz"
	buildingsHandler "github.com/block/proto-fleet/server/internal/handlers/buildings"
	collectionHandler "github.com/block/proto-fleet/server/internal/handlers/collection"
	"github.com/block/proto-fleet/server/internal/handlers/command"
	containersHandler "github.com/block/proto-fleet/server/internal/handlers/containers"
	curtailmentHandler "github.com/block/proto-fleet/server/internal/handlers/curtailment"
	devicesetHandler "github.com/block/proto-fleet/server/internal/handlers/deviceset"
	recoveryHandler "github.com/block/proto-fleet/server/internal/handlers/devicewrite"
	errorqueryHandler "github.com/block/proto-fleet/server/internal/handlers/errorquery"
	firmwareHandler "github.com/block/proto-fleet/server/internal/handlers/firmware"
	fleetInventoryHandler "github.com/block/proto-fleet/server/internal/handlers/fleetinventory"
	"github.com/block/proto-fleet/server/internal/handlers/fleetmanagement"
	"github.com/block/proto-fleet/server/internal/handlers/fleetnode/admin"
	"github.com/block/proto-fleet/server/internal/handlers/fleetnode/gateway"
	foremanImportHandler "github.com/block/proto-fleet/server/internal/handlers/foremanimport"
	hostedaccountsHandler "github.com/block/proto-fleet/server/internal/handlers/hostedaccounts"
	infrastructureHandler "github.com/block/proto-fleet/server/internal/handlers/infrastructure"
	"github.com/block/proto-fleet/server/internal/handlers/interceptors"
	inventoryHandler "github.com/block/proto-fleet/server/internal/handlers/inventory"
	invitationHandler "github.com/block/proto-fleet/server/internal/handlers/invitation"
	maintenanceHandler "github.com/block/proto-fleet/server/internal/handlers/maintenance"
	marketdataHandler "github.com/block/proto-fleet/server/internal/handlers/marketdata"
	"github.com/block/proto-fleet/server/internal/handlers/middleware"
	minerProxyHandler "github.com/block/proto-fleet/server/internal/handlers/minerproxy"
	"github.com/block/proto-fleet/server/internal/handlers/networkinfo"
	"github.com/block/proto-fleet/server/internal/handlers/onboarding"
	"github.com/block/proto-fleet/server/internal/handlers/pairing"
	rolloutHandler "github.com/block/proto-fleet/server/internal/handlers/rollout"
	scheduleHandler "github.com/block/proto-fleet/server/internal/handlers/schedule"
	serverlogHandler "github.com/block/proto-fleet/server/internal/handlers/serverlog"
	sitemapHandler "github.com/block/proto-fleet/server/internal/handlers/sitemap"
	sitesHandler "github.com/block/proto-fleet/server/internal/handlers/sites"
	telemetryHandler "github.com/block/proto-fleet/server/internal/handlers/telemetry"
	updatesHandler "github.com/block/proto-fleet/server/internal/handlers/updates"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	"github.com/block/proto-fleet/server/internal/infrastructure/mqttclient"
	"github.com/block/proto-fleet/server/internal/infrastructure/server"
	"github.com/block/proto-fleet/server/internal/runtimejobs"
)

const shutdownTimeout = 10 * time.Second

// Matches the updater's API stop grace; a timed-out drain still blocks HA
// lease release.
const pendingUnpairsStopTimeout = 3 * time.Second

// version is overwritten at release build time via -ldflags "-X main.version=<tag>".
var version = "dev"

func main() {
	cli := &fleetdCLI{}
	parser := kong.Must(
		cli,
		kong.Name("fleetd"),
		kong.Configuration(fleetdYAMLLoader, "/etc/fleetd/config.yaml"),
		kong.BindTo(context.Background(), (*context.Context)(nil)),
	)
	kctx, err := parser.Parse(normalizeFleetdArgs(os.Args[1:]))
	parser.FatalIfErrorf(err)

	// Kong applies flag defaults tree-wide, so for non-server commands
	// cli.Server.Log carries the compiled defaults (info level, 1000 buffer).
	logging.InitLogger(cli.Server.Log)

	if err := kctx.Run(); err != nil {
		slog.Error(fmt.Sprintf("%+v", err))
		os.Exit(1)
	}
}

// normalizeFleetdArgs preserves the pre-command CLI contract. Kong's default
// subcommand handles an empty invocation, but flags must be routed explicitly.
func normalizeFleetdArgs(args []string) []string {
	if len(args) == 0 {
		return args
	}
	for _, path := range fleetdCommandPaths {
		if args[0] == strings.Fields(path)[0] {
			return args
		}
	}
	return append([]string{"server"}, args...)
}

// reflectEnabledServices lists the gRPC services exposed via the
// reflection endpoint. Policy: every authenticated service is
// reflected so SDK + tooling can discover them. The auth interceptor
// chain is the security boundary; reflection itself just exposes
// service shape (no business data), so the inclusion list is "all
// services" rather than a curated subset.
var reflectEnabledServices = []string{
	mininggroupsv1connect.MiningGroupServiceName,
	frigateupdatev1connect.FrigateUpdateServiceName,
	marketdatav1connect.MarketDataServiceName,
	hostedv1connect.HostedAccountServiceName,
	invitationv1connect.InvitationServiceName,
	pairingv1connect.PairingServiceName,
	telemetryv1connect.TelemetryServiceName,
	fleetnodegatewayv1connect.FleetNodeGatewayServiceName,
	sitesv1connect.SiteServiceName,
	buildingsv1connect.BuildingServiceName,
	containersv1connect.ContainerServiceName,
	fleetinventoryv1connect.FleetInventoryServiceName,
	infrastructurev1connect.InfrastructureServiceName,
	sitemapv1connect.SiteMapServiceName,
	curtailmentv1connect.CurtailmentServiceName,
	device_setv1connect.DeviceSetServiceName,
	instancev1connect.InstanceUpdateServiceName,
	maintenancev1connect.MaintenanceServiceName,
	inventoryv1connect.InventoryServiceName,
	rolloutv1connect.RolloutServiceName,
}

func start(config *Config) (result error) {
	if err := config.MinerProxy.Validate(); err != nil {
		return err
	}
	clientIP, err := middleware.NewClientIPMiddleware(config.HTTP.TrustedProxyCIDRs)
	if err != nil {
		return err
	}
	marketDataSvc, err := marketdataDomain.NewService(config.MarketData, marketdataDomain.NewHTTPProvider(config.MarketData))
	if err != nil {
		return fmt.Errorf("configure market data: %w", err)
	}
	if err := config.HA.Validate(); err != nil {
		return fmt.Errorf("invalid HA configuration: %w", err)
	}
	if err := validateHAHTTPAddress(*config); err != nil {
		return err
	}
	if config.HA.Enabled {
		if err := config.DB.ValidateHA(); err != nil {
			return fmt.Errorf("invalid HA database configuration: %w", err)
		}
	}
	// Construct one configured registry before starting services. The CRUD
	// service uses it now; the Phase 5 reconciler will share this same instance.
	infrastructureDriverRegistry, err := infrastructureDomain.NewConfiguredDriverRegistry(config.Infrastructure)
	if err != nil {
		return fmt.Errorf("configure infrastructure drivers: %w", err)
	}

	shutdownTracer, err := fleet_telemetry.Setup(context.Background(), version, config.FleetTelemetry)
	if err != nil {
		return fmt.Errorf("setup fleet telemetry: %w", err)
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := shutdownTracer(shutdownCtx); err != nil {
			slog.Error("Failed to shutdown tracer", "error", err)
		}
	}()

	runtimeMetrics, err := runtimemetrics.Start(config.RuntimeMetrics)
	if err != nil {
		return fmt.Errorf("start runtime metrics: %w", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := runtimeMetrics.Shutdown(ctx); err != nil {
			slog.Error("runtime metrics shutdown failed", "error", err)
		}
	}()
	observeConnect, err := runtimeMetrics.ConnectionObserver("application")
	if err != nil {
		return fmt.Errorf("observe database connections: %w", err)
	}
	conn, err := db.ConnectAndMigrateObserved(&config.DB, observeConnect)
	if err != nil {
		return err
	}
	if err := runtimeMetrics.ObservePool("application", conn.Stats); err != nil {
		return fmt.Errorf("observe database pool: %w", err)
	}

	metricsProvider, err := metrics.Setup(context.Background(), version, config.Metrics, conn)
	if err != nil {
		return fmt.Errorf("setup metrics provider: %w", err)
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := metricsProvider.Shutdown(shutdownCtx); err != nil {
			slog.Error("Failed to shutdown metrics provider", "error", err)
		}
	}()

	// Fail fast rather than warn: this state is only reachable through
	// contradictory hand-edited env (run-fleet.sh already couples the flags),
	// and continuing would leave provisioned heartbeat rules firing forever
	// with no collector and no webhook receiver to deliver them.
	if config.SystemMonitoring.Enabled && !metricsProvider.Enabled() {
		return errors.New("FLEET_SYSTEM_MONITORING_ENABLED requires FLEET_ALERTS_ENABLED (the metrics writer feeds the system-monitoring rules)")
	}

	// Cap the reconcile at 60s. The advisory lock inside Reconcile makes
	// concurrent boots serialize, so a non-winner during a rolling
	// deploy waits for the winner to commit; without a deadline a stuck
	// reconcile would block boot forever. 60s is generous for the work
	// (catalog upsert + 3 role rows per active org) and short enough
	// that a stuck instance crashes loud rather than hanging silently.
	reconcileCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := authz.Reconcile(reconcileCtx, conn); err != nil {
		return fmt.Errorf("reconcile built-in roles: %w", err)
	}

	permissionResolver := authz.NewPermissionResolver(conn)

	transactor := sqlstores.NewSQLTransactor(conn)

	encryptSvc, err := encrypt.NewService(&config.Encrypt)
	if err != nil {
		return err
	}

	userStore := sqlstores.NewSQLUserStore(conn)
	deviceStore := sqlstores.NewSQLDeviceStore(conn).
		WithStatusFreshnessThreshold(config.Diagnostics.CloserStalenessThreshold)
	collectionStore := sqlstores.NewSQLCollectionStore(conn, config.TimescaleDB.MaxAge)
	activityStore := sqlstores.NewSQLActivityStore(conn)
	notificationHistoryStore := sqlstores.NewSQLNotificationHistoryStore(conn)

	activitySvc := activityDomain.NewService(activityStore)
	inventoryStore := sqlstores.NewSQLInventoryStore(conn)
	maintenanceStore := sqlstores.NewSQLMaintenanceStore(conn)
	inventorySvc := inventoryDomain.NewService(inventoryStore, transactor, activitySvc)
	maintenanceSvc := maintenanceDomain.NewService(maintenanceStore, maintenanceStore, inventoryStore, transactor, activitySvc)

	apiKeyStore := sqlstores.NewSQLApiKeyStore(conn)
	apiKeySvc := apikeyDomain.NewService(apiKeyStore, activitySvc)

	fleetNodeEnrollmentStore := sqlstores.NewSQLFleetNodeEnrollmentStore(conn)
	fleetNodeEnrollmentSvc := enrollment.NewService(fleetNodeEnrollmentStore, apiKeySvc, transactor, activitySvc)
	fleetNodePairingStore := sqlstores.NewSQLFleetNodePairingStore(conn)
	fleetNodePairingSvc := fleetnodepairing.NewService(fleetNodePairingStore, fleetNodeEnrollmentStore, transactor)
	dispatchObserver, err := runtimeMetrics.DispatchObserver()
	if err != nil {
		return fmt.Errorf("initialize dispatch metrics: %w", err)
	}
	nodeMetrics, err := runtimeMetrics.NewNodeMetrics()
	if err != nil {
		return fmt.Errorf("initialize node metrics: %w", err)
	}
	fleetNodeControlRegistry := control.NewRegistry().WithDispatchObserver(dispatchObserver).WithProtocolObserver(nodeMetrics.ProtocolCheck)

	if err := runtimeMetrics.ObserveNodeConnections(fleetNodeControlRegistry.ConnectionCount); err != nil {
		return fmt.Errorf("observe node connections: %w", err)
	}
	fleetNodeEnrollmentSvc.WithControlStreamInvalidator(fleetNodeControlRegistry.RevokeSession)
	apiKeySvc.WithControlStreamInvalidator(fleetNodeControlRegistry.RevokeSession)
	fleetNodeDiscoverySvc := fleetnodediscovery.NewService(fleetNodeControlRegistry, fleetNodeEnrollmentSvc)
	fleetNodeAuthStore := sqlstores.NewSQLFleetNodeAuthStore(conn)
	fleetNodeAuthSvc := fleetnodeauth.NewService(fleetNodeAuthStore, fleetNodeEnrollmentStore, apiKeySvc).WithOperationalMetrics(nodeMetrics)

	// Initialize session store and service
	sessionStore := sqlstores.NewSQLSessionStore(conn)
	sessionSvc := sessionDomain.NewServiceWithValidationFailureClassifier(
		config.Session,
		sessionStore,
		db.IsFailoverPostgresError,
	)

	// userStore implements both UserStore and UserManagementStore interfaces
	authSvc := authDomain.NewService(userStore, userStore, transactor, sessionSvc, activitySvc, permissionResolver)
	hostedaccountsSvc := hostedaccountsDomain.NewService(conn, maintenanceDomain.NewService(maintenanceStore, maintenanceStore, inventoryStore, transactor, nil))
	hostedInvitationsSvc := hostedaccountsDomain.NewInvitationService(hostedaccountsSvc, sessionSvc)
	teamInvitationsSvc := hostedaccountsDomain.NewTeamInvitationService(hostedaccountsSvc, sessionSvc)
	hostedKeysSvc := hostedaccountsDomain.NewKeyService(hostedaccountsSvc, apiKeySvc)
	hostedPoolsSvc := hostedaccountsDomain.NewPoolService(hostedaccountsSvc, encryptSvc, hostedKeysSvc, authSvc)

	identityStateCleanup := newBackgroundLoop(func(ctx context.Context) {
		cleanupInterval := sessionSvc.CleanupInterval()
		reportProgress := runtimejobs.TrackProgress(ctx, cleanupInterval)
		ticker := time.NewTicker(cleanupInterval)
		defer ticker.Stop()

		for {
			select {
			case <-ticker.C:
				if deleted, err := sessionSvc.CleanupExpired(ctx); err != nil {
					slog.Error("failed to cleanup expired sessions", "error", err)
				} else if deleted > 0 {
					slog.Debug("cleaned up expired sessions", "count", deleted)
				}
				if swept, err := fleetNodeEnrollmentSvc.SweepExpired(ctx); err != nil {
					slog.Error("failed to sweep expired fleet node enrollments", "error", err)
				} else if swept > 0 {
					slog.Debug("swept expired fleet node enrollments", "count", swept)
				}
				if challenges, sessions, err := fleetNodeAuthSvc.SweepExpired(ctx); err != nil {
					slog.Error("failed to sweep expired fleet node auth state", "error", err)
				} else if challenges > 0 || sessions > 0 {
					slog.Debug("swept expired fleet node auth state", "challenges", challenges, "sessions", sessions)
				}
				reportProgress()
			case <-ctx.Done():
				return
			}
		}
	})

	if err := config.Plugins.Validate(); err != nil {
		return fmt.Errorf("invalid plugin configuration: %w", err)
	}

	pluginManager := plugins.NewManager(&config.Plugins)
	pluginService := plugins.NewService(pluginManager)

	// Load plugins early in the startup process with timeout
	pluginLoadCtx, pluginLoadCancel := context.WithTimeout(context.Background(),
		time.Duration(config.Plugins.MaxStartupTimeSeconds)*time.Second)
	defer pluginLoadCancel()

	if err := pluginManager.LoadPlugins(pluginLoadCtx); err != nil {
		slog.Error("Failed to load plugins", "error", err)
		if config.Plugins.FailOnUnhealthy {
			return fmt.Errorf("failed to load plugins: %w", err)
		}
		// Continue startup even if plugins fail to load
	}

	if err := pluginService.ValidatePluginHealth(pluginLoadCtx); err != nil {
		if config.Plugins.FailOnUnhealthy {
			return fmt.Errorf("plugin health check failed: %w", err)
		}
		slog.Warn("Plugin health check failed, continuing startup", "error", err)
	}

	// TODO: Remove hard dependency on proto plugin once:
	// 1. Plugin health checks can detect and report plugin loading failures
	// 2. The system can gracefully handle missing plugins (disable features vs. fatal error)
	// 3. UI can show which plugin-based features are unavailable
	// For now, we require the proto plugin to be available for fleet functionality
	if !pluginManager.HasPluginForDriverName(models.DriverNameProto) {
		return fmt.Errorf("proto plugin is required but not loaded - ensure 'proto' plugin binary is in the plugins directory (check PLUGIN_DIR environment variable or default './plugins' directory)")
	}

	discoverer := pluginService.CreateDiscoverer()
	discoveredDeviceStore := sqlstores.NewSQLDiscoveredDeviceStore(conn)

	fleetNodePairingSvc.WithProvisioning(deviceStore, discoveredDeviceStore, fleetNodeControlRegistry)

	timescaledbService, err := timescaledb.NewTelemetryStore(conn, config.TimescaleDB)
	if err != nil {
		return err
	}
	scheduler := scheduler.NewScheduler(
		config.Scheduler,
		config.Telemetry.StalenessThreshold,
		config.Telemetry.FetchInterval,
	)

	filesService, err := files.NewService(config.Files)
	if err != nil {
		return err
	}
	runCommandArtifactSweep := func() {
		deleted, sweepErr := filesService.SweepExpiredCommandArtifacts(time.Now().UTC(), filesService.CommandArtifactRetentionTTL())
		if sweepErr != nil {
			slog.Error("failed to sweep expired command artifacts", "error", sweepErr)
			return
		}
		if deleted > 0 {
			slog.Debug("swept expired command artifacts", "count", deleted)
		}
	}
	commandArtifactCleanup := newBackgroundLoop(func(ctx context.Context) {
		cleanupInterval := filesService.CommandArtifactCleanupInterval()
		reportProgress := runtimejobs.TrackProgress(ctx, cleanupInterval)
		ticker := time.NewTicker(cleanupInterval)
		defer ticker.Stop()
		runCommandArtifactSweep()
		reportProgress()

		for {
			select {
			case <-ticker.C:
				runCommandArtifactSweep()
				reportProgress()
			case <-ctx.Done():
				return
			}
		}
	})
	minerService := miner.NewMinerService(conn, userStore, encryptSvc, filesService, pluginManager).
		WithCommandSender(fleetNodeControlRegistry)

	// Create diagnostics service for error polling and auto-closing stale errors
	errorStore := sqlstores.NewSQLErrorStore(conn, transactor)
	diagnosticsService := diagnostics.NewService(config.Diagnostics, errorStore, transactor).
		WithDeviceScopeResolver(deviceStore)

	// Shared per-org cache for ListMinerStateSnapshots option arrays
	// (models, firmware versions). The TTL is the primary freshness
	// mechanism; pairing and delete flows invalidate obvious add/remove
	// membership changes.
	fleetOptionsCache := fleetoptions.NewCache(fleetoptions.DefaultTTL, 1024)

	telemetryService := telemetry.NewTelemetryService(
		config.Telemetry,
		timescaledbService,
		minerService,
		scheduler,
		deviceStore,
		diagnosticsService,
	)
	telemetryService.WithMetricsEmitter(metricsProvider)
	fleetNodePairingSvc.WithTelemetryScheduler(telemetryService)

	pluginPairer := plugins.NewPairer(pluginManager, transactor, discoveredDeviceStore, deviceStore, encryptSvc)

	pairingSvc := pairingDomain.NewService(
		discoveredDeviceStore,
		deviceStore,
		transactor,
		encryptSvc,
		discoverer,
		pluginService,
		telemetryService,
		pluginPairer,
	)
	pairingSvc.WithMinerInvalidator(minerService.InvalidateMiner)
	pairingSvc.WithOptionsCache(fleetOptionsCache)
	fleetNodePairingSvc.WithMinerInvalidator(minerService.InvalidateMinerByID)
	fleetNodeEnrollmentSvc.WithMinerInvalidator(minerService.InvalidateMinerByID)
	fleetNodeEnrollmentSvc.WithTelemetryRemover(telemetryService.RemoveUnpairedDevices)
	fleetNodeHASvc := fleetnodeha.NewService(conn, transactor, fleetNodeControlRegistry, activitySvc, minerService.InvalidateMiner)
	fleetNodeEnrollmentSvc.WithHA(fleetNodeHASvc)

	// Initialize IP scanner service
	if config.NodeOnlyDiscovery {
		config.IPScanner.EnableServerScanning = false
	}
	ipScannerService := ipscanner.NewIPScannerService(
		config.IPScanner,
		deviceStore,
		discoveredDeviceStore,
		discoverer,
		pairingSvc,
		slog.Default(),
	)
	ipScannerService.WithFleetNodeRecovery(fleetnoderecovery.NewService(
		deviceStore,
		fleetNodeControlRegistry,
		minerService,
		metricsProvider,
		slog.Default(),
	))

	dbMessageQueue := queue.NewDatabaseMessageQueue(&config.Queue, conn)

	// Ensure plugin cleanup on shutdown
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(),
			time.Duration(config.Plugins.ShutdownTimeoutSeconds)*time.Second)
		defer cancel()
		if err := pluginService.Shutdown(shutdownCtx); err != nil {
			slog.Error("Failed to shutdown plugin service", "error", err)
		}
	}()

	executionService := commandDomain.NewExecutionService(&config.Command, conn, dbMessageQueue, encryptSvc, minerService, deviceStore, telemetryService, filesService)
	executionService.WithMetricsEmitter(metricsProvider)
	commandMetrics, err := runtimeMetrics.NewCommandMetrics()
	if err != nil {
		return fmt.Errorf("create command metrics: %w", err)
	}
	executionService.WithOperationalMetrics(commandMetrics)

	statusService := commandDomain.NewStatusService(conn, dbMessageQueue)
	commandSvc := commandDomain.NewService(&config.Command, conn, executionService, dbMessageQueue, statusService, encryptSvc, filesService, deviceStore, userStore, authSvc, telemetryService, pluginService, activitySvc)
	commandSvc.SetPluginCapabilitiesProvider(pluginService)
	commandSvc.SetCommandProtocolChecker(fleetNodeControlRegistry)
	// buildingStore is constructed below alongside siteStore; both are
	// needed for the parseFilter cross-org check on building_ids and
	// zone_keys. Hoist the construction so fleetMgmtSvc can depend on it.
	siteStore := sqlstores.NewSQLSiteStore(conn)
	buildingStore := sqlstores.NewSQLBuildingStore(conn)
	fleetMgmtSvc := fleetmanagementDomain.NewService(deviceStore, discoveredDeviceStore, telemetryService, minerService, pluginService, errorStore, collectionStore, buildingStore, nil, activitySvc)
	fleetMgmtSvc.WithMinerWebCapability(fleetNodeControlRegistry)
	fleetMgmtSvc.WithOptionsCache(fleetOptionsCache)
	// Filtered "select all" command dispatch resolves its MinerListFilter through
	// the fleetmanagement resolver; wire it now that fleetMgmtSvc exists (it
	// depends on commandSvc, so this can't be passed to NewService).
	commandSvc.SetDeviceIdentifierResolver(fleetMgmtSvc)
	onboardingSvc := onboardingDomain.NewService(deviceStore, db.NewFailoverResettingQuerier(db.NewRetryDB(conn)), userStore)
	poolsSvc := poolsDomain.NewService(config.Pools)
	scheduleStore := sqlstores.NewSQLScheduleStore(conn)
	scheduleSvc := scheduleDomain.NewService(scheduleStore, scheduleStore, scheduleStore, transactor, activitySvc)

	curtailmentStore := sqlstores.NewSQLCurtailmentStore(conn)
	infrastructureStore := sqlstores.NewSQLInfrastructureDeviceStore(conn)
	facilityFanController := curtailmentDomain.NewFacilityFanController(
		infrastructureStore,
		siteStore,
		infrastructureDriverRegistry,
		activitySvc,
		metricsProvider,
	)
	var curtailmentMetrics curtailmentDomain.Metrics = metricsProvider
	curtailmentSvc := curtailmentDomain.NewService(curtailmentStore,
		curtailmentDomain.WithServiceMetrics(curtailmentMetrics),
		curtailmentDomain.WithAuditLogger(activitySvc),
		curtailmentDomain.WithFacilityFanController(facilityFanController),
	)
	curtailmentResponseProfileSvc := curtailmentDomain.NewResponseProfileService(curtailmentStore)

	sitesSvc := sitesDomain.NewService(siteStore, buildingStore, collectionStore, deviceStore, telemetryService, transactor, activitySvc).WithContainerStats(db.NewFailoverResettingQuerier(db.NewRetryDB(conn)))
	buildingsSvc := buildingsDomain.NewService(buildingStore, siteStore, collectionStore, deviceStore, telemetryService, transactor, activitySvc)
	infrastructureSvc := infrastructureDomain.NewService(infrastructureStore, siteStore, infrastructureDriverRegistry, transactor, activitySvc)
	sitemapSvc := sitemapDomain.NewService(siteStore, buildingStore, collectionStore, deviceStore, fleetMgmtSvc, transactor, activitySvc)

	// Register the schedule-conflict preflight filter on commandSvc so every
	// caller (manual API, schedule processor, curtailment reconciler)
	// sees the same priority/manual-fallback semantics.
	commandSvc.RegisterFilter(commandDomain.NewScheduleConflictFilter(scheduleStore))
	commandSvc.RegisterFilter(commandDomain.NewScheduleContainerFilter(conn))
	// CurtailmentActiveFilter blocks non-curtailment commands on locked
	// devices; reconciler self-traffic bypasses via ActorCurtailment.
	commandSvc.RegisterFilter(commandDomain.NewCurtailmentActiveFilter(curtailmentStore))
	commandSvc.RegisterFilter(commandDomain.NewReleaseChannelFirmwareFilter(conn))

	scheduleProcessor := scheduleDomain.NewProcessor(scheduleStore, scheduleStore, collectionStore, deviceStore, commandSvc, activitySvc)

	rolloutQueries := sqlstores.NewSQLConnectionManager(conn)
	rolloutSvc := rolloutDomain.NewService(&rolloutQueries, transactor, commandSvc, filesService, activitySvc)
	filesService.SetFirmwareDeletionGuard(func() (files.FirmwareDeletionCheck, func(), error) {
		checkCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		check, release, err := rolloutDomain.PrepareFirmwareDeletion(checkCtx, conn)
		if err != nil {
			cancel()
			return nil, nil, err
		}
		return check, func() {
			release()
			cancel()
		}, nil
	})
	rolloutEnforcement := newBackgroundLoop(func(ctx context.Context) {
		const enforceInterval = 15 * time.Second
		reportProgress := runtimejobs.TrackProgress(ctx, enforceInterval)
		ticker := time.NewTicker(enforceInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				rolloutSvc.EnforceTick(ctx)
				reportProgress()
			case <-ctx.Done():
				return
			}
		}
	})

	curtailmentRec := curtailmentReconciler.New(
		config.Curtailment,
		curtailmentStore,
		commandSvc,
		curtailmentReconciler.WithMetrics(curtailmentMetrics),
		curtailmentReconciler.WithFacilityFanController(facilityFanController),
		curtailmentReconciler.WithFacilityFanAlertEmitter(metricsProvider),
		curtailmentReconciler.WithDispatchPermissionResolver(permissionResolver),
		// The confirmation fast path samples device metrics through the
		// telemetry service's read-only seam (shared worker pool, no
		// persistence side effects).
		curtailmentReconciler.WithConfirmationSampler(telemetryService),
	)

	mqttQueries, err := db.NewPreparedQuerier(context.Background(), conn)
	if err != nil {
		return fmt.Errorf("failed to prepare curtailment mqtt sql queries: %w", err)
	}
	defer func() {
		if err := mqttQueries.Close(); err != nil {
			slog.Error("failed to close curtailment mqtt prepared queries", "error", err)
		}
	}()

	mqttSettingsStore := mqttingest.NewSQLCSettingsStore(mqttQueries)
	curtailmentAutomationSvc, err := curtailmentDomain.NewAutomationService(curtailmentDomain.AutomationServiceConfig{
		Store:       curtailmentStore,
		Profiles:    curtailmentResponseProfileSvc,
		SourceStore: mqttSettingsStore,
		Curtailment: curtailmentSvc,
	})
	if err != nil {
		return fmt.Errorf("failed to initialize curtailment automation service: %w", err)
	}

	mqttSubscriber, err := mqttingest.NewSubscriber(mqttingest.Config{
		Store:          mqttingest.NewSQLCStore(mqttQueries),
		NewClient:      func() mqttingest.MQTTClient { return mqttclient.New() },
		Decryptor:      encryptSvc,
		Logger:         slog.Default(),
		SignalExecutor: curtailmentAutomationSvc,
	})
	if err != nil {
		return fmt.Errorf("failed to initialize curtailment mqtt subscriber: %w", err)
	}
	mqttConnectionTester, err := mqttingest.NewMQTTConnectionTester(mqttingest.ConnectionTesterConfig{
		NewClient: func() mqttingest.MQTTClient { return mqttclient.NewProbe() },
	})
	if err != nil {
		return fmt.Errorf("failed to initialize curtailment mqtt connection tester: %w", err)
	}
	mqttSettingsSvc, err := mqttingest.NewSettingsService(mqttingest.SettingsServiceConfig{
		Store:            mqttSettingsStore,
		Cipher:           encryptSvc,
		Runtime:          mqttSubscriber,
		ConnectionTester: mqttConnectionTester,
		RigConfigApplier: commandSvc,
		RigConfigStore:   mqttingest.NewSQLCRigConfigReconciliationStore(mqttQueries),
	})
	if err != nil {
		return fmt.Errorf("failed to initialize curtailment mqtt settings service: %w", err)
	}
	pairingSvc.WithRigConfigReapplier(mqttSettingsSvc.ReapplyRigConfigBestEffort)
	fleetNodePairingSvc.WithRigConfigReapplier(mqttSettingsSvc.ReapplyRigConfigBestEffort)

	// Emits MQTT curtailment alert state and durable pending-work ages; skipped
	// when the metrics pipeline is off to avoid unused periodic queries.
	var curtailmentAlertMetrics runtimejobs.Lifecycle
	if metricsProvider.Enabled() {
		alertMetricsLoop, err := curtailmentDomain.NewAlertMetricsLoop(curtailmentDomain.AlertMetricsConfig{
			Sources:           mqttingest.NewSQLCStore(mqttQueries),
			Runtime:           mqttSubscriber,
			ActiveCurtailment: curtailmentStore,
			Emitter:           metricsProvider,
			PendingWork:       curtailmentStore,
			PendingAges:       metricsProvider,
		})
		if err != nil {
			return fmt.Errorf("failed to initialize curtailment alert metrics loop: %w", err)
		}
		curtailmentAlertMetrics = alertMetricsLoop
	}

	deviceResolver := deviceresolver.New(deviceStore)
	collectionSvc := collectionDomain.NewService(collectionStore, deviceStore, siteStore, buildingStore, transactor, deviceResolver.Resolve, telemetryService, activitySvc)

	grafanaClient := alertsDomain.NewGrafana(config.Metrics.Grafana)
	// fleet-api owns org channel storage + delivery; Grafana keeps only rule evaluation,
	// silences (rule pause / maintenance windows), and the internal history webhook.
	alertChannelStore := sqlstores.NewSQLAlertChannelStore(conn)
	alertRouteStore := sqlstores.NewSQLAlertRouteStore(conn)
	alertRuleConfigStore := sqlstores.NewSQLAlertRuleConfigStore(conn)
	alertMaintenanceWindowStore := sqlstores.NewSQLAlertMaintenanceWindowStore(conn)
	alertsDeliverer := alertsDomain.NewDeliverer(alertChannelStore, alertRouteStore, alertMaintenanceWindowStore, encryptSvc, alertChannelStore, config.Metrics.AlertDestinations, config.PublicURL)
	alertScopeLookup := alertScopeStores{sites: siteStore, buildings: buildingStore, sets: collectionStore}
	alertsSvc := alertsDomain.NewService(grafanaClient, alertChannelStore, alertRouteStore, alertRuleConfigStore, alertMaintenanceWindowStore, encryptSvc, alertsDeliverer, alertScopeLookup, config.Metrics.AlertDestinations)

	// Both updates URLs end up inside a copy-paste upgrade command, so an
	// http:// base must fail startup (explicit Validate, like Plugins above —
	// kong only auto-validates flag leaves, not embedded config structs).
	if err := config.Updates.Validate(); err != nil {
		return fmt.Errorf("invalid updates configuration: %w", err)
	}
	// The checker is constructed even when disabled: the updates service still
	// answers version/status calls, reading the zero snapshot as "no offer".
	releaseChecker := updatesDomain.NewChecker(config.Updates, version)
	updatesSvc := updatesDomain.NewService(config.Updates, version, releaseChecker,
		db.NewFailoverResettingQuerier(db.NewRetryDB(conn)), activitySvc)

	// The public listener is bound before this group starts. This channel keeps
	// the first system heartbeat from clearing its stale alert before then.
	listenerBound := make(chan struct{})
	var systemMonitoring runtimejobs.Lifecycle
	if config.SystemMonitoring.Enabled {
		collector := sysmon.New(config.SystemMonitoring, metricsProvider)
		systemMonitoring = newBackgroundLoop(func(ctx context.Context) {
			select {
			case <-listenerBound:
				collector.Run(ctx)
			case <-ctx.Done():
			}
		})
	}
	var haReadiness runtimejobs.Lifecycle
	if config.HA.Enabled && metricsProvider.Enabled() {
		collector := readiness.New(func(ctx context.Context) (bool, error) {
			report, err := deployment.StatusWithDatabase(ctx, "/etc/proto-fleet/ha/node.env", conn)
			if err != nil {
				return false, err
			}
			return report.Control != nil && report.Control.FailoverReady, nil
		}, metricsProvider)
		haReadiness = newBackgroundLoop(func(ctx context.Context) {
			select {
			case <-listenerBound:
				collector.Run(ctx)
			case <-ctx.Done():
			}
		})
	}

	chunkedMgr := firmwareHandler.NewChunkedUploadManager()
	chunkedUploadCleanup := newBackgroundLoop(func(ctx context.Context) {
		chunkedMgr.StartCleanup(ctx, config.Files.ChunkedUploadSessionTTL)
	})
	// nil-when-disabled mirrors systemMonitoring: newRuntimeJobs skips
	// optional jobs entirely instead of starting a lifecycle that no-ops.
	var releaseCheckerJob runtimejobs.Lifecycle
	if config.Updates.Enabled {
		releaseCheckerJob = releaseChecker
	}
	sv2Cfg := config.SV2Translator
	if config.HA.Enabled && strings.TrimSpace(sv2Cfg.AdvertiseHost) == "" {
		if config.HA.EndpointMode == "vip" && strings.TrimSpace(config.HA.EndpointIP) != "" {
			sv2Cfg.AdvertiseHost = config.HA.EndpointIP
		} else if sv2Cfg.Enabled {
			slog.Warn("SV2 translation bridge disabled in external-endpoint HA mode: set SV2_TRANSLATOR_ADVERTISE_HOST to a failover-capable address")
			sv2Cfg.Enabled = false
		}
	}
	sv2Store, err := sv2translator.NewSQLRouteStoreWithPortRange(conn, sv2Cfg.PortMin, sv2Cfg.PortMax)
	if err != nil {
		return fmt.Errorf("initialize SV2 translator route store: %w", err)
	}
	sv2Bridge, err := sv2translator.NewManager(sv2Cfg, sv2Store)
	if err != nil {
		return fmt.Errorf("initialize SV2 translator bridge: %w", err)
	}
	poolRepository := poolconfigurationsDomain.NewRepository(encryptSvc)
	poolReviewer := poolapplications.NewReviewer(hostedPoolsSvc, pluginService).WithSV2Bridge(sv2Bridge)
	poolReadiness := poolapplications.NewReadiness(conn, poolReviewer, minerService)
	poolChecker := poolapplications.NewChecker(conn, poolReviewer, minerService, encryptSvc, hostedPoolsSvc).WithSV2Bridge(sv2Bridge)
	poolConfigurationsSvc := poolconfigurationsDomain.NewService(conn, poolRepository, hostedPoolsSvc, poolReviewer).WithDeviceSelector(fleetMgmtSvc).WithReadiness(poolReadiness).WithConnectionTester(poolsSvc).WithChecker(poolChecker).WithSV2BridgeEligibility(poolReviewer.BridgeEligible)
	foremanImportSvc := foremanImportDomain.NewService(poolConfigurationsSvc, collectionSvc, deviceStore)

	poolWorker := poolapplications.NewWorker(conn, poolRepository, poolReviewer, minerService, encryptSvc).WithSV2Bridge(sv2Bridge)
	fleetMgmtSvc.WithWorkerNameReviews(poolConfigurationsSvc)
	groupsSvc := mininggroupsDomain.NewService(conn, minerService, hostedPoolsSvc, encryptSvc).WithPoolConfigurations(poolRepository, poolReviewer).WithPoolRemovals(poolChecker)
	poolWorker.WithBoardApplications(groupsSvc).WithRemovals(poolChecker)
	frigatePackageStore, err := files.NewFrigatePackageStore(config.FrigateUpdate.PackageDir)
	if err != nil {
		return err
	}
	// Without a release key directory Fleet has no installed release key. It
	// then checks an uploaded signature only against a public key supplied with
	// the upload; the controllers verify every package with their own keys.
	var frigateVerifier *frigateReleaseDomain.Verifier
	if config.FrigateUpdate.ReleaseKeysDir != "" {
		frigateVerifier = frigateReleaseDomain.NewDirVerifier(config.FrigateUpdate.ReleaseKeysDir)
	}
	frigateAuthorizer := frigateUpdateHandler.NewAuthorizer()
	frigateUpdateSvc := frigateUpdateDomain.NewService(conn, minerService, frigatePackageStore, frigateVerifier, frigateAuthorizer, activitySvc, config.FrigateUpdate)
	frigateUploadMgr := frigateUpdateHandler.NewUploadManager()
	// Both loops belong to the active replica only, and uploads are served only
	// there. They are separate runtime jobs because each reports its own progress.
	frigateUpdateRunner := newBackgroundLoop(frigateUpdateSvc.Run)
	frigatePackageCleanup := newBackgroundLoop(func(ctx context.Context) {
		frigateUploadMgr.StartCleanup(ctx, config.Files.ChunkedUploadSessionTTL, frigateUpdateSvc)
	})
	jobs, err := newRuntimeJobs(runtimeJobLifecycles{
		plugins: stopOnlyLifecycle{
			stop:     pluginService.Shutdown,
			timeout:  time.Duration(config.Plugins.ShutdownTimeoutSeconds) * time.Second,
			detached: true,
		},
		pendingUnpairs:            stopOnlyLifecycle{stop: fleetMgmtSvc.WaitForPendingUnpairs, timeout: pendingUnpairsStopTimeout},
		identityStateCleanup:      identityStateCleanup,
		commandArtifactCleanup:    commandArtifactCleanup,
		diagnosticsErrorCloser:    diagnosticsService,
		telemetry:                 telemetryService,
		ipScanner:                 ipScannerService,
		commandExecution:          executionService,
		miningGroupReconciliation: newBackgroundLoop(groupsSvc.Run),
		poolConfigurationUpdates: newBackgroundLoop(func(ctx context.Context) {
			var loops sync.WaitGroup
			loops.Go(func() { poolChecker.RunReadbacks(ctx) })
			poolWorker.Run(ctx)
			loops.Wait()
		}),
		scheduleProcessor:         scheduleProcessor,
		rolloutEnforcement:        rolloutEnforcement,
		curtailmentReconciler:     curtailmentRec,
		curtailmentMQTTSubscriber: mqttSubscriber,
		curtailmentAutomation:     newBackgroundLoop(curtailmentAutomationSvc.Run),
		curtailmentRigConfig:      mqttSettingsSvc,
		curtailmentAlertMetrics:   curtailmentAlertMetrics,
		chunkedUploadCleanup:      chunkedUploadCleanup,
		frigateUpdateRunner:       frigateUpdateRunner,
		frigatePackageCleanup:     frigatePackageCleanup,
		fleetNodeFailover:         newBackgroundLoop(fleetNodeHASvc.Run),
		systemMonitoring:          systemMonitoring,
		haReadiness:               haReadiness,
		releaseChecker:            releaseCheckerJob,
		hostedReporting:           newBackgroundLoop(hostedaccountsDomain.NewReportingJobs(hostedaccountsSvc, alertsDeliverer).Run),
		sv2Translator:             newBackgroundLoop(sv2Bridge.Run),
	})
	if err != nil {
		return err
	}
	runtimeJobGroup, err := runtimejobs.NewGroup(jobs)
	if err != nil {
		return fmt.Errorf("create runtime job group: %w", err)
	}
	fleetRuntime, closeHA, err := ha.NewConfiguredRuntime(
		config.HA,
		conn,
		runtimeJobGroup,
		executionService.IsRunning,
	)
	if err != nil {
		return fmt.Errorf("create Fleet runtime: %w", err)
	}
	defer func() {
		if err := closeHA(); err != nil {
			slog.Error("Failed to close HA services", "error", err)
		}
	}()
	defer func() {
		stopRuntimeJobGroupAfterRun(result, runtimeJobGroup, executionService, shutdownTimeout)
	}()

	middlewares := []server.Middleware{
		clientIP,
		middleware.NewCORSMiddleware(config.HTTP.SuppressCors),
		middleware.TelemetryMiddleware{TrustIncomingTraces: config.FleetTelemetry.TrustIncomingTraces},
	}
	activeHTTP := middleware.NewActiveMiddleware(fleetRuntime)

	validateInterceptor := validate.NewInterceptor()

	requestAuth := interceptors.NewAuthInterceptor(sessionSvc, userStore, userStore, apiKeySvc, permissionResolver, hostedKeysSvc, interceptors.UnauthenticatedProcedures, interceptors.SessionOnlyProcedures, interceptors.FleetNodeAuthenticatedProcedures)

	requestLogging := interceptors.NewRequestLoggingInterceptor(config.Log.Level, interceptors.RedactedRequestProcedures, interceptors.RedactedResponseProcedures)
	li := connect.WithInterceptors(
		interceptors.NewRequestTelemetryInterceptor(),
		interceptors.NewErrorMappingInterceptor(),
		interceptors.NewActiveInterceptor(fleetRuntime),
		interceptors.NewErrorStackTraceLoggingInterceptor(config.Log.Level, requestLogging),
		requestLogging,
		interceptors.NewFleetNodeAuthInterceptor(fleetNodeAuthSvc, interceptors.FleetNodeAuthenticatedProcedures),
		requestAuth,
		validateInterceptor,
	)

	mux := http.NewServeMux()

	mux.HandleFunc("/health", health.NewHandler(version))
	mux.HandleFunc("/health/ready", health.NewReadyHandler(conn, fleetRuntime))
	mux.HandleFunc("/health/active", health.NewActiveHandler(version, fleetRuntime))
	if config.HA.Enabled {
		mux.HandleFunc("/health/ha", health.NewHAHandler(version, fleetRuntime))
		mux.HandleFunc("/health/passive", health.NewPassiveHandler(fleetRuntime))
	}
	if config.Metrics.Enabled {
		if config.Metrics.WebhookToken == "" {
			slog.Warn("FLEET_ALERTS_WEBHOOK_TOKEN is not set; alertmanager webhook will reject every delivery")
		}
		orgQueries := db.NewFailoverResettingQuerier(db.NewRetryDB(conn))
		mux.Handle("POST "+alertmanagerwebhook.Path, activeHTTP.Wrap(alertmanagerwebhook.NewHandler(notificationHistoryStore, config.Metrics.WebhookToken, orgQueries, alertsDeliverer)))
	}
	mux.Handle("/api/v1/firmware/upload", activeHTTP.Wrap(firmwareHandler.NewUploadHandler(filesService, requestAuth, activitySvc)))
	mux.Handle("/api/v1/firmware/check", activeHTTP.Wrap(firmwareHandler.NewCheckHandler(filesService, requestAuth)))
	mux.Handle("GET /api/v1/firmware/config", activeHTTP.Wrap(firmwareHandler.NewConfigHandler(filesService, requestAuth, config.Files)))
	mux.Handle("POST /api/v1/firmware/upload/chunked", activeHTTP.Wrap(firmwareHandler.NewInitiateHandler(chunkedMgr, filesService, requestAuth)))
	mux.Handle("PUT /api/v1/firmware/upload/chunked/{uploadId}", activeHTTP.Wrap(firmwareHandler.NewChunkHandler(chunkedMgr, requestAuth)))
	mux.Handle("POST /api/v1/firmware/upload/chunked/{uploadId}/complete", activeHTTP.Wrap(firmwareHandler.NewCompleteHandler(chunkedMgr, filesService, requestAuth, activitySvc)))
	frigateUploads := frigateUpdateHandler.NewUploadHandlers(frigateUploadMgr, frigateUpdateSvc, frigatePackageStore, frigateAuthorizer, requestAuth)
	mux.Handle("POST /api/v1/frigate-packages/upload/chunked", activeHTTP.Wrap(frigateUploads.Initiate))
	mux.Handle("PUT /api/v1/frigate-packages/upload/chunked/{uploadId}", activeHTTP.Wrap(frigateUploads.Chunk))
	mux.Handle("POST /api/v1/frigate-packages/upload/chunked/{uploadId}/complete", activeHTTP.Wrap(frigateUploads.Complete))
	mux.Handle("GET /api/v1/firmware/files", activeHTTP.Wrap(firmwareHandler.NewListFilesHandler(filesService, requestAuth)))
	mux.Handle("PATCH /api/v1/firmware/files/{fileId}", activeHTTP.Wrap(firmwareHandler.NewUpdateMetadataHandler(filesService, requestAuth, activitySvc)))
	mux.Handle("DELETE /api/v1/firmware/files/{fileId}", activeHTTP.Wrap(firmwareHandler.NewDeleteFileHandler(filesService, requestAuth)))
	mux.Handle("DELETE /api/v1/firmware/files", activeHTTP.Wrap(firmwareHandler.NewDeleteAllFilesHandler(filesService, requestAuth)))
	minerProxy := minerProxyHandler.NewHandler(conn, sessionSvc, userStore, permissionResolver, encryptSvc, config.MinerProxy, fleetNodeControlRegistry)
	mux.Handle("/miners/{deviceIdentifier}/api/{apiVersion}/{rest...}", activeHTTP.Wrap(minerProxy))

	if len(reflectEnabledServices) != 0 {
		slog.Debug("enabling reflection", "services", reflectEnabledServices)
		reflector := grpcreflect.NewStaticReflector(reflectEnabledServices...)
		path, handler := grpcreflect.NewHandlerV1(reflector)
		mux.Handle(path, activeHTTP.Wrap(handler))
		path, handler = grpcreflect.NewHandlerV1Alpha(reflector)
		mux.Handle(path, activeHTTP.Wrap(handler))
	}

	mux.Handle(authv1connect.NewAuthServiceHandler(auth.NewHandler(authSvc), li))
	mux.Handle(hostedv1connect.NewHostedAccountServiceHandler(hostedaccountsHandler.NewHandler(hostedaccountsSvc, hostedInvitationsSvc, hostedKeysSvc, userStore, permissionResolver, minerProxy), li, hostedaccountsHandler.ReportingRequestReadLimitOption()))
	mux.Handle(invitationv1connect.NewInvitationServiceHandler(invitationHandler.NewHandler(hostedInvitationsSvc, teamInvitationsSvc), li))
	onboardingPath, onboardingHTTP := onboardingv1connect.NewOnboardingServiceHandler(onboarding.NewHandler(authSvc, onboardingSvc), li)
	if config.HA.Enabled && config.HA.ExternalEndpoint() {
		onboardingHTTP = onboarding.RequireLocalAdminBootstrap(onboardingHTTP)
	}
	mux.Handle(onboardingPath, onboardingHTTP)
	mux.Handle(pairingv1connect.NewPairingServiceHandler(pairing.NewHandler(pairingSvc, fleetNodeDiscoverySvc, fleetNodePairingSvc, config.NodeOnlyDiscovery), li))
	mux.Handle(networkinfov1connect.NewNetworkInfoServiceHandler(networkinfo.NewHandler(pairingSvc), li))
	mux.Handle(marketdatav1connect.NewMarketDataServiceHandler(marketdataHandler.NewHandler(marketDataSvc), li))
	mux.Handle(fleetmanagementv1connect.NewFleetManagementServiceHandler(fleetmanagement.NewHandler(fleetMgmtSvc), li))
	mux.Handle(minercommandv1connect.NewMinerCommandServiceHandler(command.NewHandler(commandSvc), li))
	mux.Handle(poolconfigurationsv1connect.NewPoolConfigurationServiceHandler(poolconfigurationsHandler.NewHandler(poolConfigurationsSvc), li))
	mux.Handle(schedulev1connect.NewScheduleServiceHandler(scheduleHandler.NewHandler(scheduleSvc), li))
	rolloutPath, rolloutHTTP := rolloutv1connect.NewRolloutServiceHandler(rolloutHandler.NewHandler(rolloutSvc), li)
	mux.Handle(rolloutPath, rolloutHTTP)
	rolloutHandler.RegisterRESTRoutes(mux, rolloutHTTP)
	mux.Handle(curtailmentv1connect.NewCurtailmentServiceHandler(
		curtailmentHandler.NewHandler(curtailmentSvc, curtailmentResponseProfileSvc, curtailmentAutomationSvc, mqttSettingsSvc),
		li,
		curtailmentHandler.RequestReadLimitOption(),
	))
	mux.Handle(sitesv1connect.NewSiteServiceHandler(sitesHandler.NewHandler(sitesSvc), li))
	mux.Handle(buildingsv1connect.NewBuildingServiceHandler(buildingsHandler.NewHandler(buildingsSvc), li))
	mux.Handle(mininggroupsv1connect.NewMiningGroupServiceHandler(mininggroupsHandler.NewHandler(groupsSvc), li))
	mux.Handle(frigateupdatev1connect.NewFrigateUpdateServiceHandler(frigateUpdateHandler.NewHandler(frigateUpdateSvc), li))
	containersPath, containersHTTP := containersv1connect.NewContainerServiceHandler(containersHandler.NewHandler(containersDomain.NewService(sqlstores.NewSQLContainerStore(conn)).WithActivity(activitySvc).WithContainerWebRelay(fleetNodeControlRegistry)).WithCommands(commandSvc), li)
	mux.Handle(containersPath, containersHandler.WithBoardASICStreamWriteDeadline(containersHTTP, commandDomain.BoardASICStreamWriteBudget()))
	mux.Handle(fleetinventoryv1connect.NewFleetInventoryServiceHandler(fleetInventoryHandler.NewHandler(fleetInventoryDomain.NewService(db.NewFailoverResettingQuerier(db.NewRetryDB(conn))).WithBuildings(buildingStore).WithMiners(fleetMgmtSvc).WithContainerWebRelay(fleetNodeControlRegistry)), li))
	mux.Handle(infrastructurev1connect.NewInfrastructureServiceHandler(infrastructureHandler.NewHandler(infrastructureSvc), li))
	mux.Handle(sitemapv1connect.NewSiteMapServiceHandler(
		sitemapHandler.NewHandler(sitemapSvc),
		li,
		connect.WithReadMaxBytes(sitemapDomain.MaxImportBytes+1024),
	))
	mux.Handle(fleetnodegatewayv1connect.NewFleetNodeGatewayServiceHandler(
		gateway.NewHandler(fleetNodeEnrollmentSvc, fleetNodeAuthSvc, fleetNodePairingSvc, fleetNodeControlRegistry, filesService).
			WithControllerSoftwarePackages(frigatePackageStore),
		li,
		gateway.CommandArtifactUploadReadLimitOption(),
		gateway.BootstrapRateLimitOption(),
	))
	mux.Handle(fleetnodeadminv1connect.NewFleetNodeAdminServiceHandler(admin.NewHandler(fleetNodeEnrollmentSvc, fleetNodePairingSvc, fleetNodeDiscoverySvc, fleetNodeControlRegistry, fleetNodeHASvc, pairingSvc), li))
	mux.Handle(collectionv1connect.NewDeviceCollectionServiceHandler(collectionHandler.NewHandler(collectionSvc), li))
	mux.Handle(device_setv1connect.NewDeviceSetServiceHandler(devicesetHandler.NewHandler(collectionSvc), li))
	mux.Handle(telemetryv1connect.NewTelemetryServiceHandler(telemetryHandler.NewHandler(telemetryService), li))
	mux.Handle(errorsv1connect.NewErrorQueryServiceHandler(errorqueryHandler.NewHandler(diagnosticsService), li))
	mux.Handle(foremanimportv1connect.NewForemanImportServiceHandler(foremanImportHandler.NewHandler(foremanImportSvc), li))
	mux.Handle(activityv1connect.NewActivityServiceHandler(activityHandler.NewHandler(activitySvc), li))
	mux.Handle(maintenancev1connect.NewMaintenanceServiceHandler(maintenanceHandler.NewHandler(maintenanceSvc), li))
	mux.Handle(inventoryv1connect.NewInventoryServiceHandler(
		inventoryHandler.NewHandler(inventorySvc),
		li,
		inventoryHandler.RequestReadLimitOption(),
	))
	mux.Handle(apikeyv1connect.NewApiKeyServiceHandler(apikeyHandler.NewHandler(apiKeySvc), li))
	mux.Handle(authzv1connect.NewAuthzServiceHandler(authzHandler.NewHandler(authz.NewService(conn, activitySvc)), li))
	mux.Handle(devicewritev1connect.NewDeviceWriteRecoveryServiceHandler(recoveryHandler.NewHandler(devicewrite.NewService(conn)), li))
	mux.Handle(serverlogv1connect.NewServerLogServiceHandler(serverlogHandler.NewHandler(logging.DefaultBuffer()), li))

	alertHandler := alertsHandler.NewHandler(alertsSvc, notificationHistoryStore)
	mux.Handle(alertsv1connect.NewChannelServiceHandler(alertHandler, li))
	mux.Handle(alertsv1connect.NewRuleServiceHandler(alertHandler, li))
	mux.Handle(alertsv1connect.NewMaintenanceWindowServiceHandler(alertHandler, li))
	mux.Handle(alertsv1connect.NewHistoryServiceHandler(alertHandler, li))
	// Runtime capability probe so the prebuilt client can surface the Alerts
	// nav only when the sidecar this feature proxies is actually enabled.
	mux.Handle("GET /api/v1/alerts/enabled", activeHTTP.Wrap(alertsHandler.NewEnabledHandler(config.Metrics.Enabled)))

	mux.Handle(instancev1connect.NewInstanceUpdateServiceHandler(updatesHandler.NewHandler(updatesSvc), li))

	if config.HTTP.PprofAddr != "" {
		ln, err := net.Listen("tcp", config.HTTP.PprofAddr)
		if err != nil {
			return fmt.Errorf("pprof debug server: %w", err)
		}
		pprofServer := &http.Server{
			Handler:           http.DefaultServeMux,
			ReadHeaderTimeout: config.HTTP.ReadHeaderTimeout,
		}
		go func() {
			slog.Info("Starting pprof debug server", "addr", config.HTTP.PprofAddr)
			if err := pprofServer.Serve(ln); err != nil && err != http.ErrServerClosed {
				slog.Error("pprof debug server failed", "error", err)
			}
		}()
		defer func() {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
			defer cancel()
			if err := pprofServer.Shutdown(shutdownCtx); err != nil {
				slog.Error("Failed to shutdown pprof debug server", "error", err)
			}
		}()
	}

	var handler http.Handler = mux
	for _, m := range middlewares {
		handler = m.Wrap(handler)
	}

	requestDrain := &httpRequestDrain{handler: handler}
	handler = h2c.NewHandler(requestDrain, newHTTP2Server(config.HTTP))
	httpServer := http.Server{
		Addr:              config.HTTP.Address,
		Handler:           handler,
		ReadHeaderTimeout: config.HTTP.ReadHeaderTimeout,
	}
	listener, err := net.Listen("tcp", config.HTTP.Address)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", config.HTTP.Address, err)
	}
	close(listenerBound)
	defer func() {
		if err := listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			slog.Error("failed to close HTTP listener", "error", err)
		}
	}()

	return serveFleetRuntime(&httpServer, listener, fleetRuntime, shutdownTimeout, requestDrain)
}

func newHTTP2Server(config HTTPConfig) *http2.Server {
	return &http2.Server{
		WriteByteTimeout: config.WriteByteTimeout,
	}
}

// alertScopeStores adapts the site/building/device-set stores to the alerts
// domain's ScopeLookup for rule-scope ownership validation.
type alertScopeStores struct {
	sites     *sqlstores.SQLSiteStore
	buildings *sqlstores.SQLBuildingStore
	sets      *sqlstores.SQLCollectionStore
}

func (a alertScopeStores) SitesByIDs(ctx context.Context, orgID int64, ids []int64) ([]int64, error) {
	return a.sites.SitesByIDs(ctx, orgID, ids)
}

func (a alertScopeStores) BuildingsByIDs(ctx context.Context, orgID int64, ids []int64) ([]int64, error) {
	return a.buildings.BuildingsByIDs(ctx, orgID, ids)
}

func (a alertScopeStores) DeviceSetsByIDs(ctx context.Context, orgID int64, setType string, ids []int64) ([]int64, error) {
	return a.sets.DeviceSetsByIDs(ctx, orgID, setType, ids)
}
