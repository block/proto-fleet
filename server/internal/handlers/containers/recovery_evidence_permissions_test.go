package containers_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "github.com/block/proto-fleet/server/generated/grpc/containers/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/domain/command"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/miner/interfaces"
	"github.com/block/proto-fleet/server/internal/handlers/containers"
	"github.com/block/proto-fleet/server/internal/handlers/handlerstest"
	"github.com/block/proto-fleet/server/internal/testutil"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// evidenceMiner is both the controller's handle and its lookup.
type evidenceMiner struct {
	command.CachedMinerGetter
	interfaces.Miner
	snapshots []sdk.RecoveryEvidenceSummary
	document  string
	reads     int
}

func (m *evidenceMiner) GetMinerForCommand(context.Context, int64) (interfaces.Miner, error) {
	return m, nil
}

func (m *evidenceMiner) ControllerRecords(_ context.Context, req sdk.ControllerRecordsRequest) (sdk.ControllerRecordsResult, error) {
	m.reads++
	evidence := &sdk.RecoveryEvidenceResult{Outcome: sdk.RecoveryEvidenceNotFound}
	if req.Kind == sdk.ControllerRecordsKindEvidenceList {
		evidence = &sdk.RecoveryEvidenceResult{Outcome: sdk.RecoveryEvidenceRead, Snapshots: m.snapshots, LimitReached: true}
	}
	for _, summary := range m.snapshots {
		if summary.EvidenceID == req.Evidence.EvidenceID {
			evidence = &sdk.RecoveryEvidenceResult{Outcome: sdk.RecoveryEvidenceRead, Snapshot: &sdk.RecoveryEvidenceSnapshot{Summary: summary, Document: []byte(m.document)}}
		}
	}
	return sdk.ControllerRecordsResult{Evidence: evidence}, nil
}

// Recovery evidence must use the controller-log permissions at the site recorded
// for each installation. The container is at another site by now, so a check at
// its current site would let the denied cases pass.
func TestRecoveryEvidenceRequiresLogPermissionsAtTheRecordedSite(t *testing.T) {
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	dbs := testutil.NewDatabaseService(t, cfg)
	orgID := dbs.CreateSuperAdminUser().OrganizationID
	q := sqlc.New(dbs.DB)
	north, err := q.CreateSite(t.Context(), sqlc.CreateSiteParams{OrgID: orgID, Name: "North", Slug: "north"})
	require.NoError(t, err)
	south, err := q.CreateSite(t.Context(), sqlc.CreateSiteParams{OrgID: orgID, Name: "South", Slug: "south"})
	require.NoError(t, err)
	west, err := q.CreateSite(t.Context(), sqlc.CreateSiteParams{OrgID: orgID, Name: "West", Slug: "west"})
	require.NoError(t, err)
	identifier := seedAlarmController(t, dbs.DB, dbs, orgID, &south.ID)
	insert := func(query string, args ...any) int64 {
		t.Helper()
		var id int64
		require.NoError(t, dbs.DB.QueryRowContext(t.Context(), query, args...).Scan(&id))
		return id
	}
	const mac = "02:c1:00:00:00:01"
	device := insert(`INSERT INTO container_inventory(device_id,observed_at,org_id) SELECT id,now(),$2 FROM device WHERE device_identifier=$1 RETURNING device_id`, identifier, orgID)
	tank := insert(`INSERT INTO container_tank(device_id,position,first_seen_at,last_seen_at) VALUES($1,1,now(),now()) RETURNING id`, device)
	module := insert(`INSERT INTO container_module(tank_id,position,first_seen_at,last_seen_at,state) VALUES($1,1,now(),now(),'active') RETURNING id`, tank)
	board := insert(`INSERT INTO hashboard(org_id,first_seen_at,last_seen_at) VALUES($1,now(),now()) RETURNING id`, orgID)
	insert(`INSERT INTO hashboard_identity(org_id,kind,value,hashboard_id) VALUES($1,'mac',$2,$3) RETURNING hashboard_id`, orgID, mac, board)
	now := time.Now().UTC().Truncate(time.Microsecond)
	install := func(site int64, installed time.Time, removed *time.Time) int64 {
		// Fleet saw the board until its removal.
		return insert(`INSERT INTO hashboard_installation(hashboard_id,module_id,position,site_id,installed_at,last_seen_at,removed_at) VALUES($1,$2,1,$3,$4,COALESCE($5,now()),$5) RETURNING id`, board, module, site, installed, removed)
	}
	// A denial must not contain the site's ID, because the caller did not send it.
	requireDenied := func(t *testing.T, err error, read string) {
		t.Helper()
		require.True(t, fleeterror.IsForbiddenError(err), "%s: got %v", read, err)
		require.NotContains(t, err.Error(), "site_id", read)
	}
	moved := now.Add(-48 * time.Hour)
	atNorth := install(north.ID, now.Add(-96*time.Hour), &moved)
	atSouth := install(south.ID, moved.Add(time.Hour), nil)

	summary := func(id string, at time.Time) sdk.RecoveryEvidenceSummary {
		return sdk.RecoveryEvidenceSummary{EvidenceID: id, EpisodeID: "cycle-7", MACAddress: mac, Trigger: "ready_recovery", Causes: []string{"HASHBOARD_ERROR_CAUSE_BOARD_UNDER_VOLTAGE"}, CapturedAt: at, CapturedBy: "ct1-a", Truncated: true, PayloadBytes: 9}
	}
	wire := func(id string, at time.Time, installation int64) *pb.BoardRecoveryEvidence {
		return &pb.BoardRecoveryEvidence{EvidenceId: id, EpisodeId: "cycle-7", InstallationId: installation, CapturedAt: timestamppb.New(at), CapturedBy: "ct1-a", Trigger: "ready_recovery", Causes: []string{"HASHBOARD_ERROR_CAUSE_BOARD_UNDER_VOLTAGE"}, Truncated: true, PayloadBytes: 9}
	}
	// No poll saw the container when the controller captured the middle snapshot.
	southAt, betweenAt, northAt := now, moved.Add(30*time.Minute), moved.Add(-time.Hour)
	miner := &evidenceMiner{snapshots: []sdk.RecoveryEvidenceSummary{summary("south", southAt), summary("between", betweenAt), summary("north", northAt)}, document: "{ \"a\":\t1 }"}
	execution := command.NewExecutionService(&command.Config{}, dbs.DB, nil, nil, miner, nil, nil, nil)
	handler := containers.NewHandler(nil).WithCommands(command.NewService(&command.Config{}, dbs.DB, execution, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil))
	list := func(ctx context.Context) (*pb.ListBoardRecoveryEvidenceResponse, error) {
		response, err := handler.ListBoardRecoveryEvidence(ctx, connect.NewRequest(&pb.ListBoardRecoveryEvidenceRequest{DeviceIdentifier: identifier, HashboardId: board}))
		if err != nil {
			return nil, err
		}
		return response.Msg, nil
	}
	get := func(ctx context.Context, id string) (*pb.GetBoardRecoveryEvidenceResponse, error) {
		response, err := handler.GetBoardRecoveryEvidence(ctx, connect.NewRequest(&pb.GetBoardRecoveryEvidenceRequest{DeviceIdentifier: identifier, HashboardId: board, EvidenceId: id}))
		if err != nil {
			return nil, err
		}
		return response.Msg, nil
	}
	logs := []string{authz.PermSiteRead, authz.PermFleetRead, authz.PermMinerRead, authz.PermMinerDownloadLogs}

	for i, missing := range logs {
		ctx := handlerstest.CtxWithAssignments(t, orgID, handlerstest.SiteAssignment(north.ID, append(append([]string{}, logs[:i]...), logs[i+1:]...)...))
		_, err := list(ctx)
		requireDenied(t, err, "list without "+missing)
		_, err = get(ctx, "north")
		requireDenied(t, err, "get without "+missing)
	}
	require.Zero(t, miner.reads, "a denied caller never reaches the controller")

	fromSouth, fromBetween, fromNorth := wire("south", southAt, atSouth), wire("between", betweenAt, 0), wire("north", northAt, atNorth)
	all := []*pb.BoardRecoveryEvidence{fromSouth, fromBetween, fromNorth}
	for name, tc := range map[string]struct {
		assignments []authz.Assignment
		readable    []*pb.BoardRecoveryEvidence
		unknownSite int32
	}{
		"earlier site": {[]authz.Assignment{handlerstest.SiteAssignment(north.ID, logs...)}, []*pb.BoardRecoveryEvidence{fromNorth}, 1},
		"current site": {[]authz.Assignment{handlerstest.SiteAssignment(south.ID, logs...)}, []*pb.BoardRecoveryEvidence{fromSouth}, 1},
		"organization": {[]authz.Assignment{handlerstest.OrgAssignment(logs...)}, all, 0},
		// A smaller role at one site replaces the organization's role there.
		"organization, except the current site":           {[]authz.Assignment{handlerstest.OrgAssignment(logs...), handlerstest.SiteAssignment(south.ID, authz.PermSiteRead)}, []*pb.BoardRecoveryEvidence{fromNorth}, 1},
		"organization, but logs only at the earlier site": {[]authz.Assignment{handlerstest.OrgAssignment(authz.PermSiteRead, authz.PermFleetRead, authz.PermMinerRead), handlerstest.SiteAssignment(north.ID, logs...)}, []*pb.BoardRecoveryEvidence{fromNorth}, 1},
		// Fleet never saw the container at this site, but it can have been there.
		"organization, except a site without a record": {[]authz.Assignment{handlerstest.OrgAssignment(logs...), handlerstest.SiteAssignment(west.ID, authz.PermSiteRead)}, []*pb.BoardRecoveryEvidence{fromSouth, fromNorth}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := handlerstest.CtxWithAssignments(t, orgID, tc.assignments...)
			response, err := list(ctx)
			require.NoError(t, err)
			require.WithinDuration(t, time.Now(), response.ReadAt.AsTime(), time.Minute)
			response.ReadAt = nil
			want := &pb.ListBoardRecoveryEvidenceResponse{Snapshots: tc.readable, LimitReached: true, UnknownSiteCount: tc.unknownSite}
			require.True(t, proto.Equal(want, response), "got %v", response)

			for _, snapshot := range all {
				got, err := get(ctx, snapshot.EvidenceId)
				if !slices.Contains(tc.readable, snapshot) {
					requireDenied(t, err, "get "+snapshot.EvidenceId)
					continue
				}
				require.NoError(t, err)
				require.True(t, proto.Equal(&pb.GetBoardRecoveryEvidenceResponse{Snapshot: snapshot, EvidenceJson: miner.document}, got), "got %v", got)
			}
			_, err = get(ctx, "missing")
			require.True(t, fleeterror.IsNotFoundError(err), "got %v", err)
		})
	}
}

func TestRecoveryEvidenceNeedsTheCommandService(t *testing.T) {
	handler := containers.NewHandler(nil)
	_, err := handler.ListBoardRecoveryEvidence(t.Context(), connect.NewRequest(&pb.ListBoardRecoveryEvidenceRequest{}))
	require.True(t, fleeterror.IsUnimplementedError(err))
	_, err = handler.GetBoardRecoveryEvidence(t.Context(), connect.NewRequest(&pb.GetBoardRecoveryEvidenceRequest{}))
	require.True(t, fleeterror.IsUnimplementedError(err))
}
