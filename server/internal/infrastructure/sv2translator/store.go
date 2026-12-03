package sv2translator

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
)

type Route struct {
	OrganizationID int64
	UpstreamURL    string
	Username       string
	ListenPort     int32
}

type RouteStore interface {
	GetOrCreate(ctx context.Context, organizationID int64, upstreamURL, username string) (Route, error)
	Get(ctx context.Context, organizationID int64, upstreamURL, username string) (Route, bool, error)
	ListActive(ctx context.Context) ([]Route, error)
	PruneIdle(ctx context.Context, idleBefore, quarantineBefore time.Time) error
}

type SQLRouteStore struct {
	conn *sql.DB
}

func NewSQLRouteStore(conn *sql.DB) *SQLRouteStore {
	return &SQLRouteStore{conn: conn}
}

func (s *SQLRouteStore) GetOrCreate(ctx context.Context, organizationID int64, upstreamURL, username string) (Route, error) {
	row, err := db.WithTransaction(ctx, s.conn, func(q sqlc.Querier) (sqlc.GetOrCreateSV2TranslatorRouteRow, error) {
		if lockErr := q.LockSV2TranslatorRouteAllocation(ctx); lockErr != nil {
			return sqlc.GetOrCreateSV2TranslatorRouteRow{}, lockErr
		}
		return q.GetOrCreateSV2TranslatorRoute(ctx, sqlc.GetOrCreateSV2TranslatorRouteParams{
			OrganizationID: organizationID,
			UpstreamUrl:    upstreamURL,
			Username:       username,
		})
	})
	if errors.Is(err, sql.ErrNoRows) {
		return Route{}, fleeterror.NewFailedPreconditionError("no free Stratum V2 translation bridge ports are available")
	}
	if err != nil {
		return Route{}, err
	}
	return routeFromSQL(sqlc.Sv2TranslatorRoute(row)), nil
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
