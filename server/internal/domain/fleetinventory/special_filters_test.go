package fleetinventory

import (
	"encoding/json"
	"testing"

	pb "github.com/block/proto-fleet/server/generated/grpc/fleetinventory/v1"
	fleetpb "github.com/block/proto-fleet/server/generated/grpc/fleetmanagement/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func TestSpecialFiltersCanonicalStates(t *testing.T) {
	states := []string{"active", "inactive", "offline", "error", "maintenance", "updating", "needs_mining_pool", "reboot_required", "unknown"}
	service := &Service{}
	for _, n := range []int{8, 9} {
		_, err := service.specialFilters(t.Context(), 1, &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, States: states[:n]})
		require.NoError(t, err)
	}
	for _, invalid := range [][]string{{"hashing"}, {"invalid"}, append(append([]string{}, states...), "active")} {
		_, err := service.specialFilters(t.Context(), 1, &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, States: invalid})
		require.Error(t, err)
	}
}

func TestSpecialFiltersMinerOnly(t *testing.T) {
	needsAttention := []fleetpb.DeviceStatus{fleetpb.DeviceStatus_DEVICE_STATUS_ERROR}
	visible := []fleetpb.PairingStatus{fleetpb.PairingStatus_PAIRING_STATUS_PAIRED, fleetpb.PairingStatus_PAIRING_STATUS_AUTHENTICATION_NEEDED, fleetpb.PairingStatus_PAIRING_STATUS_DEFAULT_PASSWORD}
	numeric := func(field fleetpb.NumericField) []*fleetpb.NumericRangeFilter {
		return []*fleetpb.NumericRangeFilter{{Field: field, Min: wrapperspb.Double(1)}}
	}
	for _, tc := range []struct {
		name   string
		filter *fleetpb.MinerListFilter
		want   bool
	}{
		{"status only", &fleetpb.MinerListFilter{DeviceStatus: needsAttention}, false},
		{"status with every visible pairing status", &fleetpb.MinerListFilter{DeviceStatus: needsAttention, PairingStatuses: visible}, false},
		{"status with site and search", &fleetpb.MinerListFilter{DeviceStatus: needsAttention, SiteIds: []int64{4}, SearchQuery: "ct1"}, false},
		{"status with hashrate range", &fleetpb.MinerListFilter{DeviceStatus: needsAttention, NumericRanges: numeric(fleetpb.NumericField_NUMERIC_FIELD_HASHRATE_THS)}, false},
		{"status with temperature range", &fleetpb.MinerListFilter{DeviceStatus: needsAttention, NumericRanges: numeric(fleetpb.NumericField_NUMERIC_FIELD_TEMPERATURE_C)}, false},
		{"status with voltage range", &fleetpb.MinerListFilter{DeviceStatus: needsAttention, NumericRanges: numeric(fleetpb.NumericField_NUMERIC_FIELD_VOLTAGE_V)}, true},
		{"status with current range", &fleetpb.MinerListFilter{DeviceStatus: needsAttention, NumericRanges: numeric(fleetpb.NumericField_NUMERIC_FIELD_CURRENT_A)}, true},
		{"status with narrower pairing", &fleetpb.MinerListFilter{DeviceStatus: needsAttention, PairingStatuses: []fleetpb.PairingStatus{fleetpb.PairingStatus_PAIRING_STATUS_PAIRED}}, true},
		{"status with model", &fleetpb.MinerListFilter{DeviceStatus: needsAttention, Models: []string{"S21"}}, true},
		{"site without status", &fleetpb.MinerListFilter{SiteIds: []int64{4}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			encoded, err := (&Service{}).specialFilters(t.Context(), 1, &pb.ListInventoryRequest{View: pb.InventoryView_INVENTORY_VIEW_MINING_ASSETS, MinerFilter: tc.filter})
			require.NoError(t, err)
			var decoded specialFilter
			require.NoError(t, json.Unmarshal(encoded, &decoded))
			require.Equal(t, tc.want, decoded.MinerOnly)
		})
	}
}
