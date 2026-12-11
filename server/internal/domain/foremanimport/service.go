package foremanimport

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	pb "github.com/block/proto-fleet/server/generated/grpc/foremanimport/v1"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/fleetimport"
	"github.com/block/proto-fleet/server/internal/domain/session"
	"github.com/block/proto-fleet/server/internal/domain/stores/interfaces"
	"github.com/block/proto-fleet/server/internal/infrastructure/foreman"
	"github.com/block/proto-fleet/server/internal/infrastructure/networking"
	"golang.org/x/sync/errgroup"
)

// ForemanClient abstracts the Foreman REST API for testability.
type ForemanClient interface {
	ListClients(ctx context.Context) ([]foreman.ClientInfo, error)
	ListMiners(ctx context.Context) ([]foreman.Miner, error)
	ListSiteMapGroups(ctx context.Context) ([]foreman.SiteMapGroup, error)
	ListSiteMapRacks(ctx context.Context) ([]foreman.SiteMapRack, error)
}

// ForemanClientFactory creates a ForemanClient from credentials.
type ForemanClientFactory func(apiKey, clientID string) ForemanClient

// Service imports Foreman equipment metadata without creating or applying pool configurations.
type Service struct {
	importer    *fleetimport.Importer
	deviceStore interfaces.DeviceStore
	newClient   ForemanClientFactory
	accounts    CustomerAccounts
	pools       CustomerPools
}

// NewService creates a new ForemanImport service.
func NewService(
	poolCreator fleetimport.PoolCreator,
	collectionManager fleetimport.CollectionManager,
	deviceStore interfaces.DeviceStore,
) *Service {
	return &Service{
		importer:    fleetimport.NewImporter(poolCreator, collectionManager, deviceStore),
		deviceStore: deviceStore,
		newClient: func(apiKey, clientID string) ForemanClient {
			return foreman.NewClient(apiKey, clientID)
		},
	}
}

// wrapForemanError logs the error (truncated) and returns a sanitized user-facing message.
func wrapForemanError(err error) error {
	errMsg := err.Error()
	if len(errMsg) > 1024 {
		errMsg = errMsg[:1024] + "..."
	}
	slog.Error("Foreman API request failed", "error", errMsg)
	var apiErr *foreman.APIError
	if errors.As(err, &apiErr) {
		if apiErr.IsUnauthorized() {
			return fleeterror.NewInvalidArgumentError("invalid Foreman API credentials")
		}
		return fleeterror.NewInternalError(
			fmt.Sprintf("Foreman returned an error (HTTP %d) — please try again", apiErr.StatusCode))
	}
	return fleeterror.NewInternalError("failed to fetch data from Foreman — please try again")
}

// foremanClientData is the data of one Foreman client.
type foremanClientData struct {
	// scope makes the rack IDs and group IDs of this Foreman client different
	// from those of the other clients. Empty when the caller names the client.
	scope  string
	miners []foreman.Miner
	groups []foreman.SiteMapGroup
	racks  []foreman.SiteMapRack
}

// fetchForemanData reads the Foreman client that the credentials name. When
// the credentials name no client, it reads each Foreman client that the API
// key can read. It fails as a whole, thus an import never starts on the data
// of a part of the clients.
func (s *Service) fetchForemanData(ctx context.Context, creds *pb.ForemanCredentials, fetchGroups, fetchRacks bool) ([]foremanClientData, error) {
	if creds.GetClientId() != "" {
		data, err := fetchForemanClientData(ctx, s.newClient(creds.GetApiKey(), creds.GetClientId()), fetchGroups, fetchRacks)
		if err != nil {
			return nil, wrapForemanError(err)
		}
		return []foremanClientData{data}, nil
	}

	clients, err := s.newClient(creds.GetApiKey(), "").ListClients(ctx)
	if err != nil {
		return nil, wrapForemanError(err)
	}
	all := make([]foremanClientData, len(clients))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(foremanFetchConcurrency)
	for i, c := range clients {
		g.Go(func() error {
			clientID := strconv.Itoa(c.ID)
			data, err := fetchForemanClientData(gctx, s.newClient(creds.GetApiKey(), clientID), fetchGroups, fetchRacks)
			if err != nil {
				return err
			}
			data.scope = clientID + ":"
			all[i] = data
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, wrapForemanError(err)
	}
	return all, nil
}

// fetchForemanClientData reads the miners of one Foreman client, and
// optionally its groups and racks.
func fetchForemanClientData(ctx context.Context, client ForemanClient, fetchGroups, fetchRacks bool) (foremanClientData, error) {
	var data foremanClientData

	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		var fetchErr error
		data.miners, fetchErr = client.ListMiners(gctx)
		return fetchErr
	})
	if fetchGroups {
		g.Go(func() error {
			var fetchErr error
			data.groups, fetchErr = client.ListSiteMapGroups(gctx)
			return fetchErr
		})
	}
	if fetchRacks {
		g.Go(func() error {
			var fetchErr error
			data.racks, fetchErr = client.ListSiteMapRacks(gctx)
			return fetchErr
		})
	}
	if err := g.Wait(); err != nil {
		return foremanClientData{}, fmt.Errorf("read Foreman client: %w", err)
	}
	return data, nil
}

// minersOf returns the miners of all the clients in sequence.
func minersOf(clients []foremanClientData) []foreman.Miner {
	var miners []foreman.Miner
	for _, c := range clients {
		miners = append(miners, c.miners...)
	}
	return miners
}

// ImportFromForeman validates Foreman credentials and returns miner IPs for discovery+pairing.
// Does not create groups or racks; call CompleteImport after pairing to import metadata.
func (s *Service) ImportFromForeman(ctx context.Context, req *pb.ImportFromForemanRequest) (*pb.ImportFromForemanResponse, error) {
	clients, err := s.fetchForemanData(ctx, req.Credentials, false, false)
	if err != nil {
		return nil, err
	}

	var foremanMiners []*pb.ForemanMiner
	for _, m := range minersOf(clients) {
		foremanMiners = append(foremanMiners, &pb.ForemanMiner{
			IpAddress:  m.IP,
			MacAddress: m.MAC,
			Name:       m.Name,
			Model:      parseModel(m.Type.Name),
		})
	}

	return &pb.ImportFromForemanResponse{
		Miners: foremanMiners,
	}, nil
}

// filterMinersByAllowlist resolves Foreman miner MACs to Fleet device identifiers
// and returns only miners whose device is in the allowlist.
func (s *Service) filterMinersByAllowlist(ctx context.Context, orgID int64, miners []foreman.Miner, allowedDeviceIDs []string) ([]foreman.Miner, error) {
	macs := make([]string, 0, len(miners))
	for _, m := range miners {
		if m.MAC != "" {
			macs = append(macs, m.MAC)
		}
	}
	macToDevice, err := s.deviceStore.GetPairedDevicesByMACAddresses(ctx, macs, orgID)
	if err != nil {
		return nil, fleeterror.NewInternalError("failed to resolve devices for import — please try again")
	}

	allowed := make(map[string]bool, len(allowedDeviceIDs))
	for _, id := range allowedDeviceIDs {
		allowed[id] = true
	}

	filtered := make([]foreman.Miner, 0, len(allowedDeviceIDs))
	for _, m := range miners {
		if m.MAC == "" {
			continue
		}
		if info, ok := macToDevice[networking.NormalizeMAC(m.MAC)]; ok && allowed[info.DeviceIdentifier] {
			filtered = append(filtered, m)
		}
	}
	return filtered, nil
}

// CompleteImport re-fetches Foreman metadata, creates groups/racks, imports tags
// as groups, and assigns paired devices to their collections. Pool
// configurations are never imported.
// Call after miners have been discovered and paired.
func (s *Service) CompleteImport(ctx context.Context, req *pb.CompleteImportRequest) (*pb.CompleteImportResponse, error) {
	info, err := session.GetInfo(ctx)
	if err != nil {
		return nil, err
	}
	orgID := info.OrganizationID
	if req.ImportPools {
		return nil, fleeterror.NewFailedPreconditionError("Foreman does not provide pool passwords. Import without pools, then create complete pool configurations in Fleet.")
	}

	clients, err := s.fetchForemanData(ctx, req.Credentials, req.ImportGroups, req.ImportRacks)
	if err != nil {
		return nil, err
	}
	miners := minersOf(clients)

	// If an allowlist is provided, filter Foreman miners to only those whose
	// paired Fleet device is in the list. This scopes groups, racks, names,
	// and collection assignments to the selected subset.
	if len(req.PairedDeviceIdentifiers) > 0 {
		miners, err = s.filterMinersByAllowlist(ctx, orgID, miners, req.PairedDeviceIdentifiers)
		if err != nil {
			return nil, err
		}
		selected := make(map[int]bool, len(miners))
		for _, m := range miners {
			selected[m.ID] = true
		}
		for i := range clients {
			clients[i].miners = slices.DeleteFunc(clients[i].miners, func(m foreman.Miner) bool { return !selected[m.ID] })
		}
	}

	data := normalizeForemanClients(clients)

	// When importing a subset of miners, prune racks to only those referenced
	// by the filtered miners. Groups are kept since users may explicitly request them.
	if len(req.PairedDeviceIdentifiers) > 0 {
		data.PruneUnreferencedRacks()
	}

	if !req.ImportGroups {
		data.Groups = nil
	}
	if !req.ImportRacks {
		data.Racks = nil
	}
	// Tags are in the miner records, thus they need no additional Foreman request.
	// Tag groups come after the site map groups. If a tag and a site map group
	// have the same name, the tag adds its miners to that group.
	if req.ImportTags {
		data.Groups = append(data.Groups, tagGroups(miners)...)
	}

	result := s.importer.Import(ctx, orgID, data)

	var tagGroupsCreated int32
	for _, sourceID := range result.CreatedGroupSourceIDs {
		if strings.HasPrefix(sourceID, tagGroupSourcePrefix) {
			tagGroupsCreated++
		}
	}

	return &pb.CompleteImportResponse{
		PoolsCreated:     result.PoolsCreated,
		GroupsCreated:    result.GroupsCreated - tagGroupsCreated,
		RacksCreated:     result.RacksCreated,
		DevicesAssigned:  result.DevicesAssigned,
		WorkerNamesSet:   result.WorkerNamesSet,
		MinerNamesSet:    result.MinerNamesSet,
		TagGroupsCreated: tagGroupsCreated,
	}, nil
}
