package foremanimport

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"connectrpc.com/connect"
	pb "github.com/block/proto-fleet/server/generated/grpc/foremanimport/v1"
	hostedpb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/fleetimport"
	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/block/proto-fleet/server/internal/domain/session"
	"github.com/block/proto-fleet/server/internal/domain/stores/interfaces"
	"github.com/block/proto-fleet/server/internal/infrastructure/foreman"
	"github.com/block/proto-fleet/server/internal/infrastructure/networking"
	"golang.org/x/sync/errgroup"
)

const (
	// maxCustomerMappings is the maximum number of Foreman clients in one plan.
	maxCustomerMappings = 500
	// maxAccountNameLength is the maximum length of a customer account name.
	maxAccountNameLength = 255
	// assetBatchSize is the maximum number of assets that the hosted accounts
	// service accepts in one request.
	assetBatchSize = 500
	// maxMinerIssues is the maximum number of miner issues in the result of
	// one Foreman client. The counters give the full numbers.
	maxMinerIssues = 50
	// foremanFetchConcurrency is the number of Foreman clients whose miners
	// the server reads at the same time.
	foremanFetchConcurrency = 4
)

// CustomerAccounts is the part of the hosted accounts service that the
// customer import uses. Each method does its own authorization for the actor,
// thus the import cannot do more than the actor can do in the Clients page.
type CustomerAccounts interface {
	ListChildren(ctx context.Context, actorID, orgID int64, parentID string) ([]hostedaccounts.AccountSummary, error)
	CreateChild(ctx context.Context, actorID, orgID int64, parentID, name string, adminID int64, capabilities hostedaccounts.Capabilities, ticketing ...bool) (hostedaccounts.CreatedAccount, error)
	ListAssets(ctx context.Context, actorID, orgID int64, request *hostedpb.ListAccountAssetsRequest) (*hostedpb.ListAccountAssetsResponse, error)
	AssignAssets(ctx context.Context, actorID, orgID int64, request *hostedpb.AssignAccountAssetsRequest) error
}

// CustomerPools is the part of the pool configuration service that the
// customer import uses. It does its own authorization for the caller and reads
// only the account that the request selects.
type CustomerPools interface {
	HasDefault(ctx context.Context, accountID string) (bool, error)
}

// WithCustomerAccounts sets the hosted accounts service and the pool
// configuration service that the customer import uses.
func (s *Service) WithCustomerAccounts(accounts CustomerAccounts, pools CustomerPools) *Service {
	s.accounts = accounts
	s.pools = pools
	return s
}

// ListForemanClients returns the Foreman clients that the API key can read.
func (s *Service) ListForemanClients(ctx context.Context, req *pb.ListForemanClientsRequest) (*pb.ListForemanClientsResponse, error) {
	info, err := s.customerImportActor(ctx)
	if err != nil {
		return nil, err
	}
	if req.GetApiKey() == "" || req.GetAccountId() == "" {
		return nil, fleeterror.NewInvalidArgumentError("api_key and account_id are required")
	}

	// Read the accounts first. A caller that cannot manage customer accounts
	// gets no Foreman data.
	children, err := s.accounts.ListChildren(ctx, info.UserID, info.OrganizationID, req.GetAccountId())
	if err != nil {
		return nil, err
	}
	accountByName := make(map[string]string, len(children))
	for _, child := range children {
		key := accountNameKey(child.Name)
		if _, exists := accountByName[key]; !exists {
			accountByName[key] = child.AccountID
		}
	}

	clients, err := s.newClient(req.GetApiKey(), "").ListClients(ctx)
	if err != nil {
		return nil, wrapForemanError(err)
	}

	resp := &pb.ListForemanClientsResponse{Clients: make([]*pb.ForemanClient, 0, len(clients))}
	for _, c := range clients {
		resp.Clients = append(resp.Clients, &pb.ForemanClient{
			Id:                strconv.Itoa(c.ID),
			Name:              c.Name,
			Type:              foremanClientType(c.Type),
			MinerCount:        int32(c.Miners.Total), //nolint:gosec // a miner count of one Foreman client
			MatchingAccountId: accountByName[accountNameKey(c.Name)],
		})
	}
	return resp, nil
}

// PreviewCustomerImport returns the result that ImportCustomers gives for the
// same plan. It changes no data.
func (s *Service) PreviewCustomerImport(ctx context.Context, plan *pb.CustomerImportPlan) (*pb.CustomerImportResult, error) {
	return s.runCustomerImport(ctx, plan, false)
}

// ImportCustomers creates customer accounts and allocates miners to them.
func (s *Service) ImportCustomers(ctx context.Context, plan *pb.CustomerImportPlan) (*pb.CustomerImportResult, error) {
	return s.runCustomerImport(ctx, plan, true)
}

func (s *Service) customerImportActor(ctx context.Context) (*session.Info, error) {
	if s.accounts == nil {
		return nil, fleeterror.NewUnimplementedError("customer import is not available")
	}
	info, err := session.GetInfo(ctx)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("error getting session info: %v", err)
	}
	return info, nil
}

// customerImportClient is the work for one mapping of the plan.
type customerImportClient struct {
	result *pb.CustomerImportClientResult
	miners []foreman.Miner
	// createName is the name of the account that the import must create.
	// Empty when the target account exists or the miners stay with the parent.
	createName string
	// assign contains the miners that the import must allocate.
	assign []pendingAssignment
}

type pendingAssignment struct {
	miner     foreman.Miner
	selection *hostedpb.MiningAssetSelection
}

func (s *Service) runCustomerImport(ctx context.Context, plan *pb.CustomerImportPlan, apply bool) (*pb.CustomerImportResult, error) {
	info, err := s.customerImportActor(ctx)
	if err != nil {
		return nil, err
	}
	if err := validateCustomerImportPlan(plan); err != nil {
		return nil, err
	}
	actorID, orgID, parentID := info.UserID, info.OrganizationID, plan.GetAccountId()

	// Read the accounts first. A caller that cannot manage customer accounts
	// gets no Foreman data.
	children, err := s.accounts.ListChildren(ctx, actorID, orgID, parentID)
	if err != nil {
		return nil, err
	}

	clients, err := s.fetchCustomerImportClients(ctx, plan)
	if err != nil {
		return nil, err
	}
	if err := resolveTargetAccounts(clients, plan.GetMappings(), children); err != nil {
		return nil, err
	}

	devices, err := s.pairedDevicesOf(ctx, orgID, clients)
	if err != nil {
		return nil, err
	}
	assets, err := s.assetsOf(ctx, actorID, orgID, parentID, devices)
	if err != nil {
		return nil, err
	}
	classifyMiners(clients, parentID, devices, assets)
	if err := s.holdMinersWithoutPools(ctx, clients, plan.GetAllowPoolRemoval()); err != nil {
		return nil, err
	}

	result := &pb.CustomerImportResult{Clients: make([]*pb.CustomerImportClientResult, 0, len(clients))}
	var allMiners []foreman.Miner
	for _, c := range clients {
		result.Clients = append(result.Clients, c.result)
		allMiners = append(allMiners, c.miners...)
	}

	if !apply {
		for _, c := range clients {
			c.result.MinersAllocated = int32(len(c.assign)) //nolint:gosec // bounded by the miner count
		}
		if plan.GetImportTags() {
			result.TagGroups = countTagsWithPairedMiner(allMiners, devices)
		}
		return result, nil
	}

	s.applyCustomerImport(ctx, actorID, orgID, parentID, clients)
	if plan.GetImportTags() {
		result.TagGroups = s.importTagGroups(ctx, orgID, allMiners)
	}
	return result, nil
}

func validateCustomerImportPlan(plan *pb.CustomerImportPlan) error {
	if plan.GetApiKey() == "" || plan.GetAccountId() == "" {
		return fleeterror.NewInvalidArgumentError("plan with api_key and account_id is required")
	}
	mappings := plan.GetMappings()
	if len(mappings) == 0 || len(mappings) > maxCustomerMappings {
		return fleeterror.NewInvalidArgumentErrorf("plan must contain 1 to %d mappings", maxCustomerMappings)
	}
	seen := make(map[string]bool, len(mappings))
	for _, m := range mappings {
		id := m.GetForemanClientId()
		if n, err := strconv.Atoi(id); err != nil || n <= 0 || strconv.Itoa(n) != id {
			return fleeterror.NewInvalidArgumentErrorf("invalid Foreman client ID %q", id)
		}
		if seen[id] {
			return fleeterror.NewInvalidArgumentErrorf("Foreman client %s has more than one mapping", id)
		}
		seen[id] = true
		switch m.GetAction() {
		case pb.CustomerImportAction_CUSTOMER_IMPORT_ACTION_OWN_MINERS:
		case pb.CustomerImportAction_CUSTOMER_IMPORT_ACTION_NEW_CUSTOMER:
			if utf8.RuneCountInString(strings.TrimSpace(m.GetAccountName())) > maxAccountNameLength {
				return fleeterror.NewInvalidArgumentErrorf("account name for Foreman client %s is too long", id)
			}
		case pb.CustomerImportAction_CUSTOMER_IMPORT_ACTION_EXISTING_CUSTOMER:
			if m.GetChildAccountId() == "" {
				return fleeterror.NewInvalidArgumentErrorf("Foreman client %s has no customer account", id)
			}
		case pb.CustomerImportAction_CUSTOMER_IMPORT_ACTION_UNSPECIFIED:
			return fleeterror.NewInvalidArgumentErrorf("Foreman client %s has no action", id)
		default:
			return fleeterror.NewInvalidArgumentErrorf("Foreman client %s has an unknown action", id)
		}
	}
	return nil
}

// fetchCustomerImportClients reads the Foreman clients of the plan and their
// miners. It fails as a whole, thus the import never starts on partial data.
func (s *Service) fetchCustomerImportClients(ctx context.Context, plan *pb.CustomerImportPlan) ([]*customerImportClient, error) {
	available, err := s.newClient(plan.GetApiKey(), "").ListClients(ctx)
	if err != nil {
		return nil, wrapForemanError(err)
	}
	nameByID := make(map[string]string, len(available))
	for _, c := range available {
		nameByID[strconv.Itoa(c.ID)] = c.Name
	}

	clients := make([]*customerImportClient, len(plan.GetMappings()))
	for i, m := range plan.GetMappings() {
		name, ok := nameByID[m.GetForemanClientId()]
		if !ok {
			return nil, fleeterror.NewInvalidArgumentErrorf("the API key cannot read Foreman client %s", m.GetForemanClientId())
		}
		clients[i] = &customerImportClient{result: &pb.CustomerImportClientResult{
			ForemanClientId:   m.GetForemanClientId(),
			ForemanClientName: name,
			Action:            m.GetAction(),
		}}
	}

	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(foremanFetchConcurrency)
	for _, c := range clients {
		g.Go(func() error {
			miners, err := s.newClient(plan.GetApiKey(), c.result.GetForemanClientId()).ListMiners(gctx)
			if err != nil {
				return err
			}
			c.miners = miners
			c.result.MinersInForeman = int32(len(miners)) //nolint:gosec // bounded by the Foreman page limit
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, wrapForemanError(err)
	}
	return clients, nil
}

// resolveTargetAccounts finds the customer account of each mapping, or the
// name of the account that the import must create.
func resolveTargetAccounts(clients []*customerImportClient, mappings []*pb.CustomerImportMapping, children []hostedaccounts.AccountSummary) error {
	byID := make(map[string]hostedaccounts.AccountSummary, len(children))
	byName := make(map[string]hostedaccounts.AccountSummary, len(children))
	for _, child := range children {
		byID[child.AccountID] = child
		key := accountNameKey(child.Name)
		if _, exists := byName[key]; !exists {
			byName[key] = child
		}
	}

	pendingNames := map[string]bool{}
	for i, c := range clients {
		m := mappings[i]
		switch m.GetAction() {
		case pb.CustomerImportAction_CUSTOMER_IMPORT_ACTION_EXISTING_CUSTOMER:
			child, ok := byID[m.GetChildAccountId()]
			if !ok {
				return fleeterror.NewInvalidArgumentErrorf("customer account for Foreman client %s was not found", m.GetForemanClientId())
			}
			c.result.AccountId, c.result.AccountName = child.AccountID, child.Name
		case pb.CustomerImportAction_CUSTOMER_IMPORT_ACTION_NEW_CUSTOMER:
			name := strings.TrimSpace(m.GetAccountName())
			if name == "" {
				name = strings.TrimSpace(c.result.GetForemanClientName())
			}
			if name == "" || utf8.RuneCountInString(name) > maxAccountNameLength {
				return fleeterror.NewInvalidArgumentErrorf("account name for Foreman client %s must contain 1 to %d characters", m.GetForemanClientId(), maxAccountNameLength)
			}
			// An account that has the name is used again. This makes a second
			// run of the same plan safe after a partial failure.
			if child, ok := byName[accountNameKey(name)]; ok {
				c.result.AccountId, c.result.AccountName = child.AccountID, child.Name
				continue
			}
			// Two mappings can name the same new account. The first creates it.
			c.result.AccountName = name
			c.result.AccountCreated = !pendingNames[accountNameKey(name)]
			c.createName = name
			pendingNames[accountNameKey(name)] = true
		case pb.CustomerImportAction_CUSTOMER_IMPORT_ACTION_OWN_MINERS,
			pb.CustomerImportAction_CUSTOMER_IMPORT_ACTION_UNSPECIFIED:
		}
	}
	return nil
}

// pairedDevicesOf returns the paired Fleet devices for the MAC addresses of
// the Foreman miners. The key is the normalized MAC address.
func (s *Service) pairedDevicesOf(ctx context.Context, orgID int64, clients []*customerImportClient) (map[string]*interfaces.PairedDeviceInfo, error) {
	var macs []string
	for _, c := range clients {
		for _, m := range c.miners {
			if mac := networking.NormalizeMAC(m.MAC); mac != "" {
				macs = append(macs, mac)
			}
		}
	}
	if len(macs) == 0 {
		return map[string]*interfaces.PairedDeviceInfo{}, nil
	}
	devices, err := s.deviceStore.GetPairedDevicesByMACAddresses(ctx, macs, orgID)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("failed to look up devices by MAC: %v", err)
	}
	if devices == nil {
		devices = map[string]*interfaces.PairedDeviceInfo{}
	}
	return devices, nil
}

// assetsOf returns the allocation state of the devices. The key is the
// internal device ID. A device that the actor cannot read has no entry.
func (s *Service) assetsOf(ctx context.Context, actorID, orgID int64, parentID string, devices map[string]*interfaces.PairedDeviceInfo) (map[int64]*hostedpb.AccountAsset, error) {
	refs := make([]*hostedpb.MiningAssetReference, 0, len(devices))
	seen := make(map[int64]bool, len(devices))
	for _, d := range devices {
		if d.DeviceID <= 0 || seen[d.DeviceID] {
			continue
		}
		seen[d.DeviceID] = true
		refs = append(refs, &hostedpb.MiningAssetReference{Kind: hostedpb.MiningAssetKind_MINING_ASSET_KIND_MINER, Id: d.DeviceID})
	}

	assets := make(map[int64]*hostedpb.AccountAsset, len(refs))
	for start := 0; start < len(refs); start += assetBatchSize {
		end := min(start+assetBatchSize, len(refs))
		resp, err := s.accounts.ListAssets(ctx, actorID, orgID, &hostedpb.ListAccountAssetsRequest{AccountId: parentID, SelectedAssets: refs[start:end]})
		if err != nil {
			return nil, err
		}
		if !resp.GetCanViewAssignments() || !resp.GetCanManageAssignments() {
			return nil, fleeterror.NewForbiddenError("the account cannot allocate miners")
		}
		for _, asset := range resp.GetAssets() {
			if asset.GetKind() == hostedpb.MiningAssetKind_MINING_ASSET_KIND_MINER {
				assets[asset.GetId()] = asset
			}
		}
	}
	return assets, nil
}

// classifyMiners sets the counters and issues of each client and collects the
// miners that the import must allocate.
func classifyMiners(clients []*customerImportClient, parentID string, devices map[string]*interfaces.PairedDeviceInfo, assets map[int64]*hostedpb.AccountAsset) {
	claimed := map[int64]bool{}
	for _, c := range clients {
		ownMiners := c.result.GetAction() == pb.CustomerImportAction_CUSTOMER_IMPORT_ACTION_OWN_MINERS
		for _, m := range c.miners {
			device := devices[networking.NormalizeMAC(m.MAC)]
			if device == nil || device.DeviceID <= 0 {
				c.addIssue(m, pb.CustomerImportMinerStatus_CUSTOMER_IMPORT_MINER_STATUS_NOT_IN_FLEET, "")
				continue
			}
			if claimed[device.DeviceID] {
				c.addIssue(m, pb.CustomerImportMinerStatus_CUSTOMER_IMPORT_MINER_STATUS_DUPLICATE, "")
				continue
			}
			claimed[device.DeviceID] = true

			asset := assets[device.DeviceID]
			if asset == nil {
				c.addIssue(m, pb.CustomerImportMinerStatus_CUSTOMER_IMPORT_MINER_STATUS_NOT_AVAILABLE, "")
				continue
			}
			owner := asset.GetOwnerAccountId()
			switch {
			case ownMiners && owner == parentID, !ownMiners && owner != "" && owner == c.result.GetAccountId():
				c.result.MinersUnchanged++
			case owner != parentID:
				// The miner, or a part of it, is allocated to a customer.
				c.addIssue(m, pb.CustomerImportMinerStatus_CUSTOMER_IMPORT_MINER_STATUS_OTHER_CUSTOMER, asset.GetOwnerAccountName())
			case !asset.GetAvailable() || asset.GetOutsidePolicy():
				c.addIssue(m, pb.CustomerImportMinerStatus_CUSTOMER_IMPORT_MINER_STATUS_NOT_AVAILABLE, "")
			default:
				c.assign = append(c.assign, pendingAssignment{miner: m, selection: &hostedpb.MiningAssetSelection{
					Kind:             hostedpb.MiningAssetKind_MINING_ASSET_KIND_MINER,
					Id:               device.DeviceID,
					ExpectedRevision: asset.GetRevision(),
				}})
			}
		}
	}
}

// holdMinersWithoutPools sets the pool state of each client that gets miners.
// When the owner of a miner changes, Fleet applies the default pool
// configuration of the new owner to the miner, or removes the pools if the new
// owner has none. Thus the import does not allocate miners to an account
// without a default pool configuration, unless the plan allows pool removal.
// The import creates the account, and a subsequent run allocates the miners
// after the account gets its pool configuration.
func (s *Service) holdMinersWithoutPools(ctx context.Context, clients []*customerImportClient, allowPoolRemoval bool) error {
	states := map[string]pb.CustomerImportPoolState{}
	for _, c := range clients {
		if len(c.assign) == 0 {
			continue // no miner changes its owner
		}
		// An account that the import must create has no pool configuration.
		state := pb.CustomerImportPoolState_CUSTOMER_IMPORT_POOL_STATE_NO_DEFAULT
		if c.createName == "" {
			accountID := c.result.GetAccountId()
			known, ok := states[accountID]
			if !ok {
				var err error
				if known, err = s.poolStateOf(ctx, accountID); err != nil {
					return err
				}
				states[accountID] = known
			}
			state = known
		}
		c.result.PoolState = state
		if state != pb.CustomerImportPoolState_CUSTOMER_IMPORT_POOL_STATE_DEFAULT && !allowPoolRemoval {
			c.result.MinersHeld = int32(len(c.assign)) //nolint:gosec // bounded by the miner count
			c.assign = nil
		}
	}
	return nil
}

// poolStateOf reports whether the customer account has a default pool
// configuration. A caller that cannot read the pool configurations of the
// account gets the state UNKNOWN.
func (s *Service) poolStateOf(ctx context.Context, accountID string) (pb.CustomerImportPoolState, error) {
	if s.pools == nil {
		return pb.CustomerImportPoolState_CUSTOMER_IMPORT_POOL_STATE_UNKNOWN, nil
	}
	// The pool configuration service reads only the account that the request
	// selects, and it does the authorization for that account.
	selected, err := hostedaccounts.WithRequestAccountID(ctx, accountID)
	var hasDefault bool
	if err == nil {
		hasDefault, err = s.pools.HasDefault(selected, accountID)
	}
	switch {
	case fleeterror.IsForbiddenError(err):
		return pb.CustomerImportPoolState_CUSTOMER_IMPORT_POOL_STATE_UNKNOWN, nil
	case err != nil:
		return pb.CustomerImportPoolState_CUSTOMER_IMPORT_POOL_STATE_UNSPECIFIED, err
	case hasDefault:
		return pb.CustomerImportPoolState_CUSTOMER_IMPORT_POOL_STATE_DEFAULT, nil
	default:
		return pb.CustomerImportPoolState_CUSTOMER_IMPORT_POOL_STATE_NO_DEFAULT, nil
	}
}

func (c *customerImportClient) addIssue(m foreman.Miner, status pb.CustomerImportMinerStatus, ownerName string) {
	switch status {
	case pb.CustomerImportMinerStatus_CUSTOMER_IMPORT_MINER_STATUS_NOT_IN_FLEET:
		c.result.MinersNotInFleet++
	case pb.CustomerImportMinerStatus_CUSTOMER_IMPORT_MINER_STATUS_OTHER_CUSTOMER:
		c.result.MinersOtherCustomer++
	case pb.CustomerImportMinerStatus_CUSTOMER_IMPORT_MINER_STATUS_DUPLICATE:
		c.result.MinersDuplicate++
	case pb.CustomerImportMinerStatus_CUSTOMER_IMPORT_MINER_STATUS_NOT_AVAILABLE:
		c.result.MinersNotAvailable++
	case pb.CustomerImportMinerStatus_CUSTOMER_IMPORT_MINER_STATUS_FAILED:
		c.result.MinersFailed++
	case pb.CustomerImportMinerStatus_CUSTOMER_IMPORT_MINER_STATUS_UNSPECIFIED:
	}
	if len(c.result.Issues) >= maxMinerIssues {
		return
	}
	c.result.Issues = append(c.result.Issues, &pb.CustomerImportMinerIssue{
		Name:             m.Name,
		MacAddress:       networking.NormalizeMAC(m.MAC),
		IpAddress:        m.IP,
		Status:           status,
		OwnerAccountName: ownerName,
	})
}

// applyCustomerImport creates the accounts and allocates the miners. A failure
// for one Foreman client does not stop the import of the other clients.
func (s *Service) applyCustomerImport(ctx context.Context, actorID, orgID int64, parentID string, clients []*customerImportClient) {
	// Two mappings can name the same new account. The account is created once.
	createdByName := map[string]string{}
	for _, c := range clients {
		if c.createName != "" {
			key := accountNameKey(c.createName)
			accountID, done := createdByName[key]
			if !done {
				created, err := s.accounts.CreateChild(ctx, actorID, orgID, parentID, c.createName, 0, hostedaccounts.DefaultCapabilities, true)
				if err != nil {
					slog.Warn("customer import: failed to create account", "foreman_client_id", c.result.GetForemanClientId(), "error", err)
					c.result.AccountCreated = false
					c.fail(c.assign, err)
					continue
				}
				accountID = created.AccountID
				createdByName[key] = accountID
			}
			c.result.AccountId = accountID
		}
		if c.result.GetAccountId() == "" {
			continue // the miners stay with the parent account
		}

		for start := 0; start < len(c.assign); start += assetBatchSize {
			batch := c.assign[start:min(start+assetBatchSize, len(c.assign))]
			failed, err := s.assignBatch(ctx, actorID, orgID, parentID, c.result.GetAccountId(), batch)
			c.result.MinersAllocated += int32(len(batch) - len(failed)) //nolint:gosec // bounded by the batch size
			if err != nil {
				slog.Warn("customer import: failed to allocate miners", "foreman_client_id", c.result.GetForemanClientId(), "failed", len(failed), "error", err)
				c.fail(failed, err)
			}
		}
	}
}

// assignBatch allocates the miners of batch to the account. The hosted
// accounts service accepts or rejects a request as a whole. When it rejects a
// request, assignBatch divides the batch, thus one miner that cannot be
// allocated does not stop the others. It returns the miners that failed and
// the first error.
func (s *Service) assignBatch(ctx context.Context, actorID, orgID int64, parentID, childID string, batch []pendingAssignment) ([]pendingAssignment, error) {
	selections := make([]*hostedpb.MiningAssetSelection, len(batch))
	for i, p := range batch {
		selections[i] = p.selection
	}
	err := s.accounts.AssignAssets(ctx, actorID, orgID, &hostedpb.AssignAccountAssetsRequest{
		AccountId:      parentID,
		ChildAccountId: childID,
		Intent:         hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN,
		Assets:         selections,
	})
	if err == nil {
		return nil, nil
	}
	if len(batch) == 1 || ctx.Err() != nil || !dependsOnAssets(err) {
		return batch, err
	}

	half := len(batch) / 2
	failedLeft, errLeft := s.assignBatch(ctx, actorID, orgID, parentID, childID, batch[:half])
	failedRight, errRight := s.assignBatch(ctx, actorID, orgID, parentID, childID, batch[half:])
	if errLeft == nil {
		errLeft = errRight
	}
	return append(failedLeft, failedRight...), errLeft
}

// dependsOnAssets reports whether a smaller request can succeed after err.
// A request that the service rejects because of the actor or the account
// fails again for each part.
func dependsOnAssets(err error) bool {
	var fleetErr fleeterror.FleetError
	if !errors.As(err, &fleetErr) {
		return true
	}
	return !slices.Contains(accountOrActorCodes, fleetErr.GRPCCode)
}

// accountOrActorCodes are the codes of errors that do not depend on the
// assets of a request.
var accountOrActorCodes = []connect.Code{
	connect.CodePermissionDenied, connect.CodeUnauthenticated, connect.CodeInvalidArgument,
	connect.CodeDeadlineExceeded, connect.CodeCanceled,
}

func (c *customerImportClient) fail(assignments []pendingAssignment, err error) {
	for _, p := range assignments {
		c.addIssue(p.miner, pb.CustomerImportMinerStatus_CUSTOMER_IMPORT_MINER_STATUS_FAILED, "")
	}
	if c.result.Error == "" {
		c.result.Error = customerImportErrorText(err)
	}
}

// customerImportErrorText returns a message for the result. It gives the
// message of an expected error and hides the details of other errors.
func customerImportErrorText(err error) string {
	var fleetErr fleeterror.FleetError
	if errors.As(err, &fleetErr) && fleetErr.IsExpected() && fleetErr.DebugMessage != "" {
		return fleetErr.DebugMessage
	}
	return "Fleet could not complete the change. Try again."
}

// countTagsWithPairedMiner returns the number of tags that have one or more
// paired miners. ImportCustomers makes or fills one group for each such tag.
func countTagsWithPairedMiner(miners []foreman.Miner, devices map[string]*interfaces.PairedDeviceInfo) int32 {
	paired := make(map[string]bool, len(miners))
	for _, m := range miners {
		if devices[networking.NormalizeMAC(m.MAC)] != nil {
			paired[strconv.Itoa(m.ID)] = true
		}
	}
	var count int32
	for _, g := range tagGroups(miners) {
		for _, id := range g.MinerSourceIDs {
			if paired[id] {
				count++
				break
			}
		}
	}
	return count
}

// importTagGroups makes one group for each Foreman tag and returns the number
// of groups that it created. It sets no miner name and no worker name.
func (s *Service) importTagGroups(ctx context.Context, orgID int64, miners []foreman.Miner) int32 {
	groups := tagGroups(miners)
	if len(groups) == 0 {
		return 0
	}
	data := &fleetimport.ImportData{Groups: groups, Miners: make([]fleetimport.ImportMiner, 0, len(miners))}
	for _, m := range miners {
		data.Miners = append(data.Miners, fleetimport.ImportMiner{SourceID: strconv.Itoa(m.ID), MAC: m.MAC})
	}
	return int32(len(s.importer.ImportGroups(ctx, orgID, data))) //nolint:gosec // bounded by the tag count
}

func accountNameKey(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

func foremanClientType(value string) pb.ForemanClientType {
	switch strings.ToLower(value) {
	case foreman.ClientTypePrivate:
		return pb.ForemanClientType_FOREMAN_CLIENT_TYPE_PRIVATE
	case foreman.ClientTypeColo:
		return pb.ForemanClientType_FOREMAN_CLIENT_TYPE_COLO
	default:
		return pb.ForemanClientType_FOREMAN_CLIENT_TYPE_UNSPECIFIED
	}
}
