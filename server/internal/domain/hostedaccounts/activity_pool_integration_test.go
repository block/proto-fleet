package hostedaccounts_test

import (
	"encoding/json"
	"testing"

	"connectrpc.com/authn"
	activitypb "github.com/block/proto-fleet/server/generated/grpc/activity/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	activitymodels "github.com/block/proto-fleet/server/internal/domain/activity/models"
	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/block/proto-fleet/server/internal/domain/session"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestSubclientActivityShowsPoolConfigurationChanges(t *testing.T) {
	f := setup(t)
	legacy, _, _, cipher, userCtx := poolFixture(t, f)
	parent := f.client(t, "Parent", f.user, hostedaccounts.AllCapabilities)
	child, err := f.svc.CreateChild(t.Context(), f.user, f.org, parent.AccountID, "Subclient", f.user, hostedaccounts.AllCapabilities)
	require.NoError(t, err)
	siblingAdmin := addUser(t, f.db, f.org)
	sibling, err := f.svc.CreateChild(t.Context(), f.user, f.org, parent.AccountID, "Sibling", siblingAdmin, hostedaccounts.AllCapabilities)
	require.NoError(t, err)

	ctx, err := hostedaccounts.WithRequestAccountID(userCtx, child.AccountID)
	require.NoError(t, err)
	service := poolconfigurations.NewService(f.db, poolconfigurations.NewRepository(cipher), legacy, nil)
	secret := "pool-secret-password"
	options := poolconfigurations.RevisionOptions{Name: "Primary", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://pool.example", Username: "payout-user", Password: &secret}}}
	first, err := service.Create(ctx, child.AccountID, options)
	require.NoError(t, err)
	options.Name = "Backup"
	second, err := service.Create(ctx, child.AccountID, options)
	require.NoError(t, err)
	require.NoError(t, service.SetDefault(ctx, child.AccountID, second.ID, second.Version))
	copied, err := service.Duplicate(ctx, child.AccountID, first.ID, "Copy")
	require.NoError(t, err)
	require.NoError(t, service.Archive(ctx, child.AccountID, copied.ID, copied.Version))

	hostCtx := authn.SetInfo(t.Context(), &session.Info{UserID: f.host, OrganizationID: f.org, AuthMethod: session.AuthMethodSession})
	_, err = service.Create(hostCtx, "", options)
	require.NoError(t, err, "organization pool changes carry no account and stay out of account feeds")

	q := sqlc.New(f.db)
	user := poolconfigurations.Principal{Scope: poolconfigurations.Scope{OrganizationID: f.org, AccountID: child.ID}, ActorID: f.user, UserID: "pool-actor", Username: "pool-actor", AccountID: child.AccountID, AccountName: child.Name}
	system := user
	system.ActorID, system.UserID, system.Username = 0, "", ""
	require.NoError(t, poolconfigurations.RecordRemovalAudit(t.Context(), q, user, uuid.NewString(), first.ID, true))
	require.NoError(t, poolconfigurations.RecordRemovalAudit(t.Context(), q, user, uuid.NewString(), first.ID, false))
	require.NoError(t, poolconfigurations.RecordRemovalAudit(t.Context(), q, system, uuid.NewString(), "", false))
	require.NoError(t, poolconfigurations.RecordLifecycleAssignmentAudit(t.Context(), q, system, second.ID, uuid.NewString()))
	// Reviewed equipment confirmations need miner integrations, so record their rows as that writer does.
	for _, eventType := range []string{poolconfigurations.EventUpdate, poolconfigurations.EventApply} {
		_, err = f.db.ExecContext(t.Context(), `INSERT INTO activity_log(event_id,organization_id,event_category,event_type,description,result,actor_type,username,metadata) VALUES($1,$2,'pool',$3,$3,'success','user','pool-actor',jsonb_build_object('account_id',$4::text,'configuration_id',$5::text,'password',$6::text))`, uuid.New(), f.org, eventType, child.AccountID, first.ID, secret)
		require.NoError(t, err)
	}

	request := &pb.ListAccountActivitiesRequest{AccountId: child.AccountID, PageSize: 100, Filter: &activitypb.ActivityFilter{EventCategories: []string{"pool"}}}
	page, err := f.svc.Activities(t.Context(), f.user, f.org, request)
	require.NoError(t, err)
	entries := map[string]string{}
	for _, entry := range page.Activities {
		require.NotNil(t, entry.CreatedAt)
		require.Equal(t, string(activitymodels.ActorUser), entry.ActorType)
		require.Nil(t, entry.UserId)
		require.Nil(t, entry.Username)
		require.Empty(t, entry.Metadata.AsMap())
		entries[entry.EventType] = entry.Description
	}
	require.Equal(t, map[string]string{
		poolconfigurations.EventCreate:                "Created pool configuration",
		poolconfigurations.EventSetDefault:            "Changed default pool configuration",
		poolconfigurations.EventDuplicate:             "Duplicated pool configuration",
		poolconfigurations.EventArchive:               "Archived pool configuration",
		poolconfigurations.EventUpdate:                "Updated pool configuration",
		poolconfigurations.EventApply:                 "Applied pool configuration to miners",
		poolconfigurations.EventUnassign:              "Unassigned pool configuration",
		poolconfigurations.EventClearPoolsAndUnassign: "Cleared miner pools and unassigned configuration",
	}, entries, "per-miner system lifecycle rows stay out of the feed")
	for _, eventType := range poolconfigurations.AuditEvents {
		_, listed := entries[eventType]
		require.True(t, listed || eventType == poolconfigurations.EventApplyDefault, "account feed must list %s", eventType)
	}
	require.EqualValues(t, 9, page.TotalCount, "two creations and seven other pool changes")
	encoded, err := json.Marshal(page)
	require.NoError(t, err)
	for _, private := range []string{secret, "payout-user", "pool.example", "pool-actor", first.ID, first.RevisionID} {
		require.NotContains(t, string(encoded), private)
	}

	parentPage, err := f.svc.Activities(t.Context(), f.user, f.org, &pb.ListAccountActivitiesRequest{AccountId: parent.AccountID, PageSize: 100, Filter: request.Filter})
	require.NoError(t, err)
	require.Empty(t, parentPage.Activities, "subclient pool changes stay in the subclient feed")
	_, err = f.svc.Activities(t.Context(), siblingAdmin, f.org, request)
	require.Error(t, err, "a sibling administrator cannot read the subclient feed")
	siblingPage, err := f.svc.Activities(t.Context(), siblingAdmin, f.org, &pb.ListAccountActivitiesRequest{AccountId: sibling.AccountID, PageSize: 100, Filter: request.Filter})
	require.NoError(t, err)
	require.Empty(t, siblingPage.Activities)
}
