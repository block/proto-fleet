package fleetimport

import (
	"context"
	"fmt"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	collectionpb "github.com/block/proto-fleet/server/generated/grpc/collection/v1"
	"github.com/block/proto-fleet/server/internal/domain/collection"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/stores/interfaces"
	"github.com/block/proto-fleet/server/internal/domain/stores/interfaces/mocks"
	"github.com/block/proto-fleet/server/internal/infrastructure/networking"
)

// limitedGroups is a collection manager that accepts no more devices in one
// request than the collection service accepts. It records the members of
// each group.
type limitedGroups struct {
	existing []*collectionpb.DeviceCollection
	nextID   int64

	members  map[int64]map[string]bool
	requests []int
}

func (f *limitedGroups) accept(groupID int64, deviceIDs []string) (int, error) {
	f.requests = append(f.requests, len(deviceIDs))
	if len(deviceIDs) > maxDevicesPerRequest {
		return 0, fleeterror.NewInvalidArgumentErrorf("device_identifiers exceeds maximum of %d values", maxDevicesPerRequest)
	}
	if f.members == nil {
		f.members = map[int64]map[string]bool{}
	}
	if f.members[groupID] == nil {
		f.members[groupID] = map[string]bool{}
	}
	added := 0
	for _, id := range deviceIDs {
		if !f.members[groupID][id] {
			f.members[groupID][id] = true
			added++
		}
	}
	return added, nil
}

func (f *limitedGroups) ListCollections(_ context.Context, req *collectionpb.ListCollectionsRequest) (*collectionpb.ListCollectionsResponse, error) {
	var out []*collectionpb.DeviceCollection
	for _, c := range f.existing {
		if c.Type == req.Type {
			out = append(out, c)
		}
	}
	return &collectionpb.ListCollectionsResponse{Collections: out}, nil
}

func (f *limitedGroups) CreateCollection(_ context.Context, req *collectionpb.CreateCollectionRequest) (*collectionpb.CreateCollectionResponse, error) {
	groupID := f.nextID + 1
	added, err := f.accept(groupID, req.GetDeviceSelector().GetDeviceList().GetDeviceIdentifiers())
	if err != nil {
		return nil, err
	}
	f.nextID = groupID
	return &collectionpb.CreateCollectionResponse{
		Collection: &collectionpb.DeviceCollection{Id: groupID, Type: req.Type, Label: req.Label},
		AddedCount: int32(added), //nolint:gosec // test value
	}, nil
}

func (f *limitedGroups) AddDevicesToGroup(_ context.Context, params collection.AddDevicesToGroupParams) (*collection.AddDevicesToGroupResult, error) {
	added, err := f.accept(params.TargetGroupID, params.DeviceSelector.GetDeviceList().GetDeviceIdentifiers())
	if err != nil {
		return nil, err
	}
	return &collection.AddDevicesToGroupResult{AddedCount: int64(added)}, nil
}

func (f *limitedGroups) AssignDevicesToRack(context.Context, collection.AssignDevicesToRackParams) (*collection.AssignDevicesToRackResult, error) {
	return &collection.AssignDevicesToRackResult{}, nil
}

// largeGroupImport returns import data for one group that has count paired
// miners as direct members, and an importer that finds each miner.
func largeGroupImport(t *testing.T, groups *limitedGroups, count int) (*Importer, *ImportData) {
	t.Helper()
	data := &ImportData{Groups: []ImportGroup{{SourceID: "tag:row-a", Name: "row-a", SkipIfEmpty: true}}}
	devices := make(map[string]*interfaces.PairedDeviceInfo, count)
	for n := range count {
		mac := fmt.Sprintf("02:00:00:%02x:%02x:%02x", n>>16&0xff, n>>8&0xff, n&0xff)
		sourceID := strconv.Itoa(n + 1)
		data.Miners = append(data.Miners, ImportMiner{SourceID: sourceID, MAC: mac})
		data.Groups[0].MinerSourceIDs = append(data.Groups[0].MinerSourceIDs, sourceID)
		devices[networking.NormalizeMAC(mac)] = &interfaces.PairedDeviceInfo{DeviceIdentifier: "device-" + sourceID}
	}
	deviceStore := mocks.NewMockDeviceStore(gomock.NewController(t))
	deviceStore.EXPECT().GetPairedDevicesByMACAddresses(gomock.Any(), gomock.Any(), int64(1)).Return(devices, nil)
	return NewImporter(nil, groups, deviceStore), data
}

// createGroups creates the groups of data and returns the source IDs of the
// groups that the importer created.
func createGroups(importer *Importer, data *ImportData) []string {
	ctx := context.Background()
	created, _, _ := importer.createGroupsAndRacks(ctx, 1, data, importer.resolveMACToDevice(ctx, 1, data.Miners))
	return created
}

func TestCreateGroupsAndRacks_NewGroupWithMoreMembersThanOneRequestHolds(t *testing.T) {
	// Arrange
	const members = 2*maxDevicesPerRequest + 500
	groups := &limitedGroups{}
	importer, data := largeGroupImport(t, groups, members)

	// Act
	created := createGroups(importer, data)

	// Assert
	require.Equal(t, []string{"tag:row-a"}, created)
	assert.Len(t, groups.members[1], members)
	assert.Equal(t, []int{maxDevicesPerRequest, maxDevicesPerRequest, 500}, groups.requests)
}

func TestCreateGroupsAndRacks_ExistingGroupWithMoreMembersThanOneRequestHolds(t *testing.T) {
	// Arrange
	const members = maxDevicesPerRequest + 1
	groups := &limitedGroups{existing: []*collectionpb.DeviceCollection{
		{Id: 7, Type: collectionpb.CollectionType_COLLECTION_TYPE_GROUP, Label: "row-a"},
	}}
	importer, data := largeGroupImport(t, groups, members)

	// Act
	created := createGroups(importer, data)

	// Assert
	assert.Empty(t, created)
	assert.Len(t, groups.members[7], members)
	assert.Equal(t, []int{maxDevicesPerRequest, 1}, groups.requests)
}
