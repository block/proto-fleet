package foremanimport

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/foremanimport/v1"
	pairingpb "github.com/block/proto-fleet/server/generated/grpc/pairing/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/domain/collection"
	"github.com/block/proto-fleet/server/internal/domain/deviceresolver"
	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/block/proto-fleet/server/internal/domain/maintenance"
	discoverymodels "github.com/block/proto-fleet/server/internal/domain/minerdiscovery/models"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	"github.com/block/proto-fleet/server/internal/infrastructure/foreman"
	"github.com/block/proto-fleet/server/internal/testutil"
	"github.com/block/proto-fleet/server/internal/testutil/dbtest"
)

const (
	scaleAPIKey = "scale-test-key"
	// The Foreman API accepts a maximum of 500 miners for each page.
	scaleForemanPageSize = 500
	// The Foreman API accepts one miner list request for each client in one
	// second. After a request that comes too soon, it rejects the miner list
	// requests of that client for approximately one minute.
	scaleForemanInterval = time.Second
	scaleForemanBlock    = time.Minute
)

// foremanStandIn is a local Foreman API. It has the clients list and the
// miner list of each client, with the page size and the request limit of the
// Foreman API.
type foremanStandIn struct {
	clients []foreman.ClientInfo
	miners  map[int][]foreman.Miner

	mu           sync.Mutex
	lastAccepted map[int]time.Time
	blockedUntil map[int]time.Time
	accepted     int
	rejected     int
}

// newForemanStandIn makes one private client with ownMiners miners and the
// given number of colocation clients with minersPerCustomer miners each.
func newForemanStandIn(ownMiners, customers, minersPerCustomer int) *foremanStandIn {
	f := &foremanStandIn{
		miners:       map[int][]foreman.Miner{},
		lastAccepted: map[int]time.Time{},
		blockedUntil: map[int]time.Time{},
	}
	next := 0
	add := func(clientID int, name, clientType string, count int) {
		f.clients = append(f.clients, foreman.ClientInfo{ID: clientID, Name: name, Type: clientType, Miners: foreman.ClientMinerCounts{Total: count}})
		for range count {
			f.miners[clientID] = append(f.miners[clientID], scaleMiner(next, name))
			next++
		}
	}
	add(1000, "Own site", foreman.ClientTypePrivate, ownMiners)
	for c := range customers {
		add(1001+c, fmt.Sprintf("Customer %02d", c+1), foreman.ClientTypeColo, minersPerCustomer)
	}
	return f
}

// scaleMiner makes miner n. The MAC address agrees with scaleMAC, in capital
// letters for each second miner, as the Foreman API gives the two forms.
func scaleMiner(n int, clientName string) foreman.Miner {
	mac := scaleMAC(n)
	if n%2 == 1 {
		mac = strings.ToUpper(mac)
	}
	return foreman.Miner{
		ID:     n + 1,
		Client: clientName,
		Name:   fmt.Sprintf("Sample miner %05d", n+1),
		IP:     fmt.Sprintf("10.%d.%d.%d", n>>16&0xff, n>>8&0xff, n&0xff),
		MAC:    mac,
		Serial: fmt.Sprintf("SM%05d", n+1),
		Tags:   scaleTags(n),
	}
}

func scaleMAC(n int) string {
	return fmt.Sprintf("02:00:00:%02x:%02x:%02x", n>>16&0xff, n>>8&0xff, n&0xff)
}

// scaleTags gives each miner a row tag (400 miners for each row). Each second
// miner has the tag "s19", thus that tag has more miners than one group
// request can hold. One miner in 50 has the tag "replace-fan".
func scaleTags(n int) []string {
	tags := []string{fmt.Sprintf("row-%03d", n/400)}
	if n%2 == 0 {
		tags = append(tags, "s19")
	}
	if n%50 == 0 {
		tags = append(tags, "replace-fan")
	}
	return tags
}

func (f *foremanStandIn) total() int {
	total := 0
	for _, miners := range f.miners {
		total += len(miners)
	}
	return total
}

// tooSoon applies the request limit of the Foreman API to one client.
func (f *foremanStandIn) tooSoon(clientID int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now()
	rejected := now.Before(f.blockedUntil[clientID])
	if last, seen := f.lastAccepted[clientID]; !rejected && seen && now.Sub(last) < scaleForemanInterval {
		rejected = true
		f.blockedUntil[clientID] = now.Add(scaleForemanBlock)
	}
	if rejected {
		f.rejected++
		return true
	}
	f.lastAccepted[clientID] = now
	f.accepted++
	return false
}

func (f *foremanStandIn) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Token "+scaleAPIKey {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var body any
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case len(parts) == 1 && parts[0] == "clients":
		body = f.clients
	case len(parts) == 3 && parts[0] == "clients" && parts[2] == "miners":
		clientID, err := strconv.Atoi(parts[1])
		miners, found := f.miners[clientID]
		if err != nil || !found {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if f.tooSoon(clientID) {
			// The Foreman API sends no Retry-After header.
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		if limit <= 0 || limit > scaleForemanPageSize {
			limit = scaleForemanPageSize
		}
		offset = min(max(offset, 0), len(miners))
		body = foreman.PaginatedMinersResponse{
			Limit:   limit,
			Offset:  offset,
			Total:   len(miners),
			Results: miners[offset:min(offset+limit, len(miners))],
		}
	default:
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(body); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// noDefaultPools reports that no account has a default pool configuration.
type noDefaultPools struct{}

func (noDefaultPools) HasDefault(context.Context, string) (bool, error) { return false, nil }

// scaleHost makes an organization with one host administrator. It returns the
// organization, the administrator, and the root account of the organization.
func scaleHost(t *testing.T, conn *sql.DB) (org, host int64, root string) {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, conn.QueryRowContext(ctx, `INSERT INTO organization (org_id, name) VALUES ($1, 'Import scale test') RETURNING id`, uuid.NewString()).Scan(&org))
	require.NoError(t, authz.Reconcile(ctx, conn))
	require.NoError(t, conn.QueryRowContext(ctx, `INSERT INTO "user" (user_id, username, password_hash) VALUES ($1, $2, 'test-hash') RETURNING id`, uuid.NewString(), uuid.NewString()).Scan(&host))
	_, err := conn.ExecContext(ctx, `INSERT INTO user_organization (user_id, organization_id, role_id) SELECT $1, $2, id FROM role WHERE organization_id = $2 AND builtin_key = 'FIELD_TECH'`, host, org)
	require.NoError(t, err)
	var role int64
	require.NoError(t, conn.QueryRowContext(ctx, `SELECT id FROM role WHERE organization_id = $1 AND builtin_key = 'SUPER_ADMIN'`, org).Scan(&role))
	_, err = sqlc.New(conn).AssignRole(ctx, sqlc.AssignRoleParams{UserID: host, OrganizationID: org, RoleID: role, ScopeType: "org"})
	require.NoError(t, err)
	require.NoError(t, conn.QueryRowContext(ctx, `SELECT account_id FROM hosted_account WHERE organization_id = $1 AND depth = 0`, org).Scan(&root))
	return org, host, root
}

// seedPairedMiners makes one paired miner in Fleet for each MAC address.
func seedPairedMiners(t *testing.T, conn *sql.DB, org int64, count int) {
	t.Helper()
	discovered := sqlstores.NewSQLDiscoveredDeviceStore(conn)
	devices := sqlstores.NewSQLDeviceStore(conn)
	g, ctx := errgroup.WithContext(t.Context())
	g.SetLimit(16)
	for n := range count {
		g.Go(func() error {
			identifier := uuid.NewString()
			device := &discoverymodels.DiscoveredDevice{
				Device: pairingpb.Device{
					DeviceIdentifier: identifier,
					DeviceClass:      commonpb.DeviceClass_DEVICE_CLASS_RIG,
					Model:            "Synthetic",
					Manufacturer:     "Proto",
					DriverName:       "proto",
					IpAddress:        "192.0.2.1",
					Port:             "8080",
					UrlScheme:        "http",
					MacAddress:       scaleMAC(n),
					SerialNumber:     fmt.Sprintf("SM%05d", n+1),
				},
				OrgID:    org,
				IsActive: true,
			}
			if _, err := discovered.Save(ctx, discoverymodels.DeviceOrgIdentifier{OrgID: org, DeviceIdentifier: identifier}, device); err != nil {
				return fmt.Errorf("save discovered device %d: %w", n, err)
			}
			if err := devices.InsertDevice(ctx, &device.Device, org, identifier); err != nil {
				return fmt.Errorf("insert device %d: %w", n, err)
			}
			if err := devices.UpsertDevicePairing(ctx, &device.Device, org, "PAIRED"); err != nil {
				return fmt.Errorf("pair device %d: %w", n, err)
			}
			return nil
		})
	}
	require.NoError(t, g.Wait())
}

// TestCustomerImportScale measures one customer import of 40,000 miners: the
// real Foreman client reads a local Foreman stand-in that has the limits of
// the Foreman API, and the hosted accounts service, the device store and the
// collection service use the database.
func TestCustomerImportScale(t *testing.T) {
	if os.Getenv("PROTO_FLEET_SCALE_TESTS") != "1" {
		t.Skip("set PROTO_FLEET_SCALE_TESTS=1 to run the 40,000-miner customer import measurement")
	}
	const (
		ownMiners         = 10000
		customers         = 30
		minersPerCustomer = 1000
		total             = ownMiners + customers*minersPerCustomer
		// 100 row tags, "s19" and "replace-fan".
		tags = total/400 + 2
	)

	// Arrange
	conn := dbtest.GetTestDB(t)
	org, host, root := scaleHost(t, conn)
	began := time.Now()
	seedPairedMiners(t, conn, org, total)
	t.Logf("fixture: %d paired miners in Fleet, duration=%s", total, time.Since(began).Round(time.Millisecond))

	api := newForemanStandIn(ownMiners, customers, minersPerCustomer)
	require.Equal(t, total, api.total())
	server := httptest.NewServer(api)
	defer server.Close()

	deviceStore := sqlstores.NewSQLDeviceStore(conn)
	maintenanceStore := sqlstores.NewSQLMaintenanceStore(conn)
	transactor := sqlstores.NewSQLTransactor(conn)
	accounts := hostedaccounts.NewService(conn, maintenance.NewService(maintenanceStore, maintenanceStore, sqlstores.NewSQLInventoryStore(conn), transactor, nil))
	groups := collection.NewService(
		sqlstores.NewSQLCollectionStore(conn), nil, sqlstores.NewSQLSiteStore(conn), sqlstores.NewSQLBuildingStore(conn), transactor,
		deviceresolver.New(deviceStore).Resolve, nil, nil,
	)
	svc := NewService(nil, groups, deviceStore).WithCustomerAccounts(accounts, noDefaultPools{})
	svc.newClient = func(apiKey, clientID string) ForemanClient {
		return foreman.NewClient(apiKey, clientID).WithBaseURL(server.URL)
	}
	ctx := testutil.MockAuthContextForTesting(t.Context(), host, org)

	plan := &pb.CustomerImportPlan{ApiKey: scaleAPIKey, AccountId: root, ImportTags: true, AllowPoolRemoval: true}
	for _, c := range api.clients {
		mapping := &pb.CustomerImportMapping{ForemanClientId: strconv.Itoa(c.ID), Action: pb.CustomerImportAction_CUSTOMER_IMPORT_ACTION_OWN_MINERS}
		if c.Type == foreman.ClientTypeColo {
			mapping.Action = pb.CustomerImportAction_CUSTOMER_IMPORT_ACTION_NEW_CUSTOMER
			mapping.AccountName = c.Name
		}
		plan.Mappings = append(plan.Mappings, mapping)
	}
	count := func(query string, args ...any) int {
		t.Helper()
		var n int
		require.NoError(t, conn.QueryRowContext(t.Context(), query, args...).Scan(&n))
		return n
	}
	const (
		customerAccounts  = `SELECT count(*) FROM hosted_account WHERE organization_id = $1 AND depth = 1`
		allocatedMiners   = `SELECT count(*) FROM hosted_account_asset WHERE organization_id = $1 AND kind = 5 AND client_id IS NOT NULL`
		groupsOfOrg       = `SELECT count(*) FROM device_set WHERE org_id = $1 AND deleted_at IS NULL`
		membersOfGroup    = `SELECT count(*) FROM device_set_membership m JOIN device_set s ON s.id = m.device_set_id WHERE s.org_id = $1 AND s.label = $2 AND s.deleted_at IS NULL`
		waitBetweenImport = scaleForemanInterval + 500*time.Millisecond
	)
	// run starts one request and returns its result and its duration. A
	// request that follows a different one at once is a request that comes
	// too soon for Foreman, thus run waits first.
	run := func(name string, call func(context.Context, *pb.CustomerImportPlan) (*pb.CustomerImportResult, error)) *pb.CustomerImportResult {
		t.Helper()
		time.Sleep(waitBetweenImport)
		began := time.Now()
		result, err := call(ctx, plan)
		elapsed := time.Since(began)
		require.NoError(t, err, name)
		require.Len(t, result.GetClients(), 1+customers, name)
		t.Logf("%s: %d miners in %d Foreman clients, duration=%s", name, total, 1+customers, elapsed.Round(time.Millisecond))
		return result
	}
	noIssues := func(name string, c *pb.CustomerImportClientResult) {
		t.Helper()
		issues := c.GetMinersNotInFleet() + c.GetMinersOtherCustomer() + c.GetMinersDuplicate() + c.GetMinersNotAvailable() + c.GetMinersFailed() + c.GetMinersHeld()
		assert.Zero(t, issues, "%s: %s: %v", name, c.GetForemanClientName(), c)
	}

	// Act and assert: the preview gives the full numbers and changes no data.
	preview := run("preview", svc.PreviewCustomerImport)
	for i, c := range preview.GetClients() {
		noIssues("preview", c)
		if i == 0 {
			assert.EqualValues(t, ownMiners, c.GetMinersInForeman())
			assert.EqualValues(t, ownMiners, c.GetMinersUnchanged())
			continue
		}
		assert.EqualValues(t, minersPerCustomer, c.GetMinersInForeman())
		assert.EqualValues(t, minersPerCustomer, c.GetMinersAllocated())
	}
	assert.EqualValues(t, tags, preview.GetTagGroups())
	assert.Zero(t, count(customerAccounts, org))
	assert.Zero(t, count(allocatedMiners, org))
	assert.Zero(t, count(groupsOfOrg, org))

	// Act and assert: the import creates the accounts, allocates the miners
	// and makes one group for each tag.
	imported := run("import", svc.ImportCustomers)
	for i, c := range imported.GetClients() {
		noIssues("import", c)
		if i == 0 {
			assert.EqualValues(t, ownMiners, c.GetMinersUnchanged())
			continue
		}
		assert.True(t, c.GetAccountCreated(), c.GetForemanClientName())
		assert.EqualValues(t, minersPerCustomer, c.GetMinersAllocated(), c.GetForemanClientName())
	}
	assert.EqualValues(t, tags, imported.GetTagGroups())
	assert.Equal(t, customers, count(customerAccounts, org))
	assert.Equal(t, customers*minersPerCustomer, count(allocatedMiners, org))
	assert.Equal(t, tags, count(groupsOfOrg, org))
	assert.Equal(t, 400, count(membersOfGroup, org, "row-000"))
	assert.Equal(t, total/50, count(membersOfGroup, org, "replace-fan"))
	// This group has more members than one group request can hold.
	assert.Equal(t, total/2, count(membersOfGroup, org, "s19"))

	// Act and assert: a second import of the same plan changes nothing.
	second := run("second import", svc.ImportCustomers)
	for i, c := range second.GetClients() {
		noIssues("second import", c)
		assert.False(t, c.GetAccountCreated(), c.GetForemanClientName())
		assert.Zero(t, c.GetMinersAllocated(), c.GetForemanClientName())
		if i > 0 {
			assert.EqualValues(t, minersPerCustomer, c.GetMinersUnchanged(), c.GetForemanClientName())
		}
	}
	assert.Zero(t, second.GetTagGroups())
	assert.Equal(t, customers, count(customerAccounts, org))
	assert.Equal(t, customers*minersPerCustomer, count(allocatedMiners, org))
	assert.Equal(t, tags, count(groupsOfOrg, org))
	assert.Equal(t, total/2, count(membersOfGroup, org, "s19"))

	// The import kept to the request limit of Foreman.
	api.mu.Lock()
	defer api.mu.Unlock()
	assert.Zero(t, api.rejected, "Foreman rejected miner list requests")
	t.Logf("Foreman stand-in: %d miner list requests accepted, %d rejected", api.accepted, api.rejected)
}
