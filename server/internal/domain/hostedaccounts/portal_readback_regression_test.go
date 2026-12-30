package hostedaccounts_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	hostedpb "github.com/block/proto-fleet/server/generated/grpc/hosted/v1"
	poolpb "github.com/block/proto-fleet/server/generated/grpc/poolconfigurations/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/block/proto-fleet/server/internal/domain/miner/dto"
	"github.com/block/proto-fleet/server/internal/domain/poolapplications"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	poolhandler "github.com/block/proto-fleet/server/internal/handlers/poolconfigurations"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
)

type portalReadbackRegressionFixture struct {
	poolStepUpFixture
	controller int64
	boards     []sqlc.ListPoolSelectionBoardsRow
	device     *poolContainer
	service    *poolconfigurations.Service
	checker    *poolapplications.Checker
	repo       *poolconfigurations.Repository
}

func (f portalReadbackRegressionFixture) accountContext(t *testing.T) context.Context {
	t.Helper()
	ctx, err := hostedaccounts.WithRequestAccountID(f.sessionContext(t), f.account.AccountID)
	require.NoError(t, err)
	return ctx
}

func newPortalReadbackRegressionFixture(t *testing.T, mixedOwners bool) portalReadbackRegressionFixture {
	t.Helper()
	f := newPoolStepUpFixture(t)
	_, _, _, cipher, _ := poolFixture(t, f.fixture)
	ctx, err := hostedaccounts.WithRequestAccountID(f.sessionContext(t), f.account.AccountID)
	require.NoError(t, err)
	module, controller := f.miningModule(t)
	_, err = f.db.ExecContext(ctx, `UPDATE hashboard_installation SET metadata=jsonb_build_object('macAddress','board-' || id::text) WHERE module_id=$1`, module)
	require.NoError(t, err)
	boards, err := sqlc.New(f.db).ListPoolSelectionBoards(ctx, sqlc.ListPoolSelectionBoardsParams{OrgID: f.org, ModuleIds: []int64{module}})
	require.NoError(t, err)
	require.Len(t, boards, 3)
	if mixedOwners {
		other := f.client(t, "Other customer", f.user, hostedaccounts.AllCapabilities)
		require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(7, boards[0].HashboardID, 0)))
		require.NoError(t, f.allocate(t, f.host, f.root, other.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(7, boards[1].HashboardID, 0), selected(7, boards[2].HashboardID, 0)))
	} else {
		require.NoError(t, f.allocate(t, f.host, f.root, f.account.AccountID, hostedpb.AssetAssignmentIntent_ASSET_ASSIGNMENT_INTENT_ASSIGN, selected(6, module, 0)))
	}
	macs := []string{}
	for _, board := range boards {
		macs = append(macs, board.MacAddress)
	}
	device := &poolContainer{result: sdk.MiningGroupResult{Supported: true, Enabled: true, Groups: []sdk.MiningGroup{{MACs: macs, Pools: []sdk.MiningGroupPool{{URL: "stratum+tcp://pool.example", Username: "previous-owner", Enabled: true}}}}}}
	reviewer := poolapplications.NewReviewer(f.pools, poolCapabilities{sdk.CapabilityPoolConfig: true})
	repo := poolconfigurations.NewRepository(cipher)
	checker := poolapplications.NewChecker(f.db, reviewer, poolMinerGetter{device}, cipher, f.pools)
	service := poolconfigurations.NewService(f.db, repo, f.pools, reviewer).WithChecker(checker)
	return portalReadbackRegressionFixture{f, controller, boards, device, service, checker, repo}
}

func TestPortalReadbackDoesNotExposeMixedOwnerControllerPools(t *testing.T) {
	f := newPortalReadbackRegressionFixture(t, true)
	// Both ownership changes have settled. Global pools still belong to the host,
	// so neither tenant may read them through its individual board allocation.
	_, err := f.db.ExecContext(f.accountContext(t), `UPDATE pool_lifecycle_transition SET state='superseded' WHERE organization_id=$1`, f.org)
	require.NoError(t, err)
	f.device.result = sdk.MiningGroupResult{Supported: true}
	f.device.pools = []dto.MiningPool{{URL: "stratum+tcp://private-host.example", Username: "host-payout"}}
	require.NoError(t, f.checker.CheckControllerPools(t.Context(), f.controller))
	statuses, err := f.service.GetHashboardPoolStatus(f.accountContext(t), f.account.AccountID, []int64{f.boards[0].HashboardID})
	require.NoError(t, err)
	require.Len(t, statuses, 1)
	require.Empty(t, statuses[0].Reported, "a partial controller owner must not receive the global pool settings")
}

func TestPortalReadbackDoesNotExposePoolsDuringOwnershipTransition(t *testing.T) {
	f := newPortalReadbackRegressionFixture(t, false)
	for _, state := range []string{"pending", "uncertain", "failed"} {
		t.Run(state, func(t *testing.T) {
			_, err := f.db.ExecContext(f.accountContext(t), `UPDATE pool_lifecycle_transition SET state=$2 WHERE organization_id=$1`, f.org, state)
			require.NoError(t, err)
			require.NoError(t, f.checker.CheckControllerPools(t.Context(), f.controller))
			statuses, err := f.service.GetHashboardPoolStatus(f.accountContext(t), f.account.AccountID, []int64{f.boards[0].HashboardID})
			require.NoError(t, err)
			require.Empty(t, statuses[0].Reported, "current physical settings can still belong to the previous owner")
		})
	}
}

func TestExplicitPoolCheckDoesNotPublishDuringOwnershipTransition(t *testing.T) {
	for _, kind := range []string{poolconfigurations.TargetDevice, poolconfigurations.TargetInstallation} {
		t.Run(kind, func(t *testing.T) {
			f := newPortalReadbackRegressionFixture(t, false)
			ctx := f.accountContext(t)
			f.device.result = sdk.MiningGroupResult{Supported: true}
			f.device.pools = []dto.MiningPool{{URL: "stratum+tcp://pool.example", Username: "previous-owner"}}
			target := poolconfigurations.AssignmentTarget{Kind: kind, ID: f.controller, DeviceID: f.controller}
			if kind == poolconfigurations.TargetInstallation {
				target.ID = f.boards[0].InstallationID
			}
			checked, err := f.service.CheckConfiguration(ctx, f.account.AccountID, "", target)
			require.NoError(t, err)
			require.True(t, checked.ReadbackAvailable, "explicit checks must still inspect the hardware")
			require.Len(t, checked.Reported, 1)
			var cached int
			require.NoError(t, f.db.QueryRowContext(ctx, `SELECT count(*) FROM pool_hashboard_readback WHERE organization_id=$1`, f.org).Scan(&cached))
			require.Zero(t, cached, "unresolved ownership must block portal cache publication")
			statuses, err := f.service.GetHashboardPoolStatus(ctx, f.account.AccountID, []int64{f.boards[0].HashboardID})
			require.NoError(t, err)
			require.Len(t, statuses, 1)
			require.Empty(t, statuses[0].Reported)
		})
	}
}

func TestPortalReadbackDoesNotVerifyFailedCredentialUpdate(t *testing.T) {
	f := newPortalReadbackRegressionFixture(t, false)
	_, err := f.db.ExecContext(f.accountContext(t), `UPDATE pool_lifecycle_transition SET state='superseded' WHERE organization_id=$1`, f.org)
	require.NoError(t, err)
	password := "new-password"
	config, err := f.service.Create(f.accountContext(t), f.account.AccountID, poolconfigurations.RevisionOptions{Name: "Password change", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://pool.example", Username: "previous-owner", Password: &password}}})
	require.NoError(t, err)
	review, err := f.service.ReviewBoards(f.accountContext(t), f.account.AccountID, config.ID, config.Version, poolconfigurations.BoardSelection{HashboardIDs: []int64{f.boards[0].HashboardID}})
	require.NoError(t, err)
	saved, err := f.service.ConfirmReview(f.accountContext(t), f.account.AccountID, review.ID, poolconfigurations.Confirmation{Password: "actor-password"})
	require.NoError(t, err)
	target := poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetInstallation, ID: f.boards[0].InstallationID, DeviceID: f.controller}
	require.NoError(t, db.WithTransactionNoResult(f.accountContext(t), f.db, func(q sqlc.Querier) error {
		scope := poolconfigurations.Scope{OrganizationID: f.org, AccountID: f.account.ID}
		attempt, err := f.repo.ClaimTarget(f.accountContext(t), q, scope, saved.Operation.ID, target)
		if err != nil {
			return err
		}
		return f.repo.FinishTarget(f.accountContext(t), q, scope, saved.Operation.ID, target, attempt, "failed", "rejected")
	}))
	require.NoError(t, f.checker.CheckControllerPools(t.Context(), f.controller))
	statuses, err := f.service.GetHashboardPoolStatus(f.accountContext(t), f.account.AccountID, []int64{f.boards[0].HashboardID})
	require.NoError(t, err)
	require.NotEqual(t, "verified", statuses[0].State, "matching public settings do not prove that the new password was applied")
	_, err = f.service.ReviewRetry(f.accountContext(t), f.account.AccountID, saved.Operation.ID, []poolconfigurations.AssignmentTarget{target})
	require.NoError(t, err, "readback must not remove retry eligibility from the failed update")
	require.Zero(t, f.device.writes)
}

func TestPortalReadbackPanicCompletesObservationAdmission(t *testing.T) {
	f := newPortalReadbackRegressionFixture(t, false)
	f.device.observe = func(context.Context) (sdk.MiningGroupResult, error) { panic("private driver argument") }
	// The scheduler's outer recovery must not be the only cleanup. Check the
	// durable admission even when the current implementation lets a panic escape.
	func() {
		defer func() { _ = recover() }()
		err := f.checker.CheckControllerPools(t.Context(), f.controller)
		require.Error(t, err)
		require.NotContains(t, err.Error(), "private driver argument")
	}()
	var unfinished int
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM device_write_attempt WHERE device_id=$1 AND finished_at IS NULL`, f.controller).Scan(&unfinished))
	require.Zero(t, unfinished, "a recovered read-only panic must not block future ownership transfer")
}

func TestPoolReadResponsesFlagRedactedBackupURL(t *testing.T) {
	f := newPortalReadbackRegressionFixture(t, false)
	ctx := f.accountContext(t)
	handler := poolhandler.NewHandler(f.service)
	target := &poolpb.RetryTarget{Kind: poolconfigurations.TargetInstallation, TargetId: f.boards[0].InstallationID}
	const backup = "stratum+tcp://backup.example:3333"
	group := &f.device.result.Groups[0]
	group.Pools = append(group.Pools, sdk.MiningGroupPool{Priority: 1, Enabled: true, URL: backup, Username: "backup"})
	group.ID = "default"
	for _, tc := range []struct {
		suffix         string
		driverRedacted bool
	}{{}, {suffix: "/private"}, {suffix: "?token=secret"}, {driverRedacted: true}} {
		group.Pools[1].URL = backup + tc.suffix
		group.Pools[1].URLRedacted = tc.driverRedacted
		batch, err := handler.ReadDevicePools(ctx, connect.NewRequest(&poolpb.ReadDevicePoolsRequest{
			AccountId: f.account.AccountID, Targets: []*poolpb.RetryTarget{target},
		}))
		require.NoError(t, err)
		require.Len(t, batch.Msg.Readings, 1)
		manual, err := handler.CheckConfiguration(ctx, connect.NewRequest(&poolpb.CheckConfigurationRequest{
			AccountId: f.account.AccountID, Target: target,
		}))
		require.NoError(t, err)
		for _, result := range []*poolpb.CheckConfigurationResponse{batch.Msg.Readings[0].Reading, manual.Msg} {
			require.Len(t, result.Reported, 2)
			require.Equal(t, backup, result.Reported[1].Url)
			require.Equal(t, tc.driverRedacted || tc.suffix != "", result.ReportedUrlRedacted)
			require.False(t, result.UnsupportedPoolSettings)
		}
	}
	require.Zero(t, f.device.writes)
}

func TestPortalReadbackRedactsLegacyPoolURLCredentials(t *testing.T) {
	f := newPortalReadbackRegressionFixture(t, false)
	_, err := f.db.ExecContext(f.accountContext(t), `UPDATE pool_lifecycle_transition SET state='superseded' WHERE organization_id=$1`, f.org)
	require.NoError(t, err)
	f.device.result = sdk.MiningGroupResult{Supported: true}
	f.device.pools = []dto.MiningPool{{URL: "stratum+tcp://private-login:private-secret@pool.example:3333", Username: "public-payout"}}
	require.NoError(t, f.checker.CheckControllerPools(t.Context(), f.controller))
	statuses, err := f.service.GetHashboardPoolStatus(f.accountContext(t), f.account.AccountID, []int64{f.boards[0].HashboardID})
	require.NoError(t, err)
	require.Len(t, statuses, 1)
	require.Len(t, statuses[0].Reported, 1, "the sole owner can still see sanitized controller settings")
	require.NotContains(t, statuses[0].Reported[0].Url, "private-secret")
	require.NotContains(t, statuses[0].Reported[0].Url, "private-login")
	var stored string
	require.NoError(t, f.db.QueryRowContext(f.accountContext(t), `SELECT reported::text FROM pool_hashboard_readback WHERE installation_id=$1`, f.boards[0].InstallationID).Scan(&stored))
	require.NotContains(t, stored, "private-secret", "credentials must not enter the persisted readback cache")
}

// Hold the hardware response until the test has completed its concurrent change.
func (f portalReadbackRegressionFixture) holdReadback(t *testing.T) (func(), <-chan error) {
	t.Helper()
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	t.Cleanup(unblock)
	f.device.observe = func(ctx context.Context) (sdk.MiningGroupResult, error) {
		close(entered)
		select {
		case <-release:
			return f.device.result, nil
		case <-ctx.Done():
			return sdk.MiningGroupResult{}, ctx.Err()
		}
	}
	done := make(chan error, 1)
	go func() { done <- f.checker.CheckControllerPools(ctx, f.controller) }()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("readback stopped before reaching hardware: %v", err)
	case <-ctx.Done():
		t.Fatal("readback never reached hardware")
	}
	return unblock, done
}

func TestPortalReadbackDoesNotBlockKeyRevocation(t *testing.T) {
	f := newPortalReadbackRegressionFixture(t, false)
	_, issued, _ := f.keyContext(t, hostedaccounts.MachineCapabilities)
	release, done := f.holdReadback(t)
	revokeCtx, cancel := context.WithTimeout(f.sessionContext(t), 2*time.Second)
	defer cancel()
	err := f.keys.Revoke(revokeCtx, f.user, f.org, f.account.AccountID, issued.Key.KeyID)
	// Always release before checking the outcome so a regression cannot leave
	// the observation running while fixture cleanup removes its database.
	release()
	require.NoError(t, <-done)
	require.NoError(t, err, "a controller read must not retain the organization lock needed by key revocation")
}

func TestPortalReadbackDiscardsChangedBinding(t *testing.T) {
	f := newPortalReadbackRegressionFixture(t, false)
	_, err := f.db.ExecContext(f.accountContext(t), `UPDATE pool_lifecycle_transition SET state='superseded' WHERE organization_id=$1`, f.org)
	require.NoError(t, err)
	release, done := f.holdReadback(t)
	mutationCtx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	_, err = f.db.ExecContext(mutationCtx, `UPDATE hashboard SET worker_name='renamed-during-read' WHERE id=$1`, f.boards[0].HashboardID)
	release()
	checkErr := <-done
	require.NoError(t, err)
	require.Error(t, checkErr, "an observation made against old naming inputs must not be published")
	var cached int
	require.NoError(t, f.db.QueryRowContext(f.accountContext(t), `SELECT count(*) FROM pool_hashboard_readback WHERE organization_id=$1`, f.org).Scan(&cached))
	require.Zero(t, cached, "discard the controller observation as a unit when its binding changes")
}

func TestPortalReadbackPoolReadFailuresRequestBackoff(t *testing.T) {
	for _, mode := range []string{"legacy", "default"} {
		t.Run(mode, func(t *testing.T) {
			f := newPortalReadbackRegressionFixture(t, false)
			_, err := f.db.ExecContext(f.accountContext(t), `UPDATE pool_lifecycle_transition SET state='superseded' WHERE organization_id=$1`, f.org)
			require.NoError(t, err)
			if mode == "legacy" {
				f.device.result = sdk.MiningGroupResult{Supported: true}
				f.device.poolDevice.readError = errors.New("private pool read failure")
			} else {
				// The fixture rejects read_default while its mode observation succeeds.
				f.device.result.Groups[0].ID = "default"
				f.device.result.Groups[0].Pools = nil
			}
			err = f.checker.CheckControllerPools(t.Context(), f.controller)
			require.Error(t, err, "a successful mode probe must not hide a failed pool read from the scheduler")
			require.NotContains(t, err.Error(), "private pool read failure")
		})
	}
}

func TestPortalReadbackExpiredEvidenceDoesNotOverrideCompletedClear(t *testing.T) {
	f := newPortalReadbackRegressionFixture(t, false)
	_, err := f.db.ExecContext(f.accountContext(t), `UPDATE pool_lifecycle_transition SET state='superseded' WHERE organization_id=$1`, f.org)
	require.NoError(t, err)
	require.NoError(t, f.checker.CheckControllerPools(t.Context(), f.controller))
	_, err = f.db.ExecContext(f.accountContext(t), `UPDATE pool_hashboard_readback SET checked_at=now()-interval '10 minutes',observed_at=now()-interval '10 minutes' WHERE organization_id=$1`, f.org)
	require.NoError(t, err)
	_, err = f.db.ExecContext(f.accountContext(t), `UPDATE pool_lifecycle_transition SET state='completed',updated_at=clock_timestamp() WHERE organization_id=$1`, f.org)
	require.NoError(t, err)
	statuses, err := f.service.GetHashboardPoolStatus(f.accountContext(t), f.account.AccountID, []int64{f.boards[0].HashboardID})
	require.NoError(t, err)
	require.Equal(t, "cleared", statuses[0].State, "an expired observation must not override a newer completed clear")
	require.True(t, statuses[0].Stale)
}

func TestPortalReadbackUnreadyBoardDoesNotOverwriteControllerVerification(t *testing.T) {
	f := newPortalReadbackRegressionFixture(t, false)
	_, err := f.db.ExecContext(f.accountContext(t), `UPDATE pool_lifecycle_transition SET state='superseded' WHERE organization_id=$1`, f.org)
	require.NoError(t, err)
	_, err = f.db.ExecContext(f.accountContext(t), `UPDATE container_mining_group_state SET observed=jsonb_set(observed,'{enabled}','false'),observed_at=clock_timestamp() WHERE device_id=$1`, f.controller)
	require.NoError(t, err)
	f.device.result = sdk.MiningGroupResult{Supported: true}
	f.device.pools = []dto.MiningPool{{URL: "stratum+tcp://controller.example", Username: "controller-payout"}}
	config, err := f.service.Create(f.accountContext(t), f.account.AccountID, poolconfigurations.RevisionOptions{Name: "Whole controller", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://controller.example", Username: "controller-payout"}}})
	require.NoError(t, err)
	target := poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: f.controller, DeviceID: f.controller}
	review, err := f.service.ReviewAssignment(f.accountContext(t), f.account.AccountID, config.ID, config.Version, []poolconfigurations.AssignmentTarget{target})
	require.NoError(t, err)
	saved, err := f.service.ConfirmReview(f.accountContext(t), f.account.AccountID, review.ID, poolconfigurations.Confirmation{Password: "actor-password"})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(f.accountContext(t), f.db, func(q sqlc.Querier) error {
		scope := poolconfigurations.Scope{OrganizationID: f.org, AccountID: f.account.ID}
		attempt, err := f.repo.ClaimTarget(f.accountContext(t), q, scope, saved.Operation.ID, target)
		if err != nil {
			return err
		}
		return f.repo.FinishTarget(f.accountContext(t), q, scope, saved.Operation.ID, target, attempt, "applied_unverified", "readback_unavailable")
	}))
	// Selection order follows installation IDs. Make the final board unready so
	// a per-board canonical write would overwrite the successful controller read.
	last := f.boards[len(f.boards)-1]
	_, err = f.db.ExecContext(f.accountContext(t), `UPDATE hashboard_installation SET metadata=metadata-'macAddress' WHERE id=$1`, last.InstallationID)
	require.NoError(t, err)
	boards, err := sqlc.New(f.db).ListPoolSelectionBoards(f.accountContext(t), sqlc.ListPoolSelectionBoardsParams{OrgID: f.org, InstallationIds: []int64{f.boards[0].InstallationID, last.InstallationID}})
	require.NoError(t, err)
	require.True(t, boards[0].Ready)
	require.False(t, boards[len(boards)-1].Ready)
	require.NoError(t, f.checker.CheckControllerPools(t.Context(), f.controller))
	var canonicalState string
	require.NoError(t, f.db.QueryRowContext(f.accountContext(t), `SELECT state FROM pool_configuration_observation WHERE organization_id=$1 AND target_kind='device' AND target_id=$2`, f.org, f.controller).Scan(&canonicalState))
	require.Equal(t, "verified", canonicalState)
	statuses, err := f.service.GetHashboardPoolStatus(f.accountContext(t), f.account.AccountID, []int64{f.boards[0].HashboardID, last.HashboardID})
	require.NoError(t, err)
	require.Equal(t, "verified", statuses[0].State)
	require.False(t, statuses[0].Stale, "a later sibling cache write must not stale the ready board's evidence")
	require.NotEqual(t, "verified", statuses[1].State, "the unready board retains its separate unavailable evidence")

	// A manual controller check must not replace the unready board's evidence
	// with the controller's successful result.
	checked, err := f.service.CheckConfiguration(f.accountContext(t), f.account.AccountID, config.ID, target)
	require.NoError(t, err)
	require.Equal(t, "verified", checked.State)
	require.True(t, checked.ReadbackAvailable)
	require.NoError(t, f.db.QueryRowContext(f.accountContext(t), `SELECT state FROM pool_configuration_observation WHERE organization_id=$1 AND target_kind='device' AND target_id=$2`, f.org, f.controller).Scan(&canonicalState))
	require.Equal(t, "verified", canonicalState)
	statuses, err = f.service.GetHashboardPoolStatus(f.accountContext(t), f.account.AccountID, []int64{f.boards[0].HashboardID, last.HashboardID})
	require.NoError(t, err)
	require.Equal(t, "verified", statuses[0].State)
	require.False(t, statuses[0].Stale)
	require.True(t, statuses[0].CurrentAssignment)
	require.Equal(t, "applied_unverified", statuses[1].State)
	require.True(t, statuses[1].Stale)
	require.Empty(t, statuses[1].Reported)
}
func TestPortalReadbackDiscardsReadWhenNewerEvidenceWasPublished(t *testing.T) {
	f := newPortalReadbackRegressionFixture(t, false)
	_, err := f.db.ExecContext(f.accountContext(t), `UPDATE pool_lifecycle_transition SET state='superseded' WHERE organization_id=$1`, f.org)
	require.NoError(t, err)
	// Establish a cache row before the delayed check captures its snapshot.
	require.NoError(t, f.checker.CheckControllerPools(t.Context(), f.controller))
	release, done := f.holdReadback(t)
	// Another completed check can publish evidence while this read is waiting
	// for the controller. Assignment and physical binding inputs are unchanged.
	_, err = f.db.ExecContext(f.accountContext(t), `UPDATE pool_hashboard_readback
	 SET reported='[{"priority":0,"url":"stratum+tcp://newer.example","username":"newer-payout"}]'::jsonb,
	 state='device_configuration',result_code='',checked_at=clock_timestamp(),observed_at=clock_timestamp()
	 WHERE installation_id=$1`, f.boards[0].InstallationID)
	release()
	checkErr := <-done
	require.NoError(t, err)
	require.Error(t, checkErr, "a delayed read must not replace evidence published after its snapshot")
	var username string
	require.NoError(t, f.db.QueryRowContext(f.accountContext(t), `SELECT reported->0->>'username' FROM pool_hashboard_readback WHERE installation_id=$1`, f.boards[0].InstallationID).Scan(&username))
	require.Equal(t, "newer-payout", username)
	statuses, err := f.service.GetHashboardPoolStatus(f.accountContext(t), f.account.AccountID, []int64{f.boards[0].HashboardID})
	require.NoError(t, err)
	require.Len(t, statuses[0].Reported, 1)
	require.Equal(t, "newer-payout", statuses[0].Reported[0].Username)
}

func TestPortalReadbackReportsDifferentHostDespiteURLRedaction(t *testing.T) {
	f := newPortalReadbackRegressionFixture(t, false)
	ctx := f.accountContext(t)
	_, err := f.db.ExecContext(ctx, "UPDATE pool_lifecycle_transition SET state='superseded' WHERE organization_id=$1", f.org)
	require.NoError(t, err)
	config, err := f.service.Create(ctx, f.account.AccountID, poolconfigurations.RevisionOptions{
		Name: "Assigned", Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://assigned.example", Username: "worker"}},
	})
	require.NoError(t, err)
	target := poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetInstallation, ID: f.boards[0].InstallationID, DeviceID: f.controller}
	_, err = f.db.ExecContext(ctx, `INSERT INTO pool_configuration_assignment
 (organization_id,target_kind,target_id,device_id,configuration_id,revision_id,version,adopted_at)
 VALUES($1,'hashboard_installation',$2,$3,$4,$5,1,now())`, f.org, target.ID, target.DeviceID, config.ID, config.RevisionID)
	require.NoError(t, err)
	group := &f.device.result.Groups[0]
	group.ID = "default"
	group.Pools[0] = sdk.MiningGroupPool{URL: "stratum+tcp://other.example", URLRedacted: true, Username: "worker", Enabled: true}

	require.NoError(t, f.checker.CheckControllerPools(t.Context(), f.controller))
	periodic, err := sqlc.New(f.db).GetPoolConfigurationObservation(ctx, sqlc.GetPoolConfigurationObservationParams{
		OrganizationID: f.org, TargetKind: target.Kind, TargetID: target.ID, AssignmentVersion: 1,
	})
	require.NoError(t, err)
	require.Equal(t, "different", periodic.State)
	require.Equal(t, "settings_differ", periodic.ResultCode)

	manual, err := f.service.CheckConfiguration(ctx, f.account.AccountID, config.ID, target)
	require.NoError(t, err)
	batch, err := f.service.ReadDevicePools(ctx, f.account.AccountID, []poolconfigurations.AssignmentTarget{target})
	require.NoError(t, err)
	require.Len(t, batch, 1)
	for _, result := range []poolconfigurations.CheckResult{manual, batch[0]} {
		require.Equal(t, "different", result.State)
		require.Equal(t, "settings_differ", result.ResultCode)
		require.Len(t, result.Reported, 1)
		require.True(t, result.Reported[0].URLRedacted)
	}
	require.Zero(t, f.device.writes)
}
