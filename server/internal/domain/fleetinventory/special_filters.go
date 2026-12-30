package fleetinventory

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/fleetinventory/v1"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/fleetmanagement"
	"github.com/block/proto-fleet/server/internal/domain/stores/interfaces"
	"github.com/block/proto-fleet/server/internal/infrastructure/networking"
)

type specialFilter struct {
	PoolConfigurationIDs []string            `json:"pool_configuration_ids"`
	NoFacility           bool                `json:"no_facility"`
	NoGroup              bool                `json:"no_group"`
	MinerOnly            bool                `json:"miner_only"`
	Issues               []int32             `json:"issues"`
	BuildingIDs          []int64             `json:"building_ids"`
	NoBuilding           bool                `json:"no_building"`
	NoRack               bool                `json:"no_rack"`
	Zones                []*commonpb.ZoneKey `json:"zones"`
	States               []string            `json:"states"`
	Models               []string            `json:"models"`
	Firmware             []string            `json:"firmware"`
	Pairing              []string            `json:"pairing"`
	Status               []string            `json:"status"`
	Groups               []int64             `json:"groups"`
	Racks                []int64             `json:"racks"`
	Sites                []int64             `json:"sites"`
	Unassigned           bool                `json:"unassigned"`
	SearchTerms          []assetSearchTerm   `json:"search_terms,omitempty"`
	CIDRs                []string            `json:"cidrs"`
	IPRanges             []ipRange           `json:"ip_ranges"`
	Ranges               []telemetryRange    `json:"ranges"`
}

type assetSearchTerm struct {
	Term       string `json:"term"`
	CompactMAC string `json:"compact_mac,omitempty"`
}

var macSeparators = strings.NewReplacer(":", "", "-", "", ".", "")

func newAssetSearchTerm(term string) assetSearchTerm {
	q := assetSearchTerm{Term: term}
	// Accept both dotted formats and keep partial searches literal.
	compact := macSeparators.Replace(term)
	if len(compact) == 12 && networking.NormalizeMAC(compact) != "" {
		q.CompactMAC = strings.ToLower(compact)
	}
	return q
}

type ipRange struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

var supportedStates = []string{"active", "inactive", "offline", "error", "maintenance", "updating", "needs_mining_pool", "reboot_required", "unknown"}

func (s *Service) specialFilters(ctx context.Context, orgID int64, req *pb.ListInventoryRequest) ([]byte, error) {
	f := specialFilter{PoolConfigurationIDs: req.PoolConfigurationIds, NoFacility: req.IncludeNoFacility, NoGroup: req.IncludeNoGroup, BuildingIDs: req.BuildingIds, NoBuilding: req.IncludeNoBuilding, NoRack: req.IncludeNoRack, Zones: req.ZoneKeys, States: req.States}
	invalid := fleeterror.NewInvalidArgumentError("filters are invalid for this inventory view")
	if len(f.PoolConfigurationIDs) > 1024 || ((len(f.PoolConfigurationIDs) > 0 || req.Sort == pb.InventorySort_INVENTORY_SORT_POOL_CONFIGURATION) && req.View != pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS) {
		return nil, invalid
	}
	for _, id := range f.PoolConfigurationIDs {
		if len(id) == 0 || len(id) > 128 {
			return nil, invalid
		}
	}
	if (f.NoFacility && req.View == pb.InventoryView_INVENTORY_VIEW_FACILITIES) || (f.NoGroup && req.View != pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS) {
		return nil, invalid
	}
	if req.Sort == pb.InventorySort_INVENTORY_SORT_ZONE && req.View != pb.InventoryView_INVENTORY_VIEW_EQUIPMENT_GROUPS {
		return nil, invalid
	}
	if len(f.BuildingIDs) > 1024 || len(f.Zones) > 1024 || len(req.ErrorComponentTypes) > 16 || len(f.States) > len(supportedStates) {
		return nil, invalid
	}
	if req.View == pb.InventoryView_INVENTORY_VIEW_FACILITIES && (len(f.BuildingIDs) > 0 || f.NoBuilding || len(f.Zones) > 0) {
		return nil, invalid
	}
	if req.View != pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS && (req.MinerFilter != nil || f.NoRack || len(f.States) > 0 || (req.Sort >= pb.InventorySort_INVENTORY_SORT_MODEL && req.Sort <= pb.InventorySort_INVENTORY_SORT_WORKER_NAME)) {
		return nil, invalid
	}
	for _, id := range f.BuildingIDs {
		if id <= 0 {
			return nil, invalid
		}
	}
	for _, z := range f.Zones {
		if z == nil || z.BuildingId < 0 || strings.TrimSpace(z.Zone) == "" {
			return nil, invalid
		}
	}
	for _, c := range req.ErrorComponentTypes {
		if c < 1 || c > 6 {
			return nil, invalid
		}
		f.Issues = append(f.Issues, int32(c))
	}
	for _, state := range f.States {
		if !slices.Contains(supportedStates, state) {
			return nil, invalid
		}
	}
	// The Fleet UI sends one term. API callers can combine both fields with AND.
	if req.View == pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS && req.SearchQuery != "" {
		f.SearchTerms = append(f.SearchTerms, newAssetSearchTerm(req.SearchQuery))
	}
	if req.MinerFilter != nil {
		// Validate with the existing parser so subnet normalization, placement
		// validation, and numeric range behavior do not diverge between APIs.
		m, err := fleetmanagement.ParseListFilter(ctx, orgID, req.MinerFilter, s.buildings)
		if err != nil {
			return nil, err
		}
		// Outer placement/issue filters would require two independent OR groups.
		// Reject that ambiguous shape; callers put those fields in the miner filter.
		if len(f.BuildingIDs) > 0 || f.NoBuilding || f.NoRack || len(f.Zones) > 0 || len(f.Issues) > 0 {
			return nil, invalid
		}
		f.Models = m.ModelNames
		f.Firmware = m.FirmwareVersions
		f.Groups = m.GroupIDs
		f.Racks = m.RackIDs
		f.BuildingIDs = m.BuildingIDs
		f.NoBuilding = m.IncludeNoBuilding
		f.NoRack = m.IncludeNoRack
		f.Sites = m.SiteIDs
		f.Unassigned = m.IncludeUnassigned
		if m.SearchQuery != "" && m.SearchQuery != req.SearchQuery {
			f.SearchTerms = append(f.SearchTerms, newAssetSearchTerm(m.SearchQuery))
		}
		for _, z := range m.ZoneKeys {
			f.Zones = append(f.Zones, &commonpb.ZoneKey{BuildingId: z.BuildingID, Zone: z.Zone})
		}
		for _, c := range m.ErrorComponentTypes {
			f.Issues = append(f.Issues, int32(c)) //nolint:gosec // ParseListFilter maps to the bounded component enum (0..4).
		}
		for _, status := range m.DeviceStatusFilter {
			f.Status = append(f.Status, strings.ToUpper(status.String()))
		}
		for _, p := range m.PairingStatuses {
			if p != 0 {
				f.Pairing = append(f.Pairing, strings.TrimPrefix(p.String(), "PAIRING_STATUS_"))
			}
		}
		for _, cidr := range m.IPCIDRs {
			f.CIDRs = append(f.CIDRs, cidr.String())
		}
		for _, r := range m.IPRanges {
			f.IPRanges = append(f.IPRanges, ipRange{r.Start.String(), r.End.String()})
		}
		for _, r := range m.NumericRanges {
			f.Ranges = append(f.Ranges, telemetryRange{int32(r.Field), r.Min, r.Max, r.MinInclusive, r.MaxInclusive}) //nolint:gosec // ParseListFilter validates fields 1..6.
		}
		// Every listed miner already has a visible pairing status, so a filter
		// that includes all of them restricts nothing. Clients send that set
		// by default; drop it so it does not exclude modules.
		if coversVisiblePairing(f.Pairing) {
			f.Pairing = nil
		}
		// SQL maps status onto module state. Other miner-filter shapes keep
		// the miner-only result.
		f.MinerOnly = len(f.Status) == 0 || hasMinerOnlyFacet(f)
	}
	if f.NoGroup && len(f.Zones) > 0 {
		return nil, fleeterror.NewInvalidArgumentError("unassigned groups cannot be combined with zone filters")
	}
	// SQL coalesces omitted slices to empty arrays.
	b, err := json.Marshal(f)
	if err != nil {
		return nil, fmt.Errorf("encode inventory filters: %w", err)
	}
	return b, nil
}

// visiblePairingStatuses are the pairing statuses that the mining-asset list
// admits. narrowsPairing in client/src/protoFleet/api/fleetInventory.ts uses
// the same rule.
var visiblePairingStatuses = []string{"PAIRED", "AUTHENTICATION_NEEDED", "DEFAULT_PASSWORD"}

func coversVisiblePairing(pairing []string) bool {
	for _, status := range visiblePairingStatuses {
		if !slices.Contains(pairing, status) {
			return false
		}
	}
	return true
}

// hasMinerOnlyFacet reports whether the filter has a facet that only miners
// have. Site, search, status, and hashrate/efficiency/power/temperature
// ranges also apply to modules. Keep this list in step with hasMinerOnlyField
// in client/src/protoFleet/api/fleetInventory.ts.
func hasMinerOnlyFacet(f specialFilter) bool {
	return len(f.Models) > 0 || len(f.Firmware) > 0 || len(f.Pairing) > 0 ||
		len(f.Groups) > 0 || len(f.Racks) > 0 || len(f.BuildingIDs) > 0 || f.NoBuilding || f.NoRack ||
		len(f.Zones) > 0 || len(f.Issues) > 0 || len(f.CIDRs) > 0 || len(f.IPRanges) > 0 ||
		slices.ContainsFunc(f.Ranges, isMinerOnlyRange)
}

// Modules report no voltage or current.
func isMinerOnlyRange(r telemetryRange) bool {
	field := interfaces.NumericFilterField(r.Field)
	return field == interfaces.NumericFilterFieldVoltageV || field == interfaces.NumericFilterFieldCurrentA
}
