package sv2translator

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
)

const (
	// DefaultPortMin and DefaultPortMax stay below both Linux's default
	// ephemeral source-port range (32768-60999) and the IANA/BSD/macOS
	// ephemeral range (49152-65535) so outbound connections in host-network
	// deployments cannot collide with translator_sv2 listeners.
	DefaultPortMin int32 = 24000
	DefaultPortMax int32 = 28999
)

type Route struct {
	OrganizationID int64
	UpstreamURL    string
	Username       string
	ListenPort     int32
}

type RouteStore interface {
	GetOrCreate(ctx context.Context, organizationID int64, upstreamURL, username string) (Route, error)
	Allocate(ctx context.Context, organizationID int64, upstreamURL, username string, excludedPorts []int32) (route Route, newlyAllocated bool, err error)
	ReleaseNewPort(ctx context.Context, organizationID int64, upstreamURL, username string, listenPort int32) error
	Get(ctx context.Context, organizationID int64, upstreamURL, username string) (Route, bool, error)
	ListActive(ctx context.Context) ([]Route, error)
	PruneIdle(ctx context.Context, idleBefore, quarantineBefore time.Time) error
}

type SQLRouteStore struct {
	conn    *sql.DB
	minPort int32
	maxPort int32
}

func NewSQLRouteStore(conn *sql.DB) *SQLRouteStore {
	return &SQLRouteStore{conn: conn, minPort: DefaultPortMin, maxPort: DefaultPortMax}
}

func NewSQLRouteStoreWithPortRange(conn *sql.DB, minPort, maxPort int32) (*SQLRouteStore, error) {
	resolvedMin, resolvedMax, err := resolvePortRange(minPort, maxPort)
	if err != nil {
		return nil, err
	}
	return &SQLRouteStore{conn: conn, minPort: resolvedMin, maxPort: resolvedMax}, nil
}

func resolvePortRange(minPort, maxPort int32) (int32, int32, error) {
	if minPort == 0 {
		minPort = DefaultPortMin
	}
	if maxPort == 0 {
		maxPort = DefaultPortMax
	}
	if minPort < DefaultPortMin || maxPort > DefaultPortMax || minPort > maxPort {
		return 0, 0, fmt.Errorf("SV2 translator port range %d-%d must lie within %d-%d", minPort, maxPort, DefaultPortMin, DefaultPortMax)
	}
	return minPort, maxPort, nil
}

func (s *SQLRouteStore) GetOrCreate(ctx context.Context, organizationID int64, upstreamURL, username string) (Route, error) {
	route, _, err := s.Allocate(ctx, organizationID, upstreamURL, username, nil)
	return route, err
}

func (s *SQLRouteStore) Allocate(ctx context.Context, organizationID int64, upstreamURL, username string, excludedPorts []int32) (Route, bool, error) {
	minPort, maxPort := s.minPort, s.maxPort
	if minPort == 0 {
		minPort = DefaultPortMin
	}
	if maxPort == 0 {
		maxPort = DefaultPortMax
	}
	if excludedPorts == nil {
		excludedPorts = []int32{}
	}
	row, err := db.WithTransaction(ctx, s.conn, func(q sqlc.Querier) (sqlc.GetOrCreateSV2TranslatorRouteRow, error) {
		if lockErr := q.LockSV2TranslatorRouteAllocation(ctx); lockErr != nil {
			return sqlc.GetOrCreateSV2TranslatorRouteRow{}, lockErr
		}
		return q.GetOrCreateSV2TranslatorRoute(ctx, sqlc.GetOrCreateSV2TranslatorRouteParams{
			OrganizationID: organizationID,
			UpstreamUrl:    upstreamURL,
			Username:       username,
			MinPort:        minPort,
			MaxPort:        maxPort,
			ExcludedPorts:  excludedPorts,
		})
	})
	if errors.Is(err, sql.ErrNoRows) {
		return Route{}, false, fleeterror.NewFailedPreconditionErrorf("no free Stratum V2 translation bridge ports are available in range %d-%d", minPort, maxPort)
	}
	if err != nil {
		return Route{}, false, err
	}
	return Route{
		OrganizationID: row.OrganizationID,
		UpstreamURL:    row.UpstreamUrl,
		Username:       row.Username,
		ListenPort:     row.ListenPort,
	}, row.NewlyAllocated, nil
}

func (s *SQLRouteStore) ReleaseNewPort(ctx context.Context, organizationID int64, upstreamURL, username string, listenPort int32) error {
	return db.WithTransactionNoResult(ctx, s.conn, func(q sqlc.Querier) error {
		if err := q.LockSV2TranslatorRouteAllocation(ctx); err != nil {
			return err
		}
		return q.DeleteSV2TranslatorRoutePort(ctx, sqlc.DeleteSV2TranslatorRoutePortParams{
			OrganizationID: organizationID,
			UpstreamUrl:    upstreamURL,
			Username:       username,
			ListenPort:     listenPort,
		})
	})
}

func (s *SQLRouteStore) Get(ctx context.Context, organizationID int64, upstreamURL, username string) (Route, bool, error) {
	var found bool
	row, err := db.WithTransaction(ctx, s.conn, func(q sqlc.Querier) (sqlc.Sv2TranslatorRoute, error) {
		r, qErr := q.GetSV2TranslatorRoute(ctx, sqlc.GetSV2TranslatorRouteParams{
			OrganizationID: organizationID,
			UpstreamUrl:    upstreamURL,
			Username:       username,
		})
		if errors.Is(qErr, sql.ErrNoRows) {
			return sqlc.Sv2TranslatorRoute{}, nil
		}
		if qErr != nil {
			return sqlc.Sv2TranslatorRoute{}, qErr
		}
		found = true
		return r, nil
	})
	if err != nil {
		return Route{}, false, err
	}
	if !found {
		return Route{}, false, nil
	}
	return routeFromSQL(row), true, nil
}

func (s *SQLRouteStore) ListActive(ctx context.Context) ([]Route, error) {
	rows, err := db.WithTransaction(ctx, s.conn, func(q sqlc.Querier) ([]sqlc.Sv2TranslatorActiveRoute, error) {
		return q.ListActiveSV2TranslatorRoutes(ctx)
	})
	if err != nil {
		return nil, err
	}
	routes := make([]Route, len(rows))
	for i, row := range rows {
		routes[i] = Route{
			OrganizationID: row.OrganizationID,
			UpstreamURL:    row.UpstreamUrl,
			Username:       row.Username,
			ListenPort:     row.ListenPort,
		}
	}
	return routes, nil
}

func (s *SQLRouteStore) PruneIdle(ctx context.Context, idleBefore, quarantineBefore time.Time) error {
	return db.WithTransactionNoResult(ctx, s.conn, func(q sqlc.Querier) error {
		if err := q.LockSV2TranslatorRouteAllocation(ctx); err != nil {
			return err
		}
		if err := q.ClearReleasedOnActiveSV2TranslatorRoutes(ctx); err != nil {
			return err
		}
		if err := q.MarkIdleSV2TranslatorRoutes(ctx, idleBefore); err != nil {
			return err
		}
		return q.DeleteQuarantinedSV2TranslatorRoutes(ctx, sql.NullTime{Time: quarantineBefore, Valid: true})
	})
}

func routeFromSQL(row sqlc.Sv2TranslatorRoute) Route {
	return Route{
		OrganizationID: row.OrganizationID,
		UpstreamURL:    row.UpstreamUrl,
		Username:       row.Username,
		ListenPort:     row.ListenPort,
	}
}
