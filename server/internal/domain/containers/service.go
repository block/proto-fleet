// Package containers projects controller observations into Fleet container cards.
package containers

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/block/proto-fleet/server/internal/domain/containerreadings"
	sdk "github.com/block/proto-fleet/server/sdk/v1"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/containers/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/activity"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type Store interface {
	RunInTx(ctx context.Context, action func(context.Context) error) error
	ListContainerPlacements(ctx context.Context, orgID int64) ([]sqlc.ListContainerPlacementsRow, error)
	ListContainers(ctx context.Context, params sqlc.ListContainersParams) ([]sqlc.ListContainersRow, error)
	RenameContainer(ctx context.Context, params sqlc.RenameContainerParams) (string, error)
	GetContainerModuleSite(ctx context.Context, params sqlc.GetContainerModuleSiteParams) (sql.NullInt64, error)
	LockModuleRenameSite(ctx context.Context, orgID, siteID int64) error
	RenameContainerModule(ctx context.Context, params sqlc.RenameContainerModuleParams) (int64, error)
}
type Service struct {
	store      Store
	activity   *activity.Service
	nodeRelays func(fleetNodeID int64) bool
}

func NewService(store Store) *Service { return &Service{store: store} }

// WithActivity records container changes in the activity log.
func (s *Service) WithActivity(activitySvc *activity.Service) *Service {
	s.activity = activitySvc
	return s
}

// WithContainerWebRelay enables embedded views of containers behind a Fleet
// Node whose live connection relays them.
func (s *Service) WithContainerWebRelay(provider interface {
	SupportsWebView(fleetNodeID int64, class commonpb.DeviceClass) bool
}) *Service {
	s.nodeRelays = func(fleetNodeID int64) bool {
		return provider.SupportsWebView(fleetNodeID, commonpb.DeviceClass_DEVICE_CLASS_CONTAINER)
	}
	return s
}

// ListPlacements exposes only membership metadata at sites the caller can manage.
func (s *Service) ListPlacements(ctx context.Context, orgID int64, canManage func(*int64) (bool, error)) ([]*pb.ContainerPlacement, error) {
	rows, err := s.store.ListContainerPlacements(ctx, orgID)
	if err != nil {
		return nil, err
	}
	result := make([]*pb.ContainerPlacement, 0, len(rows))
	for _, row := range rows {
		var siteID *int64
		if row.SiteID.Valid {
			siteID = &row.SiteID.Int64
		}
		allowed, err := canManage(siteID)
		if err != nil {
			return nil, err
		}
		if !allowed {
			continue
		}
		placement := &pb.ContainerPlacement{DeviceIdentifier: row.DeviceIdentifier, Name: row.Name, TankCount: row.TankCount}
		if siteID != nil {
			placement.Site = &commonpb.ResourceRef{Id: *siteID, Label: row.SiteName}
		}
		result = append(result, placement)
	}
	return result, nil
}

// List authorizes each current site before exposing identity or telemetry.
func (s *Service) List(ctx context.Context, orgID int64, siteIDs []int64, unassigned bool, canRead func(*int64) (bool, error)) ([]*pb.Container, error) {
	return s.list(ctx, orgID, siteIDs, unassigned, nil, canRead)
}

// Get uses the same current-site authorization and projection as the list.
// A denied identifier is indistinguishable from a missing one.
func (s *Service) Get(ctx context.Context, orgID int64, identifier string, canRead func(*int64) (bool, error)) (*pb.Container, error) {
	// Fast path only: the filter below never matches an empty identifier either.
	if identifier == "" {
		return nil, fleeterror.NewNotFoundError("container not found")
	}
	rows, err := s.list(ctx, orgID, nil, false, []string{identifier}, canRead)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 || rows[0].DeviceIdentifier != identifier {
		return nil, fleeterror.NewNotFoundError("container not found")
	}
	return rows[0], nil
}

// list filters to identifiers when given; nil or empty lists every container in scope.
func (s *Service) list(ctx context.Context, orgID int64, siteIDs []int64, unassigned bool, identifiers []string, canRead func(*int64) (bool, error)) ([]*pb.Container, error) {
	rows, err := s.store.ListContainers(ctx, sqlc.ListContainersParams{OrgID: orgID, SiteIds: siteIDs, IncludeUnassigned: unassigned, DeviceIdentifiers: identifiers})
	if err != nil {
		return nil, err
	}
	return Project(rows, canRead, s.nodeRelays)
}

// Project builds container cards from an authorized, bounded set of observations.
// nodeRelays reports whether a Fleet Node relays the container web view; when
// it is nil, a container behind a node has no embedded view.
func Project(rows []sqlc.ListContainersRow, canRead func(*int64) (bool, error), nodeRelays func(fleetNodeID int64) bool) ([]*pb.Container, error) {
	result := make([]*pb.Container, 0, len(rows))
	now := time.Now()
	for _, r := range rows {
		var siteID *int64
		if r.SiteID.Valid {
			siteID = &r.SiteID.Int64
		}
		allowed, err := canRead(siteID)
		if err != nil {
			return nil, err
		}
		if !allowed {
			continue
		}
		webView := r.EmbeddedWebViewAvailable && (!r.WebViewFleetNodeID.Valid || (nodeRelays != nil && nodeRelays(r.WebViewFleetNodeID.Int64)))
		c := &pb.Container{MiningGroups: ProjectMiningGroupObservation(r.MiningGroups), Id: r.ID, DeviceIdentifier: r.DeviceIdentifier, Name: r.Name, Stale: true, EmbeddedWebViewAvailable: webView}
		if r.HaObservedAt.Valid && r.HaDegraded.Valid {
			c.Ha = &pb.ContainerHA{ObservedAt: timestamppb.New(r.HaObservedAt.Time), Degraded: r.HaDegraded.Bool, Stale: observationStale(r.HaObservedAt.Time, now)}
		}
		if c.Name == "" {
			c.Name = "Container " + r.SerialNumber.String
		}
		if siteID != nil {
			c.Site = &commonpb.ResourceRef{Id: *siteID, Label: r.SiteName}
		}
		if r.ObservedAt.Valid {
			if err := json.Unmarshal(r.TankHealth, &c.Tanks); err != nil {
				return nil, fmt.Errorf("decode container tank health: %w", err)
			}
			c.ObservedAt = timestamppb.New(r.ObservedAt.Time)
			c.Stale = observationStale(r.ObservedAt.Time, now)
		}
		if r.MetricsAt.Unix() > 0 {
			c.MetricsAt = timestamppb.New(r.MetricsAt)
		}
		metricsFresh := !observationStale(r.MetricsAt, now)
		if metricsFresh && r.HashRateHs.Valid {
			c.HashrateHs = &r.HashRateHs.Float64
		}
		if metricsFresh && r.PowerW.Valid {
			c.PowerW = &r.PowerW.Float64
		}
		if metricsFresh && r.TempC.Valid {
			c.TemperatureC = &r.TempC.Float64
		}
		if metricsFresh {
			if r.EfficiencyJh.Valid {
				c.EfficiencyJh = &r.EfficiencyJh.Float64
			}
			if r.MinTemperatureC.Valid {
				c.MinTemperatureC = &r.MinTemperatureC.Float64
			}
			if r.MaxTemperatureC.Valid {
				c.MaxTemperatureC = &r.MaxTemperatureC.Float64
			}
		}
		if r.Coverage.Valid {
			var coverage sdk.ContainerRollup
			if err := json.Unmarshal(r.Coverage.RawMessage, &coverage); err != nil {
				return nil, fmt.Errorf("decode container coverage: %w", err)
			}
			c.Coverage = containerreadings.Coverage(&coverage)
			if metricsFresh && !c.Stale {
				c.UnlocatedHashboards = &coverage.UnlocatedHashboards
			}
		}
		if err := projectUnlocated(c, r.UnlocatedBoards, now); err != nil {
			return nil, err
		}
		if err := projectEquipment(c, r.Fans, r.Controls, now); err != nil {
			return nil, err
		}
		if err := projectPlant(c, r.Plant, now); err != nil {
			return nil, err
		}
		result = append(result, c)
	}
	return result, nil
}
