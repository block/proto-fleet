package hostedaccounts_test

import (
	"testing"

	"connectrpc.com/connect"
	hostedpb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/poolconfigurations/v1"
	domain "github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/stretchr/testify/require"
)

func TestSharedPoolRPCDefaultRequiresAccountManagementAuthority(t *testing.T) {
	f := newRPCFixture(t)
	ctx := t.Context()
	admin := f.addUser(t, "default-admin", false)
	parent := f.account(t, "Customer", admin, domain.AllCapabilities)
	child, err := f.accounts.CreateChild(ctx, admin, f.org, parent.AccountID, "Subclient", admin, domain.AllCapabilities)
	require.NoError(t, err)
	cookie := f.login(t, "default-admin").Header().Get("Set-Cookie")
	viewer := f.addUser(t, "default-viewer", false)
	viewerCookie := f.login(t, "default-viewer").Header().Get("Set-Cookie")
	for _, accountID := range []string{parent.AccountID, child.Account.AccountID} {
		t.Run(accountID, func(t *testing.T) {
			createConfig := func(name string) *pb.Configuration {
				t.Helper()
				created, err := f.configurations.CreateConfiguration(ctx, rpcRequest(&pb.CreateConfigurationRequest{AccountId: accountID, Configuration: &pb.ConfigurationInput{Name: name, Pools: []*pb.PoolInput{{Url: "stratum+tcp://pool.example", Username: "payout"}}}}, cookie, accountID))
				require.NoError(t, err)
				return created.Msg.Configuration
			}
			first, second := createConfig("First"), createConfig("Second")
			require.True(t, first.IsDefault)
			require.False(t, second.IsDefault)
			request := &pb.SetDefaultConfigurationRequest{AccountId: accountID, ConfigurationId: second.ConfigurationId, ExpectedVersion: second.Version}
			require.NoError(t, f.accounts.SetMembership(ctx, admin, f.org, accountID, viewer, domain.RoleViewer))
			_, err := f.configurations.SetDefaultConfiguration(ctx, rpcRequest(request, viewerCookie, accountID))
			require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
			_, err = f.configurations.SetDefaultConfiguration(ctx, rpcRequest(request, cookie, accountID))
			require.NoError(t, err)
			listed, err := f.configurations.ListConfigurations(ctx, rpcRequest(&pb.ListConfigurationsRequest{AccountId: accountID}, cookie, accountID))
			require.NoError(t, err)
			require.Len(t, listed.Msg.Configurations, 2)
			for _, config := range listed.Msg.Configurations {
				require.Equal(t, config.ConfigurationId == second.ConfigurationId, config.IsDefault)
			}
		})
	}
	listed, err := f.configurations.ListConfigurations(ctx, rpcRequest(&pb.ListConfigurationsRequest{AccountId: child.AccountID}, cookie, child.AccountID))
	require.NoError(t, err)
	config := listed.Msg.Configurations[0]
	require.NoError(t, f.accounts.ConfigureChild(ctx, admin, f.org, child.AccountID, domain.AllCapabilities&^domain.ManagePools, false))
	_, err = f.configurations.SetDefaultConfiguration(ctx, rpcRequest(&pb.SetDefaultConfigurationRequest{AccountId: child.AccountID, ConfigurationId: config.ConfigurationId, ExpectedVersion: config.Version}, cookie, child.AccountID))
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err), "account administrators still require the delegated ManagePools capability")
}

func TestAccountKeyCannotSelectMoveOrClearDefaultPool(t *testing.T) {
	f := newRPCFixture(t)
	ctx := t.Context()
	account := f.account(t, "Customer", f.host, domain.AllCapabilities)
	// The issuer administers pools and the key carries ManagePools; neither widens default authority.
	key, err := f.client.CreateAccountKey(ctx, rpcRequest(&hostedpb.CreateAccountKeyRequest{AccountId: account.AccountID, Name: "Pool automation", Capabilities: uint64(domain.MachineCapabilities)}, f.cookie, account.AccountID))
	require.NoError(t, err)
	secret := key.Msg.Secret
	input := func(name string) *pb.CreateConfigurationRequest {
		return &pb.CreateConfigurationRequest{AccountId: account.AccountID, Configuration: &pb.ConfigurationInput{Name: name, Pools: []*pb.PoolInput{{Url: "stratum+tcp://pool.example:3333", Username: "payout"}}}}
	}
	list := func() []*pb.Configuration {
		t.Helper()
		listed, err := f.configurations.ListConfigurations(ctx, rpcRequest(&pb.ListConfigurationsRequest{AccountId: account.AccountID}, f.cookie, account.AccountID))
		require.NoError(t, err)
		return listed.Msg.Configurations
	}

	_, err = f.configurations.CreateConfiguration(ctx, keyRequest(input("Initial"), secret, account.AccountID))
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err), "the first configuration would become the default")
	require.Empty(t, list(), "a rejected initial default leaves no configuration behind")
	created, err := f.configurations.CreateConfiguration(ctx, rpcRequest(input("Retired"), f.cookie, account.AccountID))
	require.NoError(t, err)
	retired := created.Msg.Configuration
	_, err = f.configurations.ArchiveConfiguration(ctx, rpcRequest(&pb.ArchiveConfigurationRequest{AccountId: account.AccountID, ConfigurationId: retired.ConfigurationId, ExpectedVersion: retired.Version}, f.cookie, account.AccountID))
	require.NoError(t, err)
	_, err = f.configurations.DuplicateConfiguration(ctx, keyRequest(&pb.DuplicateConfigurationRequest{AccountId: account.AccountID, ConfigurationId: retired.ConfigurationId, Name: "Revived"}, secret, account.AccountID))
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err), "a duplicate into an empty library would become the default")
	require.Empty(t, list())

	created, err = f.configurations.CreateConfiguration(ctx, rpcRequest(input("Interactive"), f.cookie, account.AccountID))
	require.NoError(t, err)
	initial := created.Msg.Configuration
	require.True(t, initial.IsDefault)

	created, err = f.configurations.CreateConfiguration(ctx, keyRequest(input("Automation"), secret, account.AccountID))
	require.NoError(t, err, "automation can still add non-default configurations")
	automated := created.Msg.Configuration
	require.False(t, automated.IsDefault)
	duplicated, err := f.configurations.DuplicateConfiguration(ctx, keyRequest(&pb.DuplicateConfigurationRequest{AccountId: account.AccountID, ConfigurationId: automated.ConfigurationId, Name: "Copy"}, secret, account.AccountID))
	require.NoError(t, err)
	require.False(t, duplicated.Msg.Configuration.IsDefault)

	_, err = f.configurations.SetDefaultConfiguration(ctx, keyRequest(&pb.SetDefaultConfigurationRequest{AccountId: account.AccountID, ConfigurationId: automated.ConfigurationId, ExpectedVersion: automated.Version}, secret, account.AccountID))
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	edit := func(config *pb.Configuration, name, url string) *pb.ReviewEditRequest {
		pool := &pb.PoolInput{SlotId: config.Pools[0].SlotId, Url: url, Username: "payout"}
		if url != config.Pools[0].Url {
			pool.Password = new(string)
		}
		return &pb.ReviewEditRequest{AccountId: account.AccountID, ConfigurationId: config.ConfigurationId, ExpectedVersion: config.Version, Configuration: &pb.ConfigurationInput{Name: name, Pools: []*pb.PoolInput{pool}}}
	}
	_, err = f.configurations.ReviewEdit(ctx, keyRequest(edit(initial, initial.Name, "stratum+tcp://redirect.example:3333"), secret, account.AccountID))
	require.ErrorContains(t, err, "only an interactive user session can change the default", "new default settings redirect newly admitted equipment")
	renamed, err := f.configurations.ReviewEdit(ctx, keyRequest(edit(initial, "Renamed", initial.Pools[0].Url), secret, account.AccountID))
	require.NoError(t, err, "a rename keeps the default's pools")
	require.False(t, renamed.Msg.SettingsChanged)
	sessionReview, err := f.configurations.ReviewEdit(ctx, rpcRequest(edit(initial, initial.Name, "stratum+tcp://redirect.example:3333"), f.cookie, account.AccountID))
	require.NoError(t, err)
	_, err = f.configurations.ConfirmReview(ctx, keyRequest(&pb.ConfirmReviewRequest{AccountId: account.AccountID, ReviewId: sessionReview.Msg.ReviewId}, secret, account.AccountID))
	require.ErrorContains(t, err, "only an interactive user session can change the default", "a key cannot confirm the issuer's default settings review")
	editedReview, err := f.configurations.ReviewEdit(ctx, keyRequest(edit(automated, automated.Name, "stratum+tcp://other.example:3333"), secret, account.AccountID))
	require.NoError(t, err)
	edited, err := f.configurations.ConfirmReview(ctx, keyRequest(&pb.ConfirmReviewRequest{AccountId: account.AccountID, ReviewId: editedReview.Msg.ReviewId}, secret, account.AccountID))
	require.NoError(t, err, "automation can still edit non-default configurations")
	automated = edited.Msg.Configuration
	_, err = f.configurations.ArchiveConfiguration(ctx, keyRequest(&pb.ArchiveConfigurationRequest{AccountId: account.AccountID, ConfigurationId: initial.ConfigurationId, ExpectedVersion: initial.Version}, secret, account.AccountID))
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err), "archiving the default would promote another configuration")
	_, err = f.configurations.ArchiveConfiguration(ctx, keyRequest(&pb.ArchiveConfigurationRequest{AccountId: account.AccountID, ConfigurationId: duplicated.Msg.Configuration.ConfigurationId, ExpectedVersion: duplicated.Msg.Configuration.Version}, secret, account.AccountID))
	require.NoError(t, err, "automation can still archive non-default configurations")
	for _, config := range list() {
		require.Equal(t, config.ConfigurationId == initial.ConfigurationId, config.IsDefault)
	}

	_, err = f.configurations.SetDefaultConfiguration(ctx, rpcRequest(&pb.SetDefaultConfigurationRequest{AccountId: account.AccountID, ConfigurationId: automated.ConfigurationId, ExpectedVersion: automated.Version}, f.cookie, account.AccountID))
	require.NoError(t, err, "an interactive pool manager still changes the default")
	for _, config := range list() {
		require.Equal(t, config.ConfigurationId == automated.ConfigurationId, config.IsDefault)
	}
}
