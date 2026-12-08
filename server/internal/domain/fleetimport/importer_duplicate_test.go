package fleetimport

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	collectionpb "github.com/block/proto-fleet/server/generated/grpc/collection/v1"
	"github.com/block/proto-fleet/server/internal/domain/collection"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/stores/interfaces"
	"github.com/block/proto-fleet/server/internal/domain/stores/interfaces/mocks"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	"github.com/block/proto-fleet/server/internal/infrastructure/networking"
)

// errCollectionExists is the error that the collection store returns for a
// name that is already in use.
var errCollectionExists = fleeterror.NewPlainError("a collection with this name already exists", connect.CodeAlreadyExists)

func TestIsDuplicateError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"service AlreadyExists error", errCollectionExists, true},
		{"wrapped service AlreadyExists error", fmt.Errorf("create collection: %w", errCollectionExists), true},
		{"PostgreSQL unique violation", &pgconn.PgError{Code: db.PGUniqueViolation}, true},
		{"service error with another code", fleeterror.NewInvalidArgumentError("label is required"), false},
		{"PostgreSQL error with another code", &pgconn.PgError{Code: "23503"}, false},
		{"plain error", errors.New("connection reset"), false},
		{"no error", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, isDuplicateError(tt.err))
		})
	}
}

// racingCollectionManager simulates collections that a different request
// creates after the importer lists the existing collections. The lists are
// empty until CreateCollection reports a duplicate. After that, the lists
// contain the collections.
type racingCollectionManager struct {
	createdByOther []*collectionpb.DeviceCollection
	raced          bool

	addCalls    []collection.AddDevicesToGroupParams
	assignCalls []collection.AssignDevicesToRackParams
}

func (m *racingCollectionManager) ListCollections(_ context.Context, req *collectionpb.ListCollectionsRequest) (*collectionpb.ListCollectionsResponse, error) {
	resp := &collectionpb.ListCollectionsResponse{}
	if !m.raced {
		return resp, nil
	}
	for _, c := range m.createdByOther {
		if c.Type == req.Type {
			resp.Collections = append(resp.Collections, c)
		}
	}
	return resp, nil
}

func (m *racingCollectionManager) CreateCollection(_ context.Context, _ *collectionpb.CreateCollectionRequest) (*collectionpb.CreateCollectionResponse, error) {
	m.raced = true
	return nil, errCollectionExists
}

func (m *racingCollectionManager) AddDevicesToGroup(_ context.Context, params collection.AddDevicesToGroupParams) (*collection.AddDevicesToGroupResult, error) {
	m.addCalls = append(m.addCalls, params)
	return &collection.AddDevicesToGroupResult{
		AddedCount: int64(len(params.DeviceSelector.GetDeviceList().GetDeviceIdentifiers())),
	}, nil
}

func (m *racingCollectionManager) AssignDevicesToRack(_ context.Context, params collection.AssignDevicesToRackParams) (*collection.AssignDevicesToRackResult, error) {
	m.assignCalls = append(m.assignCalls, params)
	return &collection.AssignDevicesToRackResult{
		AssignedCount:      int64(len(params.DeviceIdentifiers)),
		NewlyAssignedCount: int64(len(params.DeviceIdentifiers)),
	}, nil
}

// TestImporter_DuplicateCollection_AssignsDevicesToExistingCollection confirms
// that the importer recognizes the duplicate error of the collection service.
// When a group or a rack with the same name appears during the import, the
// importer must put the devices in that collection and must not drop them.
func TestImporter_DuplicateCollection_AssignsDevicesToExistingCollection(t *testing.T) {
	ctrl := gomock.NewController(t)

	mac1 := "aa:bb:cc:dd:ee:01"
	mac2 := "aa:bb:cc:dd:ee:02"
	norm := networking.NormalizeMAC

	deviceStore := mocks.NewMockDeviceStore(ctrl)
	deviceStore.EXPECT().
		GetPairedDevicesByMACAddresses(gomock.Any(), gomock.Any(), int64(1)).
		Return(map[string]*interfaces.PairedDeviceInfo{
			norm(mac1): {DeviceIdentifier: "device-1", MacAddress: norm(mac1)},
			norm(mac2): {DeviceIdentifier: "device-2", MacAddress: norm(mac2)},
		}, nil)
	deviceStore.EXPECT().
		InitializeWorkerName(gomock.Any(), int64(1), gomock.Any(), gomock.Any()).AnyTimes().
		Return(true, nil)

	cm := &racingCollectionManager{
		createdByOther: []*collectionpb.DeviceCollection{
			{Id: 7, Label: "group-A", Type: collectionpb.CollectionType_COLLECTION_TYPE_GROUP},
			{Id: 42, Label: "rack-A", Type: collectionpb.CollectionType_COLLECTION_TYPE_RACK},
		},
	}
	imp := &Importer{collectionManager: cm, deviceStore: deviceStore}

	result := imp.Import(t.Context(), 1, &ImportData{
		Miners: []ImportMiner{
			{SourceID: "m1", MAC: mac1, RackID: "r1"},
			{SourceID: "m2", MAC: mac2, RackID: "r1"},
		},
		Groups: []ImportGroup{{SourceID: "g1", Name: "group-A"}},
		Racks:  []ImportRack{{SourceID: "r1", Name: "rack-A", Rows: 1, Columns: 2, GroupID: "g1"}},
	})

	require.Len(t, cm.addCalls, 1, "the devices must go to the group that exists")
	assert.Equal(t, int64(7), cm.addCalls[0].TargetGroupID)
	assert.ElementsMatch(t, []string{"device-1", "device-2"},
		cm.addCalls[0].DeviceSelector.GetDeviceList().GetDeviceIdentifiers())

	require.Len(t, cm.assignCalls, 1, "the devices must go to the rack that exists")
	require.NotNil(t, cm.assignCalls[0].TargetRackID)
	assert.Equal(t, int64(42), *cm.assignCalls[0].TargetRackID)
	assert.ElementsMatch(t, []string{"device-1", "device-2"}, cm.assignCalls[0].DeviceIdentifiers)

	assert.Zero(t, result.GroupsCreated)
	assert.Zero(t, result.RacksCreated)
	assert.Equal(t, int32(4), result.DevicesAssigned)
}
