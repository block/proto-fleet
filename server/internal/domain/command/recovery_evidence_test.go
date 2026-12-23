package command

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"testing"
	"time"

	"connectrpc.com/authn"
	"connectrpc.com/connect"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/control"
	"github.com/block/proto-fleet/server/internal/domain/session"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
)

const (
	evidenceTestMAC = "02:c1:00:00:00:01"
	day             = 24 * time.Hour
)

// recoveryEvidenceTest is a container with one module, whose controller answers
// evidence reads with the snapshots that a test gives it.
type recoveryEvidenceTest struct {
	*containerMiningSiteTest
	reader *controllerRecordsMiner
	module int64
	now    time.Time
}

func setupRecoveryEvidenceTest(t *testing.T) *recoveryEvidenceTest {
	t.Helper()
	f, reader := setupControllerRecordsTest(t)
	return &recoveryEvidenceTest{containerMiningSiteTest: f, reader: reader, module: seedEvidenceModule(t, f.conn, f.orgID, f.deviceID), now: time.Now().UTC().Truncate(time.Microsecond)}
}

func seedEvidenceModule(t *testing.T, conn *sql.DB, orgID, deviceID int64) int64 {
	t.Helper()
	_, err := conn.ExecContext(t.Context(), `INSERT INTO container_inventory(device_id,observed_at,org_id) VALUES($1,now(),$2)`, deviceID, orgID)
	require.NoError(t, err)
	var tank, module int64
	require.NoError(t, conn.QueryRowContext(t.Context(), `INSERT INTO container_tank(device_id,position,first_seen_at,last_seen_at) VALUES($1,1,now(),now()) RETURNING id`, deviceID).Scan(&tank))
	require.NoError(t, conn.QueryRowContext(t.Context(), `INSERT INTO container_module(tank_id,position,reported_id,identity_confirmed,first_seen_at,last_seen_at,state) VALUES($1,1,'module',true,now(),now(),'active') RETURNING id`, tank).Scan(&module))
	return module
}

// addContainer pairs a second container and returns its device ID.
func (f *recoveryEvidenceTest) addContainer(t *testing.T, identifier string) int64 {
	t.Helper()
	discovered, err := f.q.UpsertDiscoveredDevice(t.Context(), sqlc.UpsertDiscoveredDeviceParams{OrgID: f.orgID, DeviceIdentifier: identifier, DriverName: "proto", DeviceClass: 2, IpAddress: "192.0.2.11", Port: "8080", UrlScheme: "http", IsActive: true})
	require.NoError(t, err)
	device, err := f.q.InsertDevice(t.Context(), sqlc.InsertDeviceParams{OrgID: f.orgID, DiscoveredDeviceID: discovered, DeviceIdentifier: identifier, MacAddress: "00:11:22:33:44:66"})
	require.NoError(t, err)
	_, err = f.q.UpsertDevicePairing(t.Context(), sqlc.UpsertDevicePairingParams{DeviceID: device, PairingStatus: sqlc.PairingStatusEnumPAIRED})
	require.NoError(t, err)
	return device
}

func (f *recoveryEvidenceTest) board(t *testing.T, macs ...string) int64 {
	t.Helper()
	var board int64
	require.NoError(t, f.conn.QueryRowContext(t.Context(), `INSERT INTO hashboard(org_id,first_seen_at,last_seen_at) VALUES($1,now(),now()) RETURNING id`, f.orgID).Scan(&board))
	for _, mac := range macs {
		_, err := f.conn.ExecContext(t.Context(), `INSERT INTO hashboard_identity(org_id,kind,value,hashboard_id) VALUES($1,'mac',$2,$3)`, f.orgID, mac, board)
		require.NoError(t, err)
	}
	return board
}

// install records an installation at a site, or at none for site 0, of a board
// that Fleet saw until its removal. A zero removal time leaves the board in
// place, at the container's current site.
func (f *recoveryEvidenceTest) install(t *testing.T, board, module, site int64, installed, removed time.Time) int64 {
	t.Helper()
	seen := removed
	if removed.IsZero() {
		f.move(t, site)
		seen = f.now
	}
	return f.record(t, board, module, 1, site, installed, seen, removed)
}

// record writes one installation as Fleet's polls leave it. seen is the last
// poll that read the board there. removed is the first poll after it left, or
// after the container changed sites.
func (f *recoveryEvidenceTest) record(t *testing.T, board, module int64, position int, site int64, installed, seen, removed time.Time) int64 {
	t.Helper()
	var id int64
	require.NoError(t, f.conn.QueryRowContext(t.Context(), `INSERT INTO hashboard_installation(hashboard_id,module_id,position,site_id,installed_at,last_seen_at,removed_at) VALUES($1,$2,$3,NULLIF($4::bigint,0),$5,$6,$7) RETURNING id`,
		board, module, position, site, installed, seen, sql.NullTime{Time: removed, Valid: !removed.IsZero()}).Scan(&id))
	return id
}

func (f *recoveryEvidenceTest) ctx(t *testing.T) context.Context {
	t.Helper()
	return authn.SetInfo(t.Context(), f.session)
}

func (f *recoveryEvidenceTest) captured(mac string, times ...time.Time) {
	evidence := &sdk.RecoveryEvidenceResult{Outcome: sdk.RecoveryEvidenceRead}
	for i, at := range times {
		evidence.Snapshots = append(evidence.Snapshots, sdk.RecoveryEvidenceSummary{EvidenceID: fmt.Sprintf("snapshot-%d", i), MACAddress: mac, CapturedAt: at})
	}
	f.reader.result = sdk.ControllerRecordsResult{Evidence: evidence}
}

func (f *recoveryEvidenceTest) snapshot(at time.Time, document string) {
	f.reader.result = sdk.ControllerRecordsResult{Evidence: &sdk.RecoveryEvidenceResult{Outcome: sdk.RecoveryEvidenceRead, Snapshot: &sdk.RecoveryEvidenceSnapshot{
		Summary: sdk.RecoveryEvidenceSummary{EvidenceID: "snapshot-1", MACAddress: evidenceTestMAC, CapturedAt: at}, Document: []byte(document),
	}}}
}

// canReadAt grants access at the given sites; 0 is no site.
func canReadAt(sites ...int64) ControllerRecordsAuthorization {
	return func(_ context.Context, site *int64) error {
		id := int64(0)
		if site != nil {
			id = *site
		}
		if slices.Contains(sites, id) {
			return nil
		}
		return fleeterror.NewForbiddenErrorf("denied at site %d", id)
	}
}

func TestRecoveryEvidenceMatchesTheInstallationAtCaptureTime(t *testing.T) {
	f := setupRecoveryEvidenceTest(t)
	board := f.board(t, evidenceTestMAC)
	at := func(days int) time.Time { return f.now.Add(-time.Duration(days) * day) }
	first := f.install(t, board, f.module, f.siteA, at(20), at(10))
	// The board was out of the container from day 10 to day 8.
	second := f.install(t, board, f.module, f.siteB, at(8), at(5))
	// The container has no site now. Access must follow the recorded sites.
	third := f.install(t, board, f.module, 0, at(5), time.Time{})
	f.captured(evidenceTestMAC, f.now, at(5), at(8), at(9), at(10), at(10).Add(-time.Microsecond), at(20), at(25))

	for name, tc := range map[string]struct {
		sites []int64
		want  map[string]int64
	}{
		"every site": {[]int64{f.siteA, f.siteB, 0}, map[string]int64{"snapshot-0": third, "snapshot-1": third, "snapshot-2": second, "snapshot-5": first, "snapshot-6": first, "snapshot-7": first}},
		// The board and the container have both left this site.
		"earlier site only": {[]int64{f.siteA}, map[string]int64{"snapshot-5": first, "snapshot-6": first, "snapshot-7": first}},
		"current site only": {[]int64{f.siteB}, map[string]int64{"snapshot-2": second}},
		"no site":           {[]int64{0}, map[string]int64{"snapshot-0": third, "snapshot-1": third}},
	} {
		t.Run(name, func(t *testing.T) {
			list, err := f.svc.ListBoardRecoveryEvidence(f.ctx(t), f.identifier, board, canReadAt(tc.sites...))
			require.NoError(t, err)
			require.Equal(t, sdk.ControllerRecordsRequest{Kind: sdk.ControllerRecordsKindEvidenceList, Evidence: &sdk.RecoveryEvidenceQuery{MACAddress: evidenceTestMAC}}, f.reader.request)
			got := map[string]int64{}
			for i, snapshot := range list.Snapshots {
				got[snapshot.Summary.EvidenceID] = snapshot.InstallationID
				require.True(t, i == 0 || !snapshot.Summary.CapturedAt.After(list.Snapshots[i-1].Summary.CapturedAt), "the controller's order is kept")
			}
			require.Equal(t, tc.want, got)
			require.Equal(t, 2, list.Unmatched, "day 9 and the removal time itself have no installation")
			require.False(t, list.LimitReached)
		})
	}

	f.captured(evidenceTestMAC)
	list, err := f.svc.ListBoardRecoveryEvidence(f.ctx(t), f.identifier, board, canReadAt(f.siteA))
	require.NoError(t, err)
	require.Equal(t, BoardRecoveryEvidenceList{}, list, "an empty list is a successful read")
	f.reader.result.Evidence.LimitReached = true
	list, err = f.svc.ListBoardRecoveryEvidence(f.ctx(t), f.identifier, board, canReadAt(f.siteA))
	require.NoError(t, err)
	require.True(t, list.LimitReached)
}

// A container can change sites between two polls. Fleet then ends its
// installations at the first poll after the change, so nobody can read a
// snapshot from the time in between: Fleet cannot tell which site it is from.
func TestRecoveryEvidenceIsWithheldWhenItsSiteIsUncertain(t *testing.T) {
	f := setupRecoveryEvidenceTest(t)
	at := func(days int) time.Time { return f.now.Add(-time.Duration(days) * day) }
	// The container went from site A to B between days 10 and 8, and back to A
	// between days 4 and 2. This board was readable at every poll.
	neighbor := f.board(t, "02:c1:00:00:00:09")
	f.record(t, neighbor, f.module, 1, f.siteA, at(20), at(10), at(8))
	f.record(t, neighbor, f.module, 1, f.siteB, at(8), at(4), at(2))
	f.record(t, neighbor, f.module, 1, f.siteA, at(2), at(1), time.Time{})
	f.move(t, f.siteA)
	everywhere := canReadAt(f.siteA, f.siteB)
	list := func(board int64, mac string, times ...time.Time) (map[string]int64, int) {
		t.Helper()
		f.captured(mac, times...)
		list, err := f.svc.ListBoardRecoveryEvidence(f.ctx(t), f.identifier, board, everywhere)
		require.NoError(t, err)
		got := map[string]int64{}
		for _, snapshot := range list.Snapshots {
			got[snapshot.Summary.EvidenceID] = snapshot.InstallationID
		}
		return got, list.Unmatched
	}

	board := f.board(t, evidenceTestMAC)
	first := f.record(t, board, f.module, 2, f.siteA, at(20), at(10), at(8))
	second := f.record(t, board, f.module, 2, f.siteB, at(8), at(4), at(2))
	third := f.record(t, board, f.module, 2, f.siteA, at(2), at(1), time.Time{})
	got, unmatched := list(board, evidenceTestMAC, f.now, at(2), at(3), at(4), at(8), at(9), at(10))
	require.Equal(t, map[string]int64{"snapshot-0": third, "snapshot-1": third, "snapshot-3": second, "snapshot-4": second, "snapshot-6": first}, got)
	require.Equal(t, 2, unmatched, "days 3 and 9 are between the last poll at one site and the first at the next")

	// The next poll has not ended the open installation yet.
	f.move(t, f.siteB)
	got, unmatched = list(board, evidenceTestMAC, f.now, at(1))
	require.Equal(t, map[string]int64{"snapshot-1": third}, got)
	require.Equal(t, 1, unmatched)
	f.snapshot(f.now, "{}")
	_, document, err := f.svc.GetBoardRecoveryEvidence(f.ctx(t), f.identifier, board, "snapshot-1", everywhere)
	require.True(t, fleeterror.IsFailedPreconditionError(err), "got %v", err)
	require.ErrorContains(t, err, "at which site")
	require.Nil(t, document)
	f.move(t, f.siteA)

	// The polls read other boards of the container while they could not read
	// these, so they still show where it was. Evidence of a failing board must
	// not disappear when its container ships later.
	unread := f.board(t, "02:c1:00:00:00:05")
	installation := f.record(t, unread, f.module, 3, f.siteA, at(20), at(15), at(8))
	got, unmatched = list(unread, "02:c1:00:00:00:05", at(9), at(12))
	require.Equal(t, map[string]int64{"snapshot-1": installation}, got)
	require.Equal(t, 1, unmatched)
	pulled := f.board(t, "02:c1:00:00:00:06")
	installation = f.record(t, pulled, f.module, 3, f.siteA, at(20), at(15), at(12))
	got, unmatched = list(pulled, "02:c1:00:00:00:06", at(11), at(13))
	require.Equal(t, map[string]int64{"snapshot-1": installation}, got)
	require.Equal(t, 1, unmatched, "the board had left on day 11")

	// This board left during the first move. The container's later return to
	// site A does not show that a snapshot from day 9 is from there.
	lost := f.board(t, "02:c1:00:00:00:07")
	f.record(t, lost, f.module, 3, f.siteA, at(20), at(10), at(8))
	requireLost := func() {
		t.Helper()
		got, unmatched = list(lost, "02:c1:00:00:00:07", at(9))
		require.Empty(t, got)
		require.Equal(t, 1, unmatched)
	}
	requireLost()

	// A module that came from another container at site A shows only where that
	// container was.
	module := seedEvidenceModule(t, f.conn, f.orgID, f.addContainer(t, "other-controller"))
	f.record(t, f.board(t, "02:c1:00:00:00:08"), module, 1, f.siteA, at(20), at(5), at(4))
	_, err = f.conn.ExecContext(t.Context(), `UPDATE container_module SET position=2,tank_id=(SELECT tank_id FROM container_module WHERE id=$2) WHERE id=$1`, module, f.module)
	require.NoError(t, err)
	requireLost()
}

// A board that came from another container has no first installation here, so
// this controller's earlier snapshots belong to no known site.
func TestRecoveryEvidenceDoesNotUseAnotherContainersInstallation(t *testing.T) {
	f := setupRecoveryEvidenceTest(t)
	const other = "other-controller"
	device := f.addContainer(t, other)
	board := f.board(t, evidenceTestMAC)
	there := f.install(t, board, seedEvidenceModule(t, f.conn, f.orgID, device), f.siteA, f.now.Add(-20*day), f.now.Add(-10*day))
	here := f.install(t, board, f.module, f.siteB, f.now.Add(-10*day), time.Time{})
	f.captured(evidenceTestMAC, f.now, f.now.Add(-15*day), f.now.Add(-25*day))

	list, err := f.svc.ListBoardRecoveryEvidence(f.ctx(t), f.identifier, board, canReadAt(f.siteA, f.siteB))
	require.NoError(t, err)
	require.Len(t, list.Snapshots, 1)
	require.Equal(t, here, list.Snapshots[0].InstallationID)
	require.Equal(t, 2, list.Unmatched)

	list, err = f.svc.ListBoardRecoveryEvidence(f.ctx(t), other, board, canReadAt(f.siteA, f.siteB))
	require.NoError(t, err)
	require.Len(t, list.Snapshots, 2)
	require.Equal(t, there, list.Snapshots[1].InstallationID, "the first installation also covers earlier snapshots")
	require.Equal(t, 1, list.Unmatched)

	calls := f.reader.calls
	_, err = f.svc.ListBoardRecoveryEvidence(f.ctx(t), other, board, canReadAt(f.siteB))
	require.True(t, fleeterror.IsForbiddenError(err), "got %v", err)
	require.Equal(t, calls, f.reader.calls)
}

func TestRecoveryEvidenceIsRefusedBeforeTheControllerIsRead(t *testing.T) {
	f := setupRecoveryEvidenceTest(t)
	board := f.board(t, evidenceTestMAC)
	f.install(t, board, f.module, f.siteA, f.now.Add(-20*day), f.now.Add(-10*day))
	f.install(t, board, f.module, f.siteB, f.now.Add(-10*day), time.Time{})
	absent := f.board(t, "02:c1:00:00:00:02")
	renamed := f.board(t, "02:c1:00:00:00:03", "02:c1:00:00:00:04")
	f.install(t, renamed, f.module, f.siteA, f.now.Add(-30*day), f.now.Add(-25*day))
	unnamed := f.board(t)
	f.install(t, unnamed, f.module, f.siteA, f.now.Add(-30*day), f.now.Add(-25*day))
	allow := canReadAt(f.siteA, f.siteB)
	broken := errors.New("permission lookup failed")
	foreign := authn.SetInfo(t.Context(), &session.Info{UserID: f.session.UserID, OrganizationID: f.orgID + 100})

	for name, tc := range map[string]struct {
		ctx       context.Context //nolint:containedctx // One caller per case.
		container string
		board     int64
		id        string
		authorize ControllerRecordsAuthorization
		code      connect.Code
		message   string
	}{
		"no access at any recorded site": {f.ctx(t), f.identifier, board, "a", canReadAt(), connect.CodePermissionDenied, "controller log access"},
		"no authorization":               {f.ctx(t), f.identifier, board, "a", nil, connect.CodePermissionDenied, "authorization required"},
		"another organization":           {foreign, f.identifier, board, "a", allow, connect.CodeNotFound, "container not found"},
		"unknown container":              {f.ctx(t), "missing", board, "a", allow, connect.CodeNotFound, "container not found"},
		"board never in the container":   {f.ctx(t), f.identifier, absent, "a", allow, connect.CodeNotFound, "hashboard not found"},
		"unknown board":                  {f.ctx(t), f.identifier, absent + 1000, "a", allow, connect.CodeNotFound, "hashboard not found"},
		"invalid board":                  {f.ctx(t), f.identifier, 0, "a", allow, connect.CodeInvalidArgument, "hashboard ID"},
		"invalid evidence ID":            {f.ctx(t), f.identifier, board, "a b", allow, connect.CodeInvalidArgument, "evidence ID"},
		"two MAC addresses":              {f.ctx(t), f.identifier, renamed, "a", allow, connect.CodeFailedPrecondition, "MAC address"},
		"no MAC address":                 {f.ctx(t), f.identifier, unnamed, "a", allow, connect.CodeFailedPrecondition, "MAC address"},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := f.svc.GetBoardRecoveryEvidence(tc.ctx, tc.container, tc.board, tc.id, tc.authorize)
			require.Equal(t, tc.code, fleeterror.CodeOf(err), "got %v", err)
			require.ErrorContains(t, err, tc.message)
			require.NotContains(t, err.Error(), "denied at site", "a denial does not name a recorded site")
		})
	}
	_, err := f.svc.ListBoardRecoveryEvidence(f.ctx(t), f.identifier, board, func(context.Context, *int64) error { return broken })
	require.ErrorIs(t, err, broken, "a failed permission check is not a denial")
	require.Zero(t, f.reader.calls)
}

func TestGetRecoveryEvidenceChecksTheRecordedSite(t *testing.T) {
	f := setupRecoveryEvidenceTest(t)
	board := f.board(t, evidenceTestMAC)
	removed := f.install(t, board, f.module, f.siteA, f.now.Add(-20*day), f.now.Add(-10*day))
	f.install(t, board, f.module, f.siteB, f.now.Add(-8*day), time.Time{})
	const document = "{ \"b\": 1,\n \"a\": \"\\u003c<\u2028\" }\n"

	f.snapshot(f.now.Add(-15*day), document)
	snapshot, got, err := f.svc.GetBoardRecoveryEvidence(f.ctx(t), f.identifier, board, "snapshot-1", canReadAt(f.siteA))
	require.NoError(t, err)
	require.Equal(t, sdk.ControllerRecordsRequest{Kind: sdk.ControllerRecordsKindEvidence, Evidence: &sdk.RecoveryEvidenceQuery{MACAddress: evidenceTestMAC, EvidenceID: "snapshot-1"}}, f.reader.request)
	require.Equal(t, removed, snapshot.InstallationID)
	require.Equal(t, f.reader.result.Evidence.Snapshot.Summary, snapshot.Summary)
	require.Equal(t, document, string(got))

	_, got, err = f.svc.GetBoardRecoveryEvidence(f.ctx(t), f.identifier, board, "snapshot-1", canReadAt(f.siteB))
	require.True(t, fleeterror.IsForbiddenError(err), "access to the current site does not cover the earlier one: %v", err)
	require.NotContains(t, err.Error(), "denied at site", "a denial does not name a recorded site")
	require.Nil(t, got)

	f.snapshot(f.now.Add(-9*day), document)
	_, got, err = f.svc.GetBoardRecoveryEvidence(f.ctx(t), f.identifier, board, "snapshot-1", canReadAt(f.siteA, f.siteB))
	require.True(t, fleeterror.IsFailedPreconditionError(err), "got %v", err)
	require.ErrorContains(t, err, "at which site")
	require.Nil(t, got)
}

// A write to the container, such as a firmware upload, can hold its binding for
// longer than a read can wait.
func TestRecoveryEvidenceReportsABusyContainer(t *testing.T) {
	f := setupRecoveryEvidenceTest(t)
	board := f.board(t, evidenceTestMAC)
	f.install(t, board, f.module, f.siteA, f.now.Add(-20*day), time.Time{})
	f.captured(evidenceTestMAC, f.now)
	write, err := f.conn.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer func() { _ = write.Rollback() }()
	_, err = write.ExecContext(t.Context(), `SELECT 1 FROM device WHERE id=$1 FOR NO KEY UPDATE`, f.deviceID)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(f.ctx(t), 500*time.Millisecond)
	defer cancel()
	_, err = f.svc.ListBoardRecoveryEvidence(ctx, f.identifier, board, canReadAt(f.siteA))
	require.Equal(t, connect.CodeUnavailable, fleeterror.CodeOf(err), "got %v", err)
	require.ErrorContains(t, err, "Another operation")
	require.Zero(t, f.reader.calls)

	require.NoError(t, write.Rollback())
	list, err := f.svc.ListBoardRecoveryEvidence(f.ctx(t), f.identifier, board, canReadAt(f.siteA))
	require.NoError(t, err)
	require.Len(t, list.Snapshots, 1)
}

func TestRecoveryEvidenceFailuresStayDistinct(t *testing.T) {
	f := setupRecoveryEvidenceTest(t)
	board := f.board(t, evidenceTestMAC)
	f.install(t, board, f.module, f.siteA, f.now.Add(-20*day), time.Time{})
	allow := canReadAt(f.siteA)
	outcome := func(o sdk.RecoveryEvidenceOutcome) *sdk.RecoveryEvidenceResult {
		return &sdk.RecoveryEvidenceResult{Outcome: o, Code: "Internal"}
	}
	for name, tc := range map[string]struct {
		evidence *sdk.RecoveryEvidenceResult
		err      error
		code     connect.Code
		message  string
	}{
		"missing snapshot":           {outcome(sdk.RecoveryEvidenceNotFound), nil, connect.CodeNotFound, "no recovery snapshot"},
		"controller did not answer":  {outcome(sdk.RecoveryEvidenceUnavailable), nil, connect.CodeUnavailable, "is online"},
		"offline behind a node":      {nil, fleeterror.NewInternalError("fleet node reported command failure: connect to miner"), connect.CodeUnavailable, "is online"},
		"offline at a direct route":  {nil, fleeterror.NewConnectionError(f.identifier, errors.New("connection refused")), connect.CodeUnavailable, "is online"},
		"node offline":               {nil, fleeterror.NewUnavailableErrorf("fleet node has no active control stream"), connect.CodeUnavailable, "is online"},
		"read ran out of time":       {nil, fmt.Errorf("await: %w", context.DeadlineExceeded), connect.CodeUnavailable, "is online"},
		"older Fleet Node":           {nil, fmt.Errorf("send: %w", control.ErrCommandProtocolUpgradeRequired), connect.CodeUnimplemented, "Upgrade this container's Fleet Node"},
		"older plugin":               {nil, fleeterror.NewUnimplementedError("recovery evidence unsupported"), connect.CodeUnimplemented, "Update the Proto plugin"},
		"older controller software":  {outcome(sdk.RecoveryEvidenceUnsupported), nil, connect.CodeUnimplemented, "Update the controller software"},
		"rejected credential":        {nil, fleeterror.NewUnauthenticatedError("miner authentication failed"), connect.CodeFailedPrecondition, "credential"},
		"busy node":                  {nil, fleeterror.NewResourceExhaustedErrorf("fleet node busy; retry shortly"), connect.CodeResourceExhausted, "retry shortly"},
		"document too large":         {outcome(sdk.RecoveryEvidenceTooLarge), nil, connect.CodeFailedPrecondition, "larger than Fleet can return"},
		"answer for another request": {outcome(sdk.RecoveryEvidenceInvalid), nil, connect.CodeInternal, "does not match the request"},
	} {
		t.Run(name, func(t *testing.T) {
			f.reader.result, f.reader.err = sdk.ControllerRecordsResult{Evidence: tc.evidence}, tc.err
			_, document, err := f.svc.GetBoardRecoveryEvidence(f.ctx(t), f.identifier, board, "snapshot-1", allow)
			require.Equal(t, tc.code, fleeterror.CodeOf(err), "got %v", err)
			require.ErrorContains(t, err, tc.message)
			require.Nil(t, document)
		})
	}

	// The caller leaves while the controller is still reading.
	ctx, cancel := context.WithCancel(f.ctx(t))
	defer cancel()
	calls := f.reader.calls
	f.reader.onRead = cancel
	f.reader.result, f.reader.err = sdk.ControllerRecordsResult{}, fleeterror.NewInternalError("fleet node reported command failure")
	_, err := f.svc.ListBoardRecoveryEvidence(ctx, f.identifier, board, allow)
	require.True(t, fleeterror.IsCanceledError(err), "got %v", err)
	require.Equal(t, calls+1, f.reader.calls)
}

// A faulty driver or node cannot relay another board's snapshot, and no failed
// or refused read writes snapshot content to the log.
func TestRecoveryEvidenceContentNeverReachesTheLog(t *testing.T) {
	f := setupRecoveryEvidenceTest(t)
	board := f.board(t, evidenceTestMAC)
	f.install(t, board, f.module, f.siteA, f.now.Add(-20*day), f.now.Add(-10*day))
	f.install(t, board, f.module, f.siteB, f.now.Add(-8*day), time.Time{})
	const secret = "operator@10.20.0.4"
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	read := func(sites ...int64) error {
		_, _, err := f.svc.GetBoardRecoveryEvidence(f.ctx(t), f.identifier, board, "snapshot-1", canReadAt(sites...))
		return err
	}

	f.snapshot(f.now, `{"logs":["`+secret+`"]}`)
	require.NoError(t, read(f.siteB))
	require.True(t, fleeterror.IsForbiddenError(read(f.siteA)))
	f.snapshot(f.now.Add(-9*day), `{"logs":["`+secret+`"]}`)
	require.True(t, fleeterror.IsFailedPreconditionError(read(f.siteA, f.siteB)))
	for name, change := range map[string]func(*sdk.RecoveryEvidenceSummary){
		"another board":       func(s *sdk.RecoveryEvidenceSummary) { s.MACAddress = "02:c1:00:00:00:02" },
		"another evidence ID": func(s *sdk.RecoveryEvidenceSummary) { s.EvidenceID = "snapshot-2" },
	} {
		f.snapshot(f.now, `{"logs":["`+secret+`"]}`)
		change(&f.reader.result.Evidence.Snapshot.Summary)
		err := read(f.siteB)
		require.Error(t, err, name)
		require.NotContains(t, err.Error(), secret)
	}
	require.Contains(t, logged.String(), "recovery evidence read failed")
	require.NotContains(t, logged.String(), secret)
}
