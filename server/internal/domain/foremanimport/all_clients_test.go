package foremanimport

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	collectionpb "github.com/block/proto-fleet/server/generated/grpc/collection/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/foremanimport/v1"
	"github.com/block/proto-fleet/server/internal/infrastructure/foreman"
)

// keyOnly is the credentials of a caller that gives no Foreman client ID.
func keyOnly() *pb.ForemanCredentials {
	return &pb.ForemanCredentials{ApiKey: "key"}
}

// newAllClientsImportService returns a service for the import that the Add
// miners flow uses. That import sets the worker name and the name of each
// paired miner.
func newAllClientsImportService(t *testing.T, account *fakeForeman, paired ...[]foreman.Miner) (*Service, *fakeCollectionManager, context.Context) {
	t.Helper()
	svc, collections, _, deviceStore, ctx := newImportServiceWithStore(t, account, newFakeAccounts(), paired...)
	deviceStore.EXPECT().InitializeWorkerName(gomock.Any(), int64(1), gomock.Any(), gomock.Any()).Return(true, nil).AnyTimes()
	deviceStore.EXPECT().UpdateDeviceCustomNames(gomock.Any(), int64(1), gomock.Any()).Return(nil).AnyTimes()
	return svc, collections, ctx
}

// inRack puts the miners in the Foreman rack.
func inRack(rackID int, miners []foreman.Miner) []foreman.Miner {
	for i := range miners {
		miners[i].Location = &foreman.MinerLocation{RackID: rackID, Row: 0, Index: i}
	}
	return miners
}

// devicesOf returns the devices that the import put in each new collection of
// the type. The key is the label of the collection.
func devicesOf(collections *fakeCollectionManager, collectionType collectionpb.CollectionType) map[string][]string {
	devices := map[string][]string{}
	for _, req := range collections.createdRequests {
		if req.GetType() == collectionType {
			devices[req.GetLabel()] = req.GetDeviceSelector().GetDeviceList().GetDeviceIdentifiers()
		}
	}
	return devices
}

func TestImportFromForeman_WithoutClientIDReturnsMinersOfAllClients(t *testing.T) {
	// Arrange
	account := &fakeForeman{
		clients: []foreman.ClientInfo{{ID: 1, Name: "Own fleet", Type: "private"}, {ID: 2, Name: "Acme", Type: "colo"}, {ID: 3, Name: "Empty", Type: "colo"}},
		miners:  map[string][]foreman.Miner{"1": testMiners(1, 2), "2": testMiners(10, 3)},
	}
	svc, _, ctx := newAllClientsImportService(t, account)

	// Act
	all, allErr := svc.ImportFromForeman(ctx, &pb.ImportFromForemanRequest{Credentials: keyOnly()})
	one, oneErr := svc.ImportFromForeman(ctx, &pb.ImportFromForemanRequest{Credentials: &pb.ForemanCredentials{ApiKey: "key", ClientId: "2"}})

	// Assert
	require.NoError(t, allErr)
	names := make([]string, len(all.Miners))
	for i, m := range all.Miners {
		names[i] = m.Name
	}
	assert.Equal(t, []string{"miner-1", "miner-2", "miner-10", "miner-11", "miner-12"}, names)
	require.NoError(t, oneErr)
	assert.Len(t, one.Miners, 3, "a client ID limits the import to that Foreman client")
}

func TestCompleteImport_WithoutClientIDKeepsRacksOfEachClientApart(t *testing.T) {
	// Arrange: the two Foreman clients use the same rack ID and group ID.
	own, acme := inRack(7, testMiners(1, 2)), inRack(7, testMiners(10, 1, "row-a"))
	groupID := 5
	account := &fakeForeman{
		clients: []foreman.ClientInfo{{ID: 1, Name: "Own fleet", Type: "private"}, {ID: 2, Name: "Acme", Type: "colo"}},
		miners:  map[string][]foreman.Miner{"1": own, "2": acme},
		groups: map[string][]foreman.SiteMapGroup{
			"1": {{ID: 5, Name: "Building A"}},
			"2": {{ID: 5, Name: "Building B"}},
		},
		racks: map[string][]foreman.SiteMapRack{
			"1": {{ID: 7, Name: "Rack A1", GroupID: &groupID}},
			"2": {{ID: 7, Name: "Rack B1", GroupID: &groupID}},
		},
	}
	svc, collections, ctx := newAllClientsImportService(t, account, own, acme)

	// Act
	resp, err := svc.CompleteImport(ctx, &pb.CompleteImportRequest{
		Credentials: keyOnly(), ImportGroups: true, ImportRacks: true, ImportTags: true,
	})

	// Assert
	require.NoError(t, err)
	assert.Equal(t, int32(2), resp.RacksCreated)
	assert.Equal(t, int32(2), resp.GroupsCreated)
	assert.Equal(t, int32(1), resp.TagGroupsCreated)
	assert.Equal(t, map[string][]string{"Rack A1": {"device-1", "device-2"}, "Rack B1": {"device-10"}},
		devicesOf(collections, collectionpb.CollectionType_COLLECTION_TYPE_RACK))
	assert.Equal(t, map[string][]string{"Building A": {"device-1", "device-2"}, "Building B": {"device-10"}, "row-a": {"device-10"}},
		devicesOf(collections, collectionpb.CollectionType_COLLECTION_TYPE_GROUP))
}

func TestCompleteImport_WithoutClientIDImportsOnlyThePairedSelection(t *testing.T) {
	// Arrange
	own, acme := inRack(7, testMiners(1, 2)), inRack(8, testMiners(10, 2))
	account := &fakeForeman{
		clients: []foreman.ClientInfo{{ID: 1, Name: "Own fleet"}, {ID: 2, Name: "Acme"}},
		miners:  map[string][]foreman.Miner{"1": own, "2": acme},
		racks:   map[string][]foreman.SiteMapRack{"1": {{ID: 7, Name: "Rack A1"}}, "2": {{ID: 8, Name: "Rack B1"}}},
	}
	svc, collections, ctx := newAllClientsImportService(t, account, own, acme)

	// Act: the user paired one miner of the second Foreman client.
	resp, err := svc.CompleteImport(ctx, &pb.CompleteImportRequest{
		Credentials: keyOnly(), ImportRacks: true, PairedDeviceIdentifiers: []string{"device-11"},
	})

	// Assert
	require.NoError(t, err)
	assert.Equal(t, int32(1), resp.RacksCreated)
	assert.Equal(t, map[string][]string{"Rack B1": {"device-11"}},
		devicesOf(collections, collectionpb.CollectionType_COLLECTION_TYPE_RACK))
}

func TestCompleteImport_WithoutClientIDChangesNothingWhenOneClientFails(t *testing.T) {
	// Arrange
	own := inRack(7, testMiners(1, 2))
	account := &fakeForeman{
		clients:   []foreman.ClientInfo{{ID: 1, Name: "Own fleet"}, {ID: 2, Name: "Acme"}},
		miners:    map[string][]foreman.Miner{"1": own},
		racks:     map[string][]foreman.SiteMapRack{"1": {{ID: 7, Name: "Rack A1"}}},
		minersErr: map[string]error{"2": errors.New("connection reset")},
	}
	svc, collections, ctx := newAllClientsImportService(t, account, own)

	// Act
	_, err := svc.CompleteImport(ctx, &pb.CompleteImportRequest{Credentials: keyOnly(), ImportRacks: true})

	// Assert
	require.Error(t, err)
	assert.Zero(t, collections.collectionsCreated, "the import must not start on the data of a part of the clients")
}
