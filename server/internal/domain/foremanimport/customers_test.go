package foremanimport

import (
	"context"
	"fmt"
	"strconv"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	pb "github.com/block/proto-fleet/server/generated/grpc/foremanimport/v1"
	hostedpb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/block/proto-fleet/server/internal/domain/stores/interfaces"
	"github.com/block/proto-fleet/server/internal/domain/stores/interfaces/mocks"
	"github.com/block/proto-fleet/server/internal/infrastructure/foreman"
	"github.com/block/proto-fleet/server/internal/testutil"
)

const (
	hostAccountID = "00000000-0000-4000-8000-000000000001"
	acmeAccountID = "00000000-0000-4000-8000-0000000000a1"
)

// fakeForeman is a Foreman account that has one or more clients.
type fakeForeman struct {
	clients []foreman.ClientInfo
	miners  map[string][]foreman.Miner        // key: Foreman client ID
	groups  map[string][]foreman.SiteMapGroup // key: Foreman client ID
	racks   map[string][]foreman.SiteMapRack  // key: Foreman client ID
	// minersErr makes the miner list of a Foreman client fail.
	minersErr map[string]error
	calls     int
}

type fakeForemanClient struct {
	account  *fakeForeman
	clientID string
}

func (f *fakeForeman) factory() ForemanClientFactory {
	return func(_, clientID string) ForemanClient { return &fakeForemanClient{account: f, clientID: clientID} }
}

func (c *fakeForemanClient) ListClients(context.Context) ([]foreman.ClientInfo, error) {
	c.account.calls++
	return c.account.clients, nil
}

func (c *fakeForemanClient) ListMiners(context.Context) ([]foreman.Miner, error) {
	return c.account.miners[c.clientID], c.account.minersErr[c.clientID]
}

func (c *fakeForemanClient) ListSiteMapGroups(context.Context) ([]foreman.SiteMapGroup, error) {
	return c.account.groups[c.clientID], nil
}

func (c *fakeForemanClient) ListSiteMapRacks(context.Context) ([]foreman.SiteMapRack, error) {
	return c.account.racks[c.clientID], nil
}

// fakeAccounts is an in-memory stand-in for the hosted accounts service. As the
// real service does, AssignAssets accepts or rejects a request as a whole.
type fakeAccounts struct {
	children    []hostedaccounts.AccountSummary
	owner       map[int64]string // device ID to owner account ID; no entry: the host has the miner
	revision    map[int64]int64
	unavailable map[int64]bool
	rejected    map[int64]bool // devices that AssignAssets does not accept
	listErr     error
	createErr   error

	created     []string
	assignSizes []int
}

func newFakeAccounts(children ...hostedaccounts.AccountSummary) *fakeAccounts {
	return &fakeAccounts{children: children, owner: map[int64]string{}, revision: map[int64]int64{}, unavailable: map[int64]bool{}, rejected: map[int64]bool{}}
}

func (f *fakeAccounts) ListChildren(context.Context, int64, int64, string) ([]hostedaccounts.AccountSummary, error) {
	return f.children, f.listErr
}

func (f *fakeAccounts) CreateChild(_ context.Context, _, _ int64, _ string, name string, _ int64, _ hostedaccounts.Capabilities, _ ...bool) (hostedaccounts.CreatedAccount, error) {
	if f.createErr != nil {
		return hostedaccounts.CreatedAccount{}, f.createErr
	}
	id := fmt.Sprintf("00000000-0000-4000-8000-00000000c%03d", len(f.created)+1)
	f.created = append(f.created, name)
	f.children = append(f.children, hostedaccounts.AccountSummary{AccountID: id, Name: name, Depth: 1})
	return hostedaccounts.CreatedAccount{Account: hostedaccounts.Account{AccountID: id, Name: name}}, nil
}

func (f *fakeAccounts) ListAssets(_ context.Context, _, _ int64, request *hostedpb.ListAccountAssetsRequest) (*hostedpb.ListAccountAssetsResponse, error) {
	if len(request.GetSelectedAssets()) > assetBatchSize {
		return nil, fleeterror.NewInvalidArgumentError("selected assets cannot be combined with pagination or filters")
	}
	resp := &hostedpb.ListAccountAssetsResponse{CanManageAssignments: true, CanViewAssignments: true}
	for _, ref := range request.GetSelectedAssets() {
		owner, ownerName := request.GetAccountId(), "Host"
		if id, ok := f.owner[ref.GetId()]; ok {
			owner = id
			for _, child := range f.children {
				if child.AccountID == id {
					ownerName = child.Name
				}
			}
		}
		resp.Assets = append(resp.Assets, &hostedpb.AccountAsset{
			Kind: ref.GetKind(), Id: ref.GetId(), Revision: f.revision[ref.GetId()],
			OwnerAccountId: owner, OwnerAccountName: ownerName, Available: !f.unavailable[ref.GetId()],
		})
	}
	return resp, nil
}

func (f *fakeAccounts) AssignAssets(_ context.Context, _, _ int64, request *hostedpb.AssignAccountAssetsRequest) error {
	f.assignSizes = append(f.assignSizes, len(request.GetAssets()))
	if len(request.GetAssets()) > assetBatchSize {
		return fleeterror.NewInvalidArgumentError("invalid asset assignment")
	}
	for _, asset := range request.GetAssets() {
		if f.rejected[asset.GetId()] || asset.GetExpectedRevision() != f.revision[asset.GetId()] {
			return fleeterror.NewPlainError("asset allocation changed", connect.CodeAborted)
		}
	}
	for _, asset := range request.GetAssets() {
		f.owner[asset.GetId()] = request.GetChildAccountId()
		f.revision[asset.GetId()]++
	}
	return nil
}

// fakePools is an in-memory stand-in for the pool configuration service. As
// the real service does, it reads only the account that the request selects.
type fakePools struct {
	withDefault map[string]bool // account IDs that have a default pool configuration
	denied      map[string]bool // account IDs whose pool configurations the caller cannot read
	err         error
	calls       []string
}

func newFakePools() *fakePools {
	return &fakePools{withDefault: map[string]bool{}, denied: map[string]bool{}}
}

func (f *fakePools) HasDefault(ctx context.Context, accountID string) (bool, error) {
	f.calls = append(f.calls, accountID)
	if f.err != nil {
		return false, f.err
	}
	if selected, ok := hostedaccounts.RequestAccountID(ctx); !ok || selected != accountID || f.denied[accountID] {
		return false, fleeterror.NewForbiddenError("account access denied")
	}
	return f.withDefault[accountID], nil
}

func (f *fakeAccounts) ownedBy(accountID string) int {
	count := 0
	for _, owner := range f.owner {
		if owner == accountID {
			count++
		}
	}
	return count
}

// testMiners returns count Foreman miners. Miner n has ID n and a MAC address
// made from n. The numbers start at first.
func testMiners(first, count int, tags ...string) []foreman.Miner {
	miners := make([]foreman.Miner, count)
	for i := range miners {
		n := first + i
		miners[i] = foreman.Miner{ID: n, Name: "miner-" + strconv.Itoa(n), IP: "10.0.0.1", MAC: testMAC(n), Tags: tags}
	}
	return miners
}

func testMAC(n int) string {
	return fmt.Sprintf("AA:BB:CC:%02X:%02X:%02X", (n>>16)&0xFF, (n>>8)&0xFF, n&0xFF)
}

// newCustomerImportService returns a service in which each Foreman miner whose
// ID is in paired is a paired Fleet device. The device ID is the miner ID.
func newCustomerImportService(t *testing.T, account *fakeForeman, accounts *fakeAccounts, paired ...[]foreman.Miner) (*Service, *fakeCollectionManager, context.Context) {
	t.Helper()
	svc, collections, _, ctx := newGuardedImportService(t, account, accounts, paired...)
	return svc, collections, ctx
}

// newGuardedImportService also returns the pool configurations of the customer
// accounts. At the start, no account has a default pool configuration.
func newGuardedImportService(t *testing.T, account *fakeForeman, accounts *fakeAccounts, paired ...[]foreman.Miner) (*Service, *fakeCollectionManager, *fakePools, context.Context) {
	t.Helper()
	svc, collections, pools, _, ctx := newImportServiceWithStore(t, account, accounts, paired...)
	return svc, collections, pools, ctx
}

// newImportServiceWithStore also returns the device store, thus a test can
// permit more calls. The store permits only the lookup by MAC address.
func newImportServiceWithStore(t *testing.T, account *fakeForeman, accounts *fakeAccounts, paired ...[]foreman.Miner) (*Service, *fakeCollectionManager, *fakePools, *mocks.MockDeviceStore, context.Context) {
	t.Helper()
	devices := map[string]*interfaces.PairedDeviceInfo{}
	for _, miners := range paired {
		for _, m := range miners {
			devices[m.MAC] = &interfaces.PairedDeviceInfo{DeviceID: int64(m.ID), DeviceIdentifier: "device-" + strconv.Itoa(m.ID), MacAddress: m.MAC}
		}
	}
	deviceStore := mocks.NewMockDeviceStore(gomock.NewController(t))
	deviceStore.EXPECT().GetPairedDevicesByMACAddresses(gomock.Any(), gomock.Any(), int64(1)).
		DoAndReturn(func(_ context.Context, macs []string, _ int64) (map[string]*interfaces.PairedDeviceInfo, error) {
			found := map[string]*interfaces.PairedDeviceInfo{}
			for _, mac := range macs {
				if d, ok := devices[mac]; ok {
					found[mac] = d
				}
			}
			return found, nil
		}).AnyTimes()

	collections := &fakeCollectionManager{}
	pools := newFakePools()
	svc := NewService(&fakePoolCreator{}, collections, deviceStore).WithCustomerAccounts(accounts, pools)
	svc.newClient = account.factory()
	return svc, collections, pools, deviceStore, testutil.MockAuthContextForTesting(context.Background(), 1, 1)
}

// customerPlan returns a plan that allows pool removal, thus the server holds
// no miner. The tests of the allocation use it.
func customerPlan(importTags bool, mappings ...*pb.CustomerImportMapping) *pb.CustomerImportPlan {
	plan := guardedPlan(mappings...)
	plan.ImportTags, plan.AllowPoolRemoval = importTags, true
	return plan
}

// guardedPlan returns a plan that does not allow pool removal. This is the
// default of the import.
func guardedPlan(mappings ...*pb.CustomerImportMapping) *pb.CustomerImportPlan {
	return &pb.CustomerImportPlan{ApiKey: "key", AccountId: hostAccountID, Mappings: mappings}
}

func existingCustomer(clientID, accountID string) *pb.CustomerImportMapping {
	return &pb.CustomerImportMapping{ForemanClientId: clientID, Action: pb.CustomerImportAction_CUSTOMER_IMPORT_ACTION_EXISTING_CUSTOMER, ChildAccountId: accountID}
}

func newCustomer(clientID string) *pb.CustomerImportMapping {
	return &pb.CustomerImportMapping{ForemanClientId: clientID, Action: pb.CustomerImportAction_CUSTOMER_IMPORT_ACTION_NEW_CUSTOMER}
}

func ownMiners(clientID string) *pb.CustomerImportMapping {
	return &pb.CustomerImportMapping{ForemanClientId: clientID, Action: pb.CustomerImportAction_CUSTOMER_IMPORT_ACTION_OWN_MINERS}
}

func TestListForemanClients_ReturnsTypeAndAccountWithSameName(t *testing.T) {
	// Arrange
	account := &fakeForeman{clients: []foreman.ClientInfo{
		{ID: 1, Name: "Own fleet", Type: "private", Miners: foreman.ClientMinerCounts{Total: 3}},
		{ID: 2, Name: " acme mining ", Type: "colo", Miners: foreman.ClientMinerCounts{Total: 5}},
	}}
	accounts := newFakeAccounts(hostedaccounts.AccountSummary{AccountID: acmeAccountID, Name: "Acme Mining"})
	svc, _, ctx := newCustomerImportService(t, account, accounts)

	// Act
	resp, err := svc.ListForemanClients(ctx, &pb.ListForemanClientsRequest{ApiKey: "key", AccountId: hostAccountID})

	// Assert
	require.NoError(t, err)
	require.Len(t, resp.Clients, 2)
	assert.Equal(t, "1", resp.Clients[0].Id)
	assert.Equal(t, pb.ForemanClientType_FOREMAN_CLIENT_TYPE_PRIVATE, resp.Clients[0].Type)
	assert.Equal(t, int32(3), resp.Clients[0].MinerCount)
	assert.Empty(t, resp.Clients[0].MatchingAccountId)
	assert.Equal(t, pb.ForemanClientType_FOREMAN_CLIENT_TYPE_COLO, resp.Clients[1].Type)
	assert.Equal(t, acmeAccountID, resp.Clients[1].MatchingAccountId)
}

func TestCustomerImport_CallerWithoutAccountAuthorityGetsNoForemanData(t *testing.T) {
	// Arrange
	account := &fakeForeman{clients: []foreman.ClientInfo{{ID: 2, Name: "Acme"}}}
	accounts := newFakeAccounts()
	accounts.listErr = fleeterror.NewForbiddenError("forbidden")
	svc, _, ctx := newCustomerImportService(t, account, accounts)

	// Act
	_, listErr := svc.ListForemanClients(ctx, &pb.ListForemanClientsRequest{ApiKey: "key", AccountId: hostAccountID})
	_, previewErr := svc.PreviewCustomerImport(ctx, customerPlan(false, newCustomer("2")))
	_, importErr := svc.ImportCustomers(ctx, customerPlan(false, newCustomer("2")))

	// Assert
	require.Error(t, listErr)
	require.Error(t, previewErr)
	require.Error(t, importErr)
	assert.Zero(t, account.calls, "the server must not call Foreman for this caller")
}

func TestPreviewCustomerImport_ShowsResultAndChangesNothing(t *testing.T) {
	// Arrange
	acme := testMiners(1, 5)
	account := &fakeForeman{
		clients: []foreman.ClientInfo{{ID: 2, Name: "Acme", Type: "colo"}},
		miners:  map[string][]foreman.Miner{"2": acme},
	}
	other := hostedaccounts.AccountSummary{AccountID: acmeAccountID, Name: "Other customer"}
	accounts := newFakeAccounts(other)
	accounts.owner[2] = acmeAccountID // miner 2 belongs to a different customer
	accounts.unavailable[3] = true    // Fleet cannot allocate miner 3
	// Miner 5 is not paired in Fleet.
	svc, collections, ctx := newCustomerImportService(t, account, accounts, acme[:4])

	// Act
	result, err := svc.PreviewCustomerImport(ctx, customerPlan(true, newCustomer("2")))

	// Assert
	require.NoError(t, err)
	require.Len(t, result.Clients, 1)
	client := result.Clients[0]
	assert.Equal(t, "Acme", client.AccountName)
	assert.True(t, client.AccountCreated)
	assert.Empty(t, client.AccountId)
	assert.Equal(t, int32(5), client.MinersInForeman)
	assert.Equal(t, int32(2), client.MinersAllocated)
	assert.Equal(t, int32(1), client.MinersOtherCustomer)
	assert.Equal(t, int32(1), client.MinersNotAvailable)
	assert.Equal(t, int32(1), client.MinersNotInFleet)
	require.Len(t, client.Issues, 3)
	assert.Equal(t, "Other customer", client.Issues[0].OwnerAccountName)

	assert.Empty(t, accounts.created, "a preview must not create an account")
	assert.Empty(t, accounts.assignSizes, "a preview must not allocate a miner")
	assert.Zero(t, collections.collectionsCreated, "a preview must not create a group")
}

func TestImportCustomers_CreatesAccountAndAllocatesMinersInBatches(t *testing.T) {
	// Arrange
	acme := testMiners(1, 1200)
	account := &fakeForeman{
		clients: []foreman.ClientInfo{{ID: 2, Name: "Acme", Type: "colo"}},
		miners:  map[string][]foreman.Miner{"2": acme},
	}
	accounts := newFakeAccounts()
	svc, _, ctx := newCustomerImportService(t, account, accounts, acme)

	// Act
	result, err := svc.ImportCustomers(ctx, customerPlan(false, newCustomer("2")))

	// Assert
	require.NoError(t, err)
	client := result.Clients[0]
	assert.True(t, client.AccountCreated)
	assert.NotEmpty(t, client.AccountId)
	assert.Equal(t, int32(1200), client.MinersAllocated)
	assert.Empty(t, client.Issues)
	assert.Empty(t, client.Error)
	assert.Equal(t, []string{"Acme"}, accounts.created)
	assert.Equal(t, []int{500, 500, 200}, accounts.assignSizes)
	assert.Equal(t, 1200, accounts.ownedBy(client.AccountId))
}

func TestImportCustomers_SecondRunChangesNothing(t *testing.T) {
	// Arrange
	acme := testMiners(1, 4)
	account := &fakeForeman{
		clients: []foreman.ClientInfo{{ID: 2, Name: "Acme", Type: "colo"}},
		miners:  map[string][]foreman.Miner{"2": acme},
	}
	accounts := newFakeAccounts()
	svc, _, ctx := newCustomerImportService(t, account, accounts, acme)
	first, err := svc.ImportCustomers(ctx, customerPlan(false, newCustomer("2")))
	require.NoError(t, err)
	accounts.assignSizes = nil

	// Act
	second, err := svc.ImportCustomers(ctx, customerPlan(false, newCustomer("2")))

	// Assert
	require.NoError(t, err)
	client := second.Clients[0]
	assert.False(t, client.AccountCreated)
	assert.Equal(t, first.Clients[0].AccountId, client.AccountId)
	assert.Zero(t, client.MinersAllocated)
	assert.Equal(t, int32(4), client.MinersUnchanged)
	assert.Empty(t, client.Issues)
	assert.Equal(t, []string{"Acme"}, accounts.created, "the second run must not create a second account")
	assert.Empty(t, accounts.assignSizes, "the second run must not allocate a miner")
}

func TestImportCustomers_OneMinerThatFailsDoesNotStopTheOthers(t *testing.T) {
	// Arrange
	acme := testMiners(1, 40)
	account := &fakeForeman{
		clients: []foreman.ClientInfo{{ID: 2, Name: "Acme", Type: "colo"}},
		miners:  map[string][]foreman.Miner{"2": acme},
	}
	accounts := newFakeAccounts()
	accounts.rejected[17] = true
	svc, _, ctx := newCustomerImportService(t, account, accounts, acme)

	// Act
	result, err := svc.ImportCustomers(ctx, customerPlan(false, newCustomer("2")))

	// Assert
	require.NoError(t, err)
	client := result.Clients[0]
	assert.Equal(t, int32(39), client.MinersAllocated)
	assert.Equal(t, int32(1), client.MinersFailed)
	require.Len(t, client.Issues, 1)
	assert.Equal(t, "miner-17", client.Issues[0].Name)
	assert.Equal(t, pb.CustomerImportMinerStatus_CUSTOMER_IMPORT_MINER_STATUS_FAILED, client.Issues[0].Status)
	assert.NotEmpty(t, client.Error)
	assert.Equal(t, 39, accounts.ownedBy(client.AccountId))
}

func TestImportCustomers_AccountThatCannotBeCreatedDoesNotStopOtherClients(t *testing.T) {
	// Arrange
	acme, own := testMiners(1, 3), testMiners(10, 2)
	account := &fakeForeman{
		clients: []foreman.ClientInfo{{ID: 2, Name: "Acme", Type: "colo"}, {ID: 3, Name: "Beta", Type: "colo"}},
		miners:  map[string][]foreman.Miner{"2": acme, "3": own},
	}
	beta := hostedaccounts.AccountSummary{AccountID: acmeAccountID, Name: "Beta"}
	accounts := newFakeAccounts(beta)
	accounts.createErr = fleeterror.NewForbiddenError("cannot delegate capabilities excluded by the parent")
	svc, _, ctx := newCustomerImportService(t, account, accounts, acme, own)

	// Act
	result, err := svc.ImportCustomers(ctx, customerPlan(false, newCustomer("2"), newCustomer("3")))

	// Assert
	require.NoError(t, err)
	failed, ok := result.Clients[0], result.Clients[1]
	assert.False(t, failed.AccountCreated)
	assert.Empty(t, failed.AccountId)
	assert.Zero(t, failed.MinersAllocated)
	assert.Equal(t, int32(3), failed.MinersFailed)
	assert.Equal(t, "cannot delegate capabilities excluded by the parent", failed.Error)
	assert.Equal(t, acmeAccountID, ok.AccountId)
	assert.Equal(t, int32(2), ok.MinersAllocated)
}

func TestImportCustomers_OwnMinersAllocatesNothing(t *testing.T) {
	// Arrange
	own := testMiners(1, 3)
	account := &fakeForeman{
		clients: []foreman.ClientInfo{{ID: 1, Name: "Own fleet", Type: "private"}},
		miners:  map[string][]foreman.Miner{"1": own},
	}
	accounts := newFakeAccounts(hostedaccounts.AccountSummary{AccountID: acmeAccountID, Name: "Acme"})
	accounts.owner[3] = acmeAccountID
	svc, _, ctx := newCustomerImportService(t, account, accounts, own)

	// Act
	result, err := svc.ImportCustomers(ctx, customerPlan(false, ownMiners("1")))

	// Assert
	require.NoError(t, err)
	client := result.Clients[0]
	assert.Empty(t, client.AccountId)
	assert.Equal(t, int32(2), client.MinersUnchanged)
	assert.Equal(t, int32(1), client.MinersOtherCustomer, "the import must show a miner that a customer has")
	assert.Empty(t, accounts.created)
	assert.Empty(t, accounts.assignSizes)
	assert.Equal(t, acmeAccountID, accounts.owner[3], "the import must not recall a miner")
}

func TestImportCustomers_MinerInTwoForemanClientsGoesToTheFirst(t *testing.T) {
	// Arrange
	shared := testMiners(1, 1)
	account := &fakeForeman{
		clients: []foreman.ClientInfo{{ID: 2, Name: "Acme", Type: "colo"}, {ID: 3, Name: "Beta", Type: "colo"}},
		miners:  map[string][]foreman.Miner{"2": shared, "3": shared},
	}
	accounts := newFakeAccounts()
	svc, _, ctx := newCustomerImportService(t, account, accounts, shared)

	// Act
	result, err := svc.ImportCustomers(ctx, customerPlan(false, newCustomer("2"), newCustomer("3")))

	// Assert
	require.NoError(t, err)
	assert.Equal(t, int32(1), result.Clients[0].MinersAllocated)
	assert.Zero(t, result.Clients[1].MinersAllocated)
	assert.Equal(t, int32(1), result.Clients[1].MinersDuplicate)
}

func TestImportCustomers_ExistingCustomerAndTags(t *testing.T) {
	// Arrange
	acme := append(testMiners(1, 2, "row-a"), testMiners(3, 1, "not-paired")...)
	account := &fakeForeman{
		clients: []foreman.ClientInfo{{ID: 2, Name: "Foreman name", Type: "colo"}},
		miners:  map[string][]foreman.Miner{"2": acme},
	}
	accounts := newFakeAccounts(hostedaccounts.AccountSummary{AccountID: acmeAccountID, Name: "Acme"})
	svc, collections, ctx := newCustomerImportService(t, account, accounts, acme[:2])
	plan := customerPlan(true, &pb.CustomerImportMapping{
		ForemanClientId: "2", Action: pb.CustomerImportAction_CUSTOMER_IMPORT_ACTION_EXISTING_CUSTOMER, ChildAccountId: acmeAccountID,
	})

	// Act
	preview, previewErr := svc.PreviewCustomerImport(ctx, plan)
	result, err := svc.ImportCustomers(ctx, plan)

	// Assert
	require.NoError(t, previewErr)
	require.NoError(t, err)
	assert.Equal(t, int32(1), preview.TagGroups)
	assert.Equal(t, int32(1), result.TagGroups)
	client := result.Clients[0]
	assert.Equal(t, acmeAccountID, client.AccountId)
	assert.Equal(t, "Acme", client.AccountName)
	assert.False(t, client.AccountCreated)
	assert.Equal(t, int32(2), client.MinersAllocated)
	assert.Equal(t, int32(1), client.MinersNotInFleet)
	assert.Empty(t, accounts.created)
	require.Len(t, collections.createdRequests, 1)
	assert.Equal(t, "row-a", collections.createdRequests[0].Label)
}

func TestCustomerImport_RejectsPlanThatIsNotValid(t *testing.T) {
	account := &fakeForeman{clients: []foreman.ClientInfo{{ID: 2, Name: "Acme"}}}
	existing := func(accountID string) *pb.CustomerImportMapping {
		return &pb.CustomerImportMapping{ForemanClientId: "2", Action: pb.CustomerImportAction_CUSTOMER_IMPORT_ACTION_EXISTING_CUSTOMER, ChildAccountId: accountID}
	}
	tests := map[string]*pb.CustomerImportPlan{
		"no API key":                 {AccountId: hostAccountID, Mappings: []*pb.CustomerImportMapping{newCustomer("2")}},
		"no mapping":                 customerPlan(false),
		"client ID is not a number":  customerPlan(false, newCustomer("2/../3")),
		"two mappings for a client":  customerPlan(false, newCustomer("2"), ownMiners("2")),
		"no action":                  customerPlan(false, &pb.CustomerImportMapping{ForemanClientId: "2"}),
		"no existing account":        customerPlan(false, existing("")),
		"account is not a child":     customerPlan(false, existing("00000000-0000-4000-8000-00000000ffff")),
		"client the key cannot read": customerPlan(false, newCustomer("99")),
	}
	for name, plan := range tests {
		t.Run(name, func(t *testing.T) {
			// Arrange
			accounts := newFakeAccounts()
			svc, _, ctx := newCustomerImportService(t, account, accounts)

			// Act
			_, err := svc.ImportCustomers(ctx, plan)

			// Assert
			var fleetErr fleeterror.FleetError
			require.ErrorAs(t, err, &fleetErr)
			assert.Equal(t, connect.CodeInvalidArgument, fleetErr.GRPCCode)
			assert.Empty(t, accounts.created)
			assert.Empty(t, accounts.assignSizes)
		})
	}
}

// acmeForeman returns a Foreman account that has the hosting customer "Acme"
// (client 2) with the given miners.
func acmeForeman(miners []foreman.Miner) *fakeForeman {
	return &fakeForeman{
		clients: []foreman.ClientInfo{{ID: 2, Name: "Acme", Type: "colo"}},
		miners:  map[string][]foreman.Miner{"2": miners},
	}
}

func TestPreviewCustomerImport_ShowsMinersHeldForNewAccount(t *testing.T) {
	// Arrange
	acme := testMiners(1, 5)
	accounts := newFakeAccounts()
	svc, _, pools, ctx := newGuardedImportService(t, acmeForeman(acme), accounts, acme)

	// Act
	result, err := svc.PreviewCustomerImport(ctx, guardedPlan(newCustomer("2")))

	// Assert
	require.NoError(t, err)
	client := result.Clients[0]
	assert.True(t, client.AccountCreated)
	assert.Equal(t, pb.CustomerImportPoolState_CUSTOMER_IMPORT_POOL_STATE_NO_DEFAULT, client.PoolState)
	assert.Equal(t, int32(5), client.MinersHeld)
	assert.Zero(t, client.MinersAllocated)
	assert.Empty(t, client.Issues, "a held miner is not an issue")
	assert.Empty(t, pools.calls, "an account that does not exist has no pool configuration to read")
}

func TestImportCustomers_HoldsMinersUntilAccountHasDefaultPoolConfiguration(t *testing.T) {
	// Arrange
	acme := testMiners(1, 5)
	accounts := newFakeAccounts()
	svc, _, pools, ctx := newGuardedImportService(t, acmeForeman(acme), accounts, acme)

	// Act
	first, firstErr := svc.ImportCustomers(ctx, guardedPlan(newCustomer("2")))
	accountID := first.GetClients()[0].GetAccountId()
	pools.withDefault[accountID] = true // the host adds a pool configuration to the new account
	second, secondErr := svc.ImportCustomers(ctx, guardedPlan(newCustomer("2")))

	// Assert
	require.NoError(t, firstErr)
	held := first.Clients[0]
	assert.True(t, held.AccountCreated, "the import must create the account, thus the host can add its pools")
	assert.NotEmpty(t, accountID)
	assert.Equal(t, pb.CustomerImportPoolState_CUSTOMER_IMPORT_POOL_STATE_NO_DEFAULT, held.PoolState)
	assert.Equal(t, int32(5), held.MinersHeld)
	assert.Zero(t, held.MinersAllocated)
	assert.Empty(t, held.Error)

	require.NoError(t, secondErr)
	allocated := second.Clients[0]
	assert.False(t, allocated.AccountCreated)
	assert.Equal(t, accountID, allocated.AccountId)
	assert.Equal(t, pb.CustomerImportPoolState_CUSTOMER_IMPORT_POOL_STATE_DEFAULT, allocated.PoolState)
	assert.Zero(t, allocated.MinersHeld)
	assert.Equal(t, int32(5), allocated.MinersAllocated)
	assert.Equal(t, []string{"Acme"}, accounts.created)
	assert.Equal(t, []int{5}, accounts.assignSizes, "only the second run must allocate miners")
	assert.Equal(t, 5, accounts.ownedBy(accountID))
}

func TestImportCustomers_AllocatesToAccountWithDefaultPoolConfiguration(t *testing.T) {
	// Arrange
	acme := testMiners(1, 3)
	accounts := newFakeAccounts(hostedaccounts.AccountSummary{AccountID: acmeAccountID, Name: "Acme"})
	svc, _, pools, ctx := newGuardedImportService(t, acmeForeman(acme), accounts, acme)
	pools.withDefault[acmeAccountID] = true

	// Act
	preview, previewErr := svc.PreviewCustomerImport(ctx, guardedPlan(existingCustomer("2", acmeAccountID)))
	result, err := svc.ImportCustomers(ctx, guardedPlan(existingCustomer("2", acmeAccountID)))

	// Assert
	require.NoError(t, previewErr)
	require.NoError(t, err)
	for _, client := range []*pb.CustomerImportClientResult{preview.Clients[0], result.Clients[0]} {
		assert.Equal(t, pb.CustomerImportPoolState_CUSTOMER_IMPORT_POOL_STATE_DEFAULT, client.PoolState)
		assert.Zero(t, client.MinersHeld)
		assert.Equal(t, int32(3), client.MinersAllocated)
	}
	assert.Equal(t, 3, accounts.ownedBy(acmeAccountID))
}

func TestImportCustomers_HoldsMinersWhenCallerCannotReadPoolConfigurations(t *testing.T) {
	// Arrange
	acme := testMiners(1, 3)
	accounts := newFakeAccounts(hostedaccounts.AccountSummary{AccountID: acmeAccountID, Name: "Acme"})
	svc, _, pools, ctx := newGuardedImportService(t, acmeForeman(acme), accounts, acme)
	pools.withDefault[acmeAccountID] = true
	pools.denied[acmeAccountID] = true

	// Act
	result, err := svc.ImportCustomers(ctx, guardedPlan(existingCustomer("2", acmeAccountID)))

	// Assert
	require.NoError(t, err)
	client := result.Clients[0]
	assert.Equal(t, pb.CustomerImportPoolState_CUSTOMER_IMPORT_POOL_STATE_UNKNOWN, client.PoolState)
	assert.Equal(t, int32(3), client.MinersHeld)
	assert.Zero(t, client.MinersAllocated)
	assert.Empty(t, accounts.assignSizes)
}

func TestImportCustomers_PlanThatAllowsPoolRemovalAllocatesAndShowsPoolState(t *testing.T) {
	// Arrange
	acme := testMiners(1, 3)
	accounts := newFakeAccounts(hostedaccounts.AccountSummary{AccountID: acmeAccountID, Name: "Acme"})
	svc, _, _, ctx := newGuardedImportService(t, acmeForeman(acme), accounts, acme)
	plan := guardedPlan(existingCustomer("2", acmeAccountID))
	plan.AllowPoolRemoval = true

	// Act
	result, err := svc.ImportCustomers(ctx, plan)

	// Assert
	require.NoError(t, err)
	client := result.Clients[0]
	assert.Equal(t, pb.CustomerImportPoolState_CUSTOMER_IMPORT_POOL_STATE_NO_DEFAULT, client.PoolState)
	assert.Zero(t, client.MinersHeld)
	assert.Equal(t, int32(3), client.MinersAllocated)
	assert.Equal(t, 3, accounts.ownedBy(acmeAccountID))
}

func TestImportCustomers_ReadsPoolStateOnlyForAccountsThatGetMiners(t *testing.T) {
	// Arrange
	own, acme, beta := testMiners(1, 2), testMiners(10, 2), testMiners(20, 2)
	account := &fakeForeman{
		clients: []foreman.ClientInfo{{ID: 1, Name: "Own fleet", Type: "private"}, {ID: 2, Name: "Acme", Type: "colo"}, {ID: 3, Name: "Beta", Type: "colo"}},
		miners:  map[string][]foreman.Miner{"1": own, "2": acme, "3": beta},
	}
	accounts := newFakeAccounts(hostedaccounts.AccountSummary{AccountID: acmeAccountID, Name: "Acme"})
	accounts.owner[10], accounts.owner[11] = acmeAccountID, acmeAccountID // Acme has its miners
	svc, _, pools, ctx := newGuardedImportService(t, account, accounts, own, acme, beta)
	pools.withDefault[acmeAccountID] = true

	// Act: two Foreman clients go to the same account.
	result, err := svc.ImportCustomers(ctx, guardedPlan(ownMiners("1"), existingCustomer("2", acmeAccountID), existingCustomer("3", acmeAccountID)))

	// Assert
	require.NoError(t, err)
	unspecified := pb.CustomerImportPoolState_CUSTOMER_IMPORT_POOL_STATE_UNSPECIFIED
	assert.Equal(t, unspecified, result.Clients[0].PoolState, "own miners do not change owner")
	assert.Equal(t, unspecified, result.Clients[1].PoolState, "miners that the account has do not change owner")
	assert.Equal(t, pb.CustomerImportPoolState_CUSTOMER_IMPORT_POOL_STATE_DEFAULT, result.Clients[2].PoolState)
	assert.Equal(t, int32(2), result.Clients[2].MinersAllocated)
	assert.Equal(t, []string{acmeAccountID}, pools.calls)
}

func TestImportCustomers_PoolConfigurationFailureStopsTheImportBeforeAChange(t *testing.T) {
	// Arrange
	acme, beta := testMiners(1, 3), testMiners(10, 2)
	account := &fakeForeman{
		clients: []foreman.ClientInfo{{ID: 2, Name: "Acme", Type: "colo"}, {ID: 3, Name: "Beta", Type: "colo"}},
		miners:  map[string][]foreman.Miner{"2": acme, "3": beta},
	}
	accounts := newFakeAccounts(hostedaccounts.AccountSummary{AccountID: acmeAccountID, Name: "Acme"})
	svc, _, pools, ctx := newGuardedImportService(t, account, accounts, acme, beta)
	pools.err = fleeterror.NewInternalError("database is not available")

	// Act
	_, err := svc.ImportCustomers(ctx, guardedPlan(newCustomer("3"), existingCustomer("2", acmeAccountID)))

	// Assert
	require.Error(t, err)
	assert.Empty(t, accounts.created)
	assert.Empty(t, accounts.assignSizes)
}
