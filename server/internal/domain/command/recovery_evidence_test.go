package command

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/authn"
	"connectrpc.com/connect"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/control"
	"github.com/block/proto-fleet/server/internal/domain/session"
	"github.com/block/proto-fleet/server/internal/domain/sites"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	modelsV2 "github.com/block/proto-fleet/server/internal/domain/telemetry/models/v2"
	"github.com/block/proto-fleet/server/internal/infrastructure/timescaledb"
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
		// The poll that read the board also found the container at this site. The
		// move above is in the past here, so do not compare it with the poll.
		_, err := f.conn.ExecContext(t.Context(), `UPDATE container_inventory SET observed_at=$2 WHERE device_id=$1`, f.deviceID, seen)
		require.NoError(t, err)
		_, err = f.conn.ExecContext(t.Context(), `UPDATE container_site_change SET site_known_from=$2 WHERE device_id=$1`, f.deviceID, seen)
		require.NoError(t, err)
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

// canReadAt grants access at the given sites only.
func canReadAt(sites ...int64) RecoveryEvidenceAuthorization {
	return RecoveryEvidenceAuthorization{
		AtSite: func(_ context.Context, site *int64) error {
			if site == nil {
				return errors.New("no site is every site, not one of them")
			}
			if slices.Contains(sites, *site) {
				return nil
			}
			return fleeterror.NewForbiddenErrorf("denied at site %d", *site)
		},
		AtEverySite: func(context.Context) error { return fleeterror.NewForbiddenError("denied at site 0") },
	}
}

func canReadEverywhere() RecoveryEvidenceAuthorization {
	return RecoveryEvidenceAuthorization{
		AtSite:      func(context.Context, *int64) error { return nil },
		AtEverySite: func(context.Context) error { return nil },
	}
}

// Access follows the site where the container was, and Fleet knows that only
// while its polls saw the container there. Any board can show it.
func TestRecoveryEvidenceFollowsTheSiteAtCaptureTime(t *testing.T) {
	f := setupRecoveryEvidenceTest(t)
	at := func(days float64) time.Time { return f.now.Add(-time.Duration(days * float64(day))) }
	// The polls saw the container at site A from day 20 to day 10, at site B from
	// day 8 to day 4, and without a site since day 2. All of them read this board.
	neighbor := f.board(t, "02:c1:00:00:00:09")
	f.record(t, neighbor, f.module, 1, f.siteA, at(20), at(10), at(8))
	f.record(t, neighbor, f.module, 1, f.siteB, at(8), at(4), at(2))
	f.record(t, neighbor, f.module, 1, 0, at(2), at(1), time.Time{})
	f.record(t, f.board(t, "02:c1:00:00:00:05"), f.module, 3, f.siteA, at(20), at(16), at(14)) // Came with it, and left earlier.
	// They read the requested board only for a part of that time, and never at
	// site B. It failed on day 15 and was out for repair from day 14 to day 12.
	board := f.board(t, evidenceTestMAC)
	first := f.record(t, board, f.module, 2, f.siteA, at(18), at(15), at(14))
	second := f.record(t, board, f.module, 2, f.siteA, at(12), at(10), at(8))
	third := f.record(t, board, f.module, 2, 0, at(2), at(1), time.Time{})
	const unknown = -1
	snapshots := []struct {
		days               float64
		site, installation int64
	}{
		{0, unknown, third}, // The container has no site.
		{2, unknown, third},
		{3, unknown, 0},
		{4, f.siteB, 0},
		{6, f.siteB, 0},
		{8, f.siteB, 0},
		{9, unknown, 0},
		{10, f.siteA, second},
		{13, f.siteA, 0},
		{14.5, f.siteA, first}, // It had failed, but was still installed.
		{17, f.siteA, first},
		{19, f.siteA, 0},
		{20, f.siteA, 0},
		{25, unknown, 0}, // Fleet did not know the container yet.
	}
	times := make([]time.Time, 0, len(snapshots))
	for _, s := range snapshots {
		times = append(times, at(s.days))
	}

	for name, tc := range map[string]struct {
		sites      []int64
		everywhere bool
	}{
		"site A":     {sites: []int64{f.siteA}},
		"both sites": {sites: []int64{f.siteA, f.siteB}},
		"everywhere": {sites: []int64{f.siteA, f.siteB}, everywhere: true},
	} {
		t.Run(name, func(t *testing.T) {
			authorize := canReadAt(tc.sites...)
			if tc.everywhere {
				authorize = canReadEverywhere()
			}
			want := BoardRecoveryEvidenceList{}
			f.captured(evidenceTestMAC, times...)
			for i, s := range snapshots {
				if slices.Contains(tc.sites, s.site) || (s.site == unknown && tc.everywhere) {
					want.Snapshots = append(want.Snapshots, BoardRecoveryEvidence{InstallationID: s.installation, Summary: f.reader.result.Evidence.Snapshots[i]})
				} else if s.site == unknown {
					want.UnknownSite++
				}
			}
			list, err := f.svc.ListBoardRecoveryEvidence(f.ctx(t), f.identifier, board, authorize)
			require.NoError(t, err)
			require.Equal(t, want, list)
			require.Equal(t, sdk.ControllerRecordsRequest{Kind: sdk.ControllerRecordsKindEvidenceList, Evidence: &sdk.RecoveryEvidenceQuery{MACAddress: evidenceTestMAC}}, f.reader.request)

			for i, s := range snapshots {
				f.snapshot(times[i], "{}")
				snapshot, document, err := f.svc.GetBoardRecoveryEvidence(f.ctx(t), f.identifier, board, "snapshot-1", authorize)
				if slices.Contains(tc.sites, s.site) || (s.site == unknown && tc.everywhere) {
					require.NoError(t, err, "day %v", s.days)
					require.Equal(t, s.installation, snapshot.InstallationID, "day %v", s.days)
					require.Equal(t, "{}", string(document))
					continue
				}
				require.True(t, fleeterror.IsForbiddenError(err), "day %v: got %v", s.days, err)
				require.Equal(t, s.site == unknown, strings.Contains(err.Error(), "at every site"), "day %v: got %v", s.days, err)
				require.Nil(t, document)
			}
		})
	}

	calls := f.reader.calls
	_, err := f.svc.ListBoardRecoveryEvidence(f.ctx(t), f.identifier, board, canReadAt(f.siteB))
	require.True(t, fleeterror.IsForbiddenError(err), "Fleet has no record of this board at site B: got %v", err)
	require.Equal(t, calls, f.reader.calls)

	f.captured(evidenceTestMAC)
	list, err := f.svc.ListBoardRecoveryEvidence(f.ctx(t), f.identifier, board, canReadAt(f.siteA))
	require.NoError(t, err)
	require.Equal(t, BoardRecoveryEvidenceList{}, list, "an empty list is a successful read")
	f.reader.result.Evidence.LimitReached = true
	list, err = f.svc.ListBoardRecoveryEvidence(f.ctx(t), f.identifier, board, canReadAt(f.siteA))
	require.NoError(t, err)
	require.True(t, list.LimitReached)
}

// The container is at site B now, but no poll has seen it there. A snapshot from
// after the last poll can be from either site.
func TestRecoveryEvidenceAfterAMoveThatNoPollHasSeen(t *testing.T) {
	f := setupRecoveryEvidenceTest(t)
	board := f.board(t, evidenceTestMAC)
	installation := f.install(t, board, f.module, f.siteA, f.now.Add(-20*day), time.Time{})
	f.move(t, f.siteB)
	f.captured(evidenceTestMAC, f.now.Add(time.Microsecond), f.now)
	atLastPoll := BoardRecoveryEvidence{InstallationID: installation, Summary: f.reader.result.Evidence.Snapshots[1]}

	// A move from before migration 1131 has no record. The result is the same.
	for _, recorded := range []bool{true, false} {
		if !recorded {
			_, err := f.conn.ExecContext(t.Context(), `DELETE FROM container_site_change WHERE device_id=$1`, f.deviceID)
			require.NoError(t, err)
		}
		list, err := f.svc.ListBoardRecoveryEvidence(f.ctx(t), f.identifier, board, canReadAt(f.siteA, f.siteB))
		require.NoError(t, err)
		require.Equal(t, BoardRecoveryEvidenceList{Snapshots: []BoardRecoveryEvidence{atLastPoll}, UnknownSite: 1}, list, "recorded: %v", recorded)
		list, err = f.svc.ListBoardRecoveryEvidence(f.ctx(t), f.identifier, board, canReadEverywhere())
		require.NoError(t, err)
		require.Equal(t, BoardRecoveryEvidenceList{Snapshots: []BoardRecoveryEvidence{{Summary: f.reader.result.Evidence.Snapshots[0]}, atLastPoll}}, list, "recorded: %v", recorded)
	}
}

// The container left site A and came back. Its earlier time at that site does not
// show where it was in between.
func TestRecoveryEvidenceAfterAReturnToAnEarlierSite(t *testing.T) {
	f := setupRecoveryEvidenceTest(t)
	at := func(days int) time.Time { return f.now.Add(-time.Duration(days) * day) }
	board := f.board(t, evidenceTestMAC)
	first := f.record(t, board, f.module, 1, f.siteA, at(20), at(10), at(8))
	f.record(t, board, f.module, 1, f.siteB, at(8), at(4), at(2))
	last := f.install(t, board, f.module, f.siteA, at(2), time.Time{})
	f.record(t, f.board(t, "02:c1:00:00:00:06"), f.module, 2, f.siteA, at(2), at(1), at(1)) // Came with it, and left.
	// Fleet can reject the evidence of a replacement module. The old module then
	// retires, but its installation stays open.
	var retired int64
	require.NoError(t, f.conn.QueryRowContext(t.Context(), `INSERT INTO container_module(tank_id,position,first_seen_at,last_seen_at,retired_at) SELECT tank_id,2,now(),now(),now() FROM container_module WHERE id=$1 RETURNING id`, f.module).Scan(&retired))
	f.record(t, f.board(t, "02:c1:00:00:00:05"), retired, 1, f.siteA, at(20), at(10), time.Time{})
	afterTheLastPoll := f.now.Add(time.Microsecond)
	f.captured(evidenceTestMAC, afterTheLastPoll, at(3), at(6), at(9), at(15))
	snapshots := f.reader.result.Evidence.Snapshots

	list, err := f.svc.ListBoardRecoveryEvidence(f.ctx(t), f.identifier, board, canReadAt(f.siteA))
	require.NoError(t, err)
	require.Equal(t, BoardRecoveryEvidenceList{
		Snapshots:   []BoardRecoveryEvidence{{InstallationID: last, Summary: snapshots[0]}, {InstallationID: first, Summary: snapshots[4]}},
		UnknownSite: 2, // Days 3 and 9. Day 6 was at site B.
	}, list)
}

// evidenceMoves is a container without fixture hardware. The sites service moves
// it, and the inventory store accepts its polls, as in production.
type evidenceMoves struct {
	*recoveryEvidenceTest
	store *timescaledb.TimescaleTelemetryStore
	sites *sites.Service
}

func setupEvidenceMoves(t *testing.T) *evidenceMoves {
	t.Helper()
	base, reader := setupControllerRecordsTest(t)
	store, err := timescaledb.NewTelemetryStore(base.conn, timescaledb.DefaultConfig())
	require.NoError(t, err)
	service := sites.NewService(sqlstores.NewSQLSiteStore(base.conn), sqlstores.NewSQLBuildingStore(base.conn), sqlstores.NewSQLCollectionStore(base.conn), nil, nil, sqlstores.NewSQLTransactor(base.conn), nil)
	return &evidenceMoves{recoveryEvidenceTest: &recoveryEvidenceTest{containerMiningSiteTest: base, reader: reader}, store: store, sites: service}
}

func (f *evidenceMoves) assign(ctx context.Context, site *int64) error {
	_, err := f.sites.AssignContainersToSite(ctx, f.orgID, site, []string{f.identifier}, func(context.Context, *int64) error { return nil })
	return err
}

func (f *evidenceMoves) poll(t *testing.T, container string, at time.Time, modules ...sdk.ContainerModule) {
	t.Helper()
	for i := range modules {
		modules[i].Position = int32(i + 1) //nolint:gosec // A test has at most two modules.
		for j := range modules[i].Hashboards {
			modules[i].Hashboards[j].ObservedAt = at
		}
	}
	require.NoError(t, f.store.StoreDeviceMetrics(t.Context(), modelsV2.DeviceMetrics{DeviceIdentifier: container, Timestamp: at, Health: modelsV2.HealthHealthyActive,
		Container: &sdk.ContainerSnapshot{ObservedAt: at, TopologyComplete: true, Tanks: []sdk.ContainerTank{{Position: 1, Modules: modules}}}}))
}

func evidenceModule(id, mac, serial string) sdk.ContainerModule {
	return sdk.ContainerModule{ReportedID: id, Hashboards: []sdk.ContainerHashboard{{Position: 1, Occupancy: "occupied", MACAddress: mac, Serial: serial}}}
}

// between returns a time that is clearly after the step before it and before the
// step after it. The database stamps a site change with its own clock.
func between() time.Time {
	const clockGap = 100 * time.Millisecond
	time.Sleep(clockGap)
	at := time.Now().UTC().Truncate(time.Microsecond)
	time.Sleep(clockGap)
	return at
}

// requireKnownAtSiteA reads one snapshot for each time. A caller with access at
// site A gets only the known ones. A caller with access everywhere gets all.
func (f *evidenceMoves) requireKnownAtSiteA(t *testing.T, known, unknown []time.Time) {
	t.Helper()
	var board int64
	require.NoError(t, f.conn.QueryRowContext(t.Context(), `SELECT hashboard_id FROM hashboard_identity WHERE org_id=$1 AND kind='mac' AND value=$2`, f.orgID, evidenceTestMAC).Scan(&board))
	f.captured(evidenceTestMAC, slices.Concat(known, unknown)...)
	snapshots := f.reader.result.Evidence.Snapshots
	list, err := f.svc.ListBoardRecoveryEvidence(f.ctx(t), f.identifier, board, canReadAt(f.siteA))
	require.NoError(t, err)
	require.Equal(t, len(unknown), list.UnknownSite)
	require.Len(t, list.Snapshots, len(known))
	for i, snapshot := range list.Snapshots {
		require.Equal(t, snapshots[i], snapshot.Summary)
		require.NotZero(t, snapshot.InstallationID)
	}
	all, err := f.svc.ListBoardRecoveryEvidence(f.ctx(t), f.identifier, board, canReadEverywhere())
	require.NoError(t, err)
	require.Zero(t, all.UnknownSite)
	require.Len(t, all.Snapshots, len(snapshots))

	for _, at := range unknown {
		f.snapshot(at, "{}")
		_, _, err = f.svc.GetBoardRecoveryEvidence(f.ctx(t), f.identifier, board, "snapshot-1", canReadAt(f.siteA))
		require.True(t, fleeterror.IsForbiddenError(err), "got %v", err)
		require.ErrorContains(t, err, "at every site")
		_, document, err := f.svc.GetBoardRecoveryEvidence(f.ctx(t), f.identifier, board, "snapshot-1", canReadEverywhere())
		require.NoError(t, err)
		require.Equal(t, "{}", string(document))
	}
}

// The container leaves site A and returns, and no poll finds it in between. Its
// installation stays open, so only the recorded site changes show the stay.
func TestRecoveryEvidenceFromAStayThatNoPollFound(t *testing.T) {
	f := setupEvidenceMoves(t)
	const other = "other-controller"
	f.addContainer(t, other)
	var known, unknown []time.Time
	poll := func() {
		t.Helper()
		at := between()
		f.poll(t, f.identifier, at, evidenceModule("module", evidenceTestMAC, ""))
		known = append(known, at)
	}
	// Fleet does not know the site from the last poll before the container leaves
	// until the first one after it returns.
	stay := func(site *int64, during func()) {
		t.Helper()
		unknown = append(unknown, between())
		require.NoError(t, f.assign(t.Context(), site))
		unknown = append(unknown, between())
		during()
		require.NoError(t, f.assign(t.Context(), &f.siteA))
		unknown = append(unknown, between())
	}

	require.NoError(t, f.assign(t.Context(), &f.siteA))
	poll()
	stay(&f.siteB, func() {})
	poll()
	stay(nil, func() {})
	poll()
	stay(&f.siteB, func() {
		_, err := f.sites.DeleteSite(t.Context(), f.orgID, f.siteB)
		require.NoError(t, err)
		unknown = append(unknown, between())
	})
	poll()
	stay(nil, func() {}) // No poll has found the container since.
	f.poll(t, other, between(), evidenceModule("other-module", "02:c1:00:00:00:02", ""))
	unknown = append(unknown, between())
	f.requireKnownAtSiteA(t, known, unknown)

	var installations int
	require.NoError(t, f.conn.QueryRowContext(t.Context(), `SELECT count(*) FROM hashboard_installation WHERE device_id=$1`, f.deviceID).Scan(&installations))
	require.Equal(t, 1, installations, "the installation alone does not show the stays")
}

// Polls find the container at site B, but they cannot read the board that was in
// it at site A. They do not show that the board's time at site A continued.
func TestRecoveryEvidenceFromAStayWithoutBoardEvidence(t *testing.T) {
	unreadable := func() sdk.ContainerModule { return evidenceModule("", "", "") }
	conflicting := func() sdk.ContainerModule { return evidenceModule("replacement", evidenceTestMAC, "serial-b") }
	for name, polls := range map[string][2][]sdk.ContainerModule{
		"no readable board":                       {{unreadable()}, {unreadable()}},
		"replacement with a conflicting identity": {{conflicting()}, {conflicting()}},
		"another module is readable at first": {
			{conflicting(), evidenceModule("second", "02:c1:00:00:00:02", "")},
			{conflicting(), {ReportedID: "second"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := setupEvidenceMoves(t)
			require.NoError(t, f.assign(t.Context(), &f.siteA))
			before := between()
			f.poll(t, f.identifier, before, evidenceModule("module", evidenceTestMAC, "serial-a"))
			require.NoError(t, f.assign(t.Context(), &f.siteB))
			f.poll(t, f.identifier, between(), polls[0]...)
			away := between()
			f.poll(t, f.identifier, between(), polls[1]...)
			require.NoError(t, f.assign(t.Context(), &f.siteA))
			after := between()
			f.poll(t, f.identifier, after, evidenceModule("module", evidenceTestMAC, "serial-a"))
			f.requireKnownAtSiteA(t, []time.Time{before, after}, []time.Time{away})
		})
	}
}

// Fleet collects a poll at site B and stores it after the container returned to
// site A. The poll does not show that the container was at site A.
func TestRecoveryEvidenceAfterAPollFromBeforeTheReturn(t *testing.T) {
	for name, waits := range map[string]bool{"the return is immediate": false, "the return waits for a lock": true} {
		t.Run(name, func(t *testing.T) {
			f := setupEvidenceMoves(t)
			require.NoError(t, f.assign(t.Context(), &f.siteA))
			before := between()
			f.poll(t, f.identifier, before, evidenceModule("module", evidenceTestMAC, ""))
			require.NoError(t, f.assign(t.Context(), &f.siteB))

			lock, err := f.conn.BeginTx(t.Context(), nil)
			require.NoError(t, err)
			defer func() { _ = lock.Rollback() }()
			returned := make(chan error, 1)
			if waits {
				_, err = lock.ExecContext(t.Context(), `SELECT 1 FROM site WHERE id=$1 FOR UPDATE`, f.siteA)
				require.NoError(t, err)
				go func() { returned <- f.assign(t.Context(), &f.siteA) }()
			}
			late := between()
			away := between()
			require.Empty(t, returned, "the return must still wait")
			require.NoError(t, lock.Rollback())
			if !waits {
				returned <- f.assign(t.Context(), &f.siteA)
			}
			require.NoError(t, <-returned)
			f.poll(t, f.identifier, late, evidenceModule("module", evidenceTestMAC, ""))
			f.requireKnownAtSiteA(t, []time.Time{before}, []time.Time{away, between()})

			after := between()
			f.poll(t, f.identifier, after, evidenceModule("module", evidenceTestMAC, ""))
			f.requireKnownAtSiteA(t, []time.Time{before, after}, []time.Time{away})
		})
	}
}

// Fleet can keep an installation open after its module retires, and the clocks of
// two pollers can differ. Polls at two sites can then cover the same time.
func TestRecoveryEvidenceNeedsAccessAtEachSiteThatCoversATime(t *testing.T) {
	north, south := sql.NullInt64{Int64: 1, Valid: true}, sql.NullInt64{Int64: 2, Valid: true}
	start := time.Now()
	access := evidenceAccess{
		periods: []sqlc.ListContainerSitePeriodsRow{
			{SiteID: south, SeenFrom: start.Add(time.Minute), SeenUntil: start.Add(3 * time.Minute)},
			{SiteID: north, SeenFrom: start, SeenUntil: start.Add(2 * time.Minute)},
		},
		readable: map[sql.NullInt64]bool{north: true},
	}
	require.Equal(t, evidencePlace{siteKnown: true, readable: true}, access.placeAt(start))
	require.Equal(t, evidencePlace{siteKnown: true}, access.placeAt(start.Add(90*time.Second)))
	require.Equal(t, evidencePlace{siteKnown: true}, access.placeAt(start.Add(150*time.Second)))
}

// The history of a board or a module in another container does not show where
// this container was.
func TestRecoveryEvidenceDoesNotUseAnotherContainersInstallation(t *testing.T) {
	f := setupRecoveryEvidenceTest(t)
	const other = "other-controller"
	device := f.addContainer(t, other)
	board := f.board(t, evidenceTestMAC)
	module := seedEvidenceModule(t, f.conn, f.orgID, device)
	there := f.install(t, board, module, f.siteA, f.now.Add(-20*day), f.now.Add(-10*day))
	here := f.install(t, board, f.module, f.siteB, f.now.Add(-10*day), time.Time{})
	f.captured(evidenceTestMAC, f.now, f.now.Add(-15*day), f.now.Add(-25*day))

	requireOne := func(container string, snapshot int, installation int64) {
		t.Helper()
		list, err := f.svc.ListBoardRecoveryEvidence(f.ctx(t), container, board, canReadAt(f.siteA, f.siteB))
		require.NoError(t, err)
		require.Equal(t, BoardRecoveryEvidenceList{Snapshots: []BoardRecoveryEvidence{{InstallationID: installation, Summary: f.reader.result.Evidence.Snapshots[snapshot]}}, UnknownSite: 2}, list)
	}
	requireOne(f.identifier, 0, here)
	requireOne(other, 1, there)
	_, err := f.svc.ListBoardRecoveryEvidence(f.ctx(t), other, board, canReadAt(f.siteB))
	require.True(t, fleeterror.IsForbiddenError(err), "got %v", err)

	_, err = f.conn.ExecContext(t.Context(), `UPDATE container_module SET position=2,tank_id=(SELECT tank_id FROM container_module WHERE id=$2) WHERE id=$1`, module, f.module)
	require.NoError(t, err)
	requireOne(f.identifier, 0, here)
	requireOne(other, 1, there) // It keeps the history of a module that left.
	_, err = f.conn.ExecContext(t.Context(), `UPDATE container_module SET retired_at=now() WHERE id=$1`, f.module)
	require.NoError(t, err)
	requireOne(f.identifier, 0, here)
}

func TestRecoveryEvidenceIsRefusedBeforeTheControllerIsRead(t *testing.T) {
	f := setupRecoveryEvidenceTest(t)
	board := f.board(t, evidenceTestMAC)
	f.install(t, board, f.module, f.siteA, f.now.Add(-20*day), f.now.Add(-10*day))
	f.install(t, board, f.module, f.siteB, f.now.Add(-10*day), time.Time{})
	absent := f.board(t, "02:c1:00:00:00:02")
	renamed := f.board(t, "02:c1:00:00:00:03", "02:c1:00:00:00:04")
	f.install(t, renamed, f.module, f.siteA, f.now.Add(-30*day), f.now.Add(-25*day))
	unassigned := f.board(t, "02:c1:00:00:00:05")
	f.install(t, unassigned, f.module, 0, f.now.Add(-30*day), f.now.Add(-25*day))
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
		authorize RecoveryEvidenceAuthorization
		code      connect.Code
		message   string
	}{
		"no access at any recorded site": {f.ctx(t), f.identifier, board, "a", canReadAt(), connect.CodePermissionDenied, "controller log access"},
		"board only without a site":      {f.ctx(t), f.identifier, unassigned, "a", allow, connect.CodePermissionDenied, "at the site where"},
		"no authorization":               {f.ctx(t), f.identifier, board, "a", RecoveryEvidenceAuthorization{}, connect.CodePermissionDenied, "authorization required"},
		"incomplete authorization":       {f.ctx(t), f.identifier, board, "a", RecoveryEvidenceAuthorization{AtSite: allow.AtSite}, connect.CodePermissionDenied, "authorization required"},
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
	failsAtSite, failsEverywhere := canReadEverywhere(), canReadEverywhere()
	failsAtSite.AtSite = func(context.Context, *int64) error { return broken }
	failsEverywhere.AtEverySite = func(context.Context) error { return broken }
	for _, authorize := range []RecoveryEvidenceAuthorization{failsAtSite, failsEverywhere} {
		_, err := f.svc.ListBoardRecoveryEvidence(f.ctx(t), f.identifier, board, authorize)
		require.ErrorIs(t, err, broken, "a failed permission check is not a denial")
	}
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
	require.True(t, fleeterror.IsForbiddenError(read(f.siteA, f.siteB)))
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
