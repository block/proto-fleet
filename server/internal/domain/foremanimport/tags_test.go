package foremanimport

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	collectionpb "github.com/block/proto-fleet/server/generated/grpc/collection/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/foremanimport/v1"
	"github.com/block/proto-fleet/server/internal/domain/fleetimport"
	"github.com/block/proto-fleet/server/internal/domain/stores/interfaces"
	"github.com/block/proto-fleet/server/internal/domain/stores/interfaces/mocks"
	"github.com/block/proto-fleet/server/internal/infrastructure/foreman"
	"github.com/block/proto-fleet/server/internal/testutil"
)

func TestTagGroups(t *testing.T) {
	// Arrange
	tooLong := strings.Repeat("x", maxGroupLabelLength+1)
	miners := []foreman.Miner{
		{ID: 1, Tags: []string{"row-a", "replace-fan"}},
		{ID: 2, Tags: []string{" row-a ", "row-a", "", "   "}},
		{ID: 3, Tags: []string{tooLong}},
		{ID: 4},
	}

	// Act
	groups := tagGroups(miners)

	// Assert
	assert.Equal(t, []fleetimport.ImportGroup{
		{
			SourceID:       "tag:replace-fan",
			Name:           "replace-fan",
			Description:    tagGroupDescription,
			MinerSourceIDs: []string{"1"},
			SkipIfEmpty:    true,
		},
		{
			SourceID:       "tag:row-a",
			Name:           "row-a",
			Description:    tagGroupDescription,
			MinerSourceIDs: []string{"1", "2"},
			SkipIfEmpty:    true,
		},
	}, groups)
}

func TestTagGroups_NoTags(t *testing.T) {
	assert.Empty(t, tagGroups([]foreman.Miner{{ID: 1}, {ID: 2, Tags: []string{}}}))
}

// newTagImportService makes a service with test doubles. The device store
// reports the given MAC addresses as paired devices.
func newTagImportService(t *testing.T, client *mockForemanClient, paired map[string]string) (*Service, *fakeCollectionManager) {
	t.Helper()
	ctrl := gomock.NewController(t)
	collectionMgr := &fakeCollectionManager{}
	deviceStore := mocks.NewMockDeviceStore(ctrl)

	devices := make(map[string]*interfaces.PairedDeviceInfo, len(paired))
	for mac, deviceIdentifier := range paired {
		devices[mac] = &interfaces.PairedDeviceInfo{DeviceIdentifier: deviceIdentifier, MacAddress: mac}
	}
	deviceStore.EXPECT().
		GetPairedDevicesByMACAddresses(gomock.Any(), gomock.Any(), int64(1)).
		Return(devices, nil).AnyTimes()
	deviceStore.EXPECT().
		InitializeWorkerName(gomock.Any(), int64(1), gomock.Any(), gomock.Any()).
		Return(false, nil).AnyTimes()

	svc := NewService(&fakePoolCreator{}, collectionMgr, deviceStore)
	svc.newClient = func(_, _ string) ForemanClient { return client }
	return svc, collectionMgr
}

func TestCompleteImport_ImportsTagsAsGroups(t *testing.T) {
	// Arrange
	client := &mockForemanClient{
		miners: []foreman.Miner{
			{ID: 1, IP: "10.0.0.1", MAC: "AA:BB:CC:DD:EE:01", Tags: []string{"replace-fan", "row-a"}},
			{ID: 2, IP: "10.0.0.2", MAC: "AA:BB:CC:DD:EE:02", Tags: []string{"row-a"}},
			// This miner is not paired, thus its tag gets no group.
			{ID: 3, IP: "10.0.0.3", MAC: "AA:BB:CC:DD:EE:03", Tags: []string{"not-paired"}},
		},
	}
	svc, collectionMgr := newTagImportService(t, client, map[string]string{
		"AA:BB:CC:DD:EE:01": "fleet-device-1",
		"AA:BB:CC:DD:EE:02": "fleet-device-2",
	})
	ctx := testutil.MockAuthContextForTesting(context.Background(), 1, 1)

	// Act
	resp, err := svc.CompleteImport(ctx, &pb.CompleteImportRequest{
		Credentials: &pb.ForemanCredentials{ApiKey: "key", ClientId: "1"},
		ImportTags:  true,
	})

	// Assert
	require.NoError(t, err)
	assert.Equal(t, int32(2), resp.TagGroupsCreated)
	assert.Zero(t, resp.GroupsCreated, "tag groups are not included in groups_created")
	assert.Zero(t, resp.RacksCreated)

	require.Len(t, collectionMgr.createdRequests, 2)
	replaceFan, rowA := collectionMgr.createdRequests[0], collectionMgr.createdRequests[1]
	assert.Equal(t, collectionpb.CollectionType_COLLECTION_TYPE_GROUP, replaceFan.Type)
	assert.Equal(t, "replace-fan", replaceFan.Label)
	assert.Equal(t, tagGroupDescription, replaceFan.Description)
	assert.Equal(t, []string{"fleet-device-1"}, replaceFan.DeviceSelector.GetDeviceList().DeviceIdentifiers)
	assert.Equal(t, "row-a", rowA.Label)
	assert.Equal(t, []string{"fleet-device-1", "fleet-device-2"}, rowA.DeviceSelector.GetDeviceList().DeviceIdentifiers)
}

func TestCompleteImport_WithoutImportTagsCreatesNoTagGroups(t *testing.T) {
	// Arrange
	client := &mockForemanClient{
		miners: []foreman.Miner{
			{ID: 1, IP: "10.0.0.1", MAC: "AA:BB:CC:DD:EE:01", Tags: []string{"row-a"}},
		},
	}
	svc, collectionMgr := newTagImportService(t, client, map[string]string{"AA:BB:CC:DD:EE:01": "fleet-device-1"})
	ctx := testutil.MockAuthContextForTesting(context.Background(), 1, 1)

	// Act
	resp, err := svc.CompleteImport(ctx, &pb.CompleteImportRequest{
		Credentials:  &pb.ForemanCredentials{ApiKey: "key", ClientId: "1"},
		ImportGroups: true,
		ImportRacks:  true,
	})

	// Assert
	require.NoError(t, err)
	assert.Zero(t, resp.TagGroupsCreated)
	assert.Empty(t, collectionMgr.createdRequests)
}

func TestCompleteImport_TagWithNameOfSiteMapGroupAddsMinersToThatGroup(t *testing.T) {
	// Arrange
	groupID := 100
	client := &mockForemanClient{
		miners: []foreman.Miner{
			{
				ID: 1, IP: "10.0.0.1", MAC: "AA:BB:CC:DD:EE:01",
				Location: &foreman.MinerLocation{RackID: 200, Row: 0, Index: 0},
			},
			{ID: 2, IP: "10.0.0.2", MAC: "AA:BB:CC:DD:EE:02", Tags: []string{"row-a"}},
		},
		groups: []foreman.SiteMapGroup{{ID: groupID, Name: "row-a"}},
		racks:  []foreman.SiteMapRack{{ID: 200, Name: "Rack 1", GroupID: &groupID}},
	}
	svc, collectionMgr := newTagImportService(t, client, map[string]string{
		"AA:BB:CC:DD:EE:01": "fleet-device-1",
		"AA:BB:CC:DD:EE:02": "fleet-device-2",
	})
	ctx := testutil.MockAuthContextForTesting(context.Background(), 1, 1)

	// Act
	resp, err := svc.CompleteImport(ctx, &pb.CompleteImportRequest{
		Credentials:  &pb.ForemanCredentials{ApiKey: "key", ClientId: "1"},
		ImportGroups: true,
		ImportRacks:  true,
		ImportTags:   true,
	})

	// Assert
	require.NoError(t, err)
	assert.Equal(t, int32(1), resp.GroupsCreated)
	assert.Zero(t, resp.TagGroupsCreated, "the tag used the site map group")
	assert.Equal(t, int32(1), resp.RacksCreated)

	// One group and one rack are created. The tag does not create a second group.
	require.Len(t, collectionMgr.createdRequests, 2)
	assert.Equal(t, "row-a", collectionMgr.createdRequests[0].Label)
	assert.Equal(t, []string{"fleet-device-1"}, collectionMgr.createdRequests[0].DeviceSelector.GetDeviceList().DeviceIdentifiers)
	assert.Equal(t, "Rack 1", collectionMgr.createdRequests[1].Label)
	// The fake gives ID 1 to the first collection, which is the group "row-a".
	assert.Equal(t, map[int64][]string{1: {"fleet-device-2"}}, collectionMgr.addedToGroup)
}
