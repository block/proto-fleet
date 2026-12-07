package poolapplications

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"testing"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/miner/dto"
	"github.com/block/proto-fleet/server/internal/domain/miner/interfaces"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	"github.com/block/proto-fleet/server/internal/infrastructure/encrypt"
	"github.com/block/proto-fleet/server/internal/testutil"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubSV2Bridge struct {
	available bool
	localURL  string
	localPass string
}

func (b stubSV2Bridge) Available() bool { return b.available }

func (b stubSV2Bridge) ExpectedEndpoint(_ context.Context, _ int64, _, _, _ string) (string, string, bool, error) {
	if !b.available || b.localURL == "" {
		return "", "", false, nil
	}
	return b.localURL, b.localPass, true, nil
}

type stubCapabilities sdk.Capabilities

func (c stubCapabilities) GetRawCapabilitiesForDevice(context.Context, string, string, string) sdk.Capabilities {
	return sdk.Capabilities(c)
}

type stubAuthority struct{}

func (stubAuthority) AuthorizePoolEquipmentBatch(_ context.Context, _ sqlc.Querier, _ poolconfigurations.Scope, _ int64, targets []poolconfigurations.AssignmentTarget) (map[int]string, error) {
	out := make(map[int]string, len(targets))
	for i := range targets {
		out[i] = "org"
	}
	return out, nil
}

func (stubAuthority) VerifyPoolEquipmentCredentials(context.Context, string, string) (poolconfigurations.CredentialProof, error) {
	return func(context.Context, sqlc.Querier) error { return nil }, nil
}

func (stubAuthority) AuthorizePoolEquipment(context.Context, sqlc.Querier, poolconfigurations.Scope, int64, poolconfigurations.AssignmentTarget) (string, error) {
	return "org", nil
}

func TestReviewerSV2BridgeSelectionAndGates(t *testing.T) {
	const sv2URL = "stratum2+tcp://v2.pool.example.com:3336/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72"
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	ctx := t.Context()
	conn := database.DB

	user := database.CreateSuperAdminUser()
	orgID := user.OrganizationID
	actorID := user.DatabaseID
	device := database.CreateDevice(orgID, "antminer")

	scope := poolconfigurations.Scope{OrganizationID: orgID}
	targets := []poolconfigurations.AssignmentTarget{{
		Kind:     poolconfigurations.TargetDevice,
		ID:       device.DatabaseID,
		DeviceID: device.DatabaseID,
	}}
	slots := []poolconfigurations.Endpoint{{ID: "s1", URL: sv2URL, Username: "alice", WorkerTemplate: "{miner_name}"}}

	t.Run("activates SV2 bridge for local SV1 firmware", func(t *testing.T) {
		caps := stubCapabilities{sdk.CapabilityPoolConfig: true, sdk.CapabilityNativeStratumV2: false}
		reviewer := NewReviewer(stubAuthority{}, caps).WithSV2Bridge(stubSV2Bridge{available: true})
		assert.True(t, reviewer.BridgeEligible(ctx, "antminer", "Bitmain", "Antminer S19", false))

		approvals, reviewErr := db.WithTransaction(ctx, conn, func(q sqlc.Querier) ([]poolconfigurations.TargetApproval, error) {
			return reviewer.ReviewTargets(ctx, q, scope, actorID, targets, slots)
		})
		require.NoError(t, reviewErr)
		require.Len(t, approvals, 1)

		var b Binding
		require.NoError(t, json.Unmarshal([]byte(approvals[0].Binding), &b))
		assert.True(t, b.SV2Bridge)
		assert.Len(t, b.Usernames, 1)
		assert.Contains(t, b.Usernames[0], "alice.")
	})

	t.Run("skips SV2 bridge when firmware supports native Stratum V2", func(t *testing.T) {
		caps := stubCapabilities{sdk.CapabilityPoolConfig: true, sdk.CapabilityNativeStratumV2: true}
		reviewer := NewReviewer(stubAuthority{}, caps).WithSV2Bridge(stubSV2Bridge{available: true})
		assert.False(t, reviewer.BridgeEligible(ctx, "asicrs", "Braiins", "Antminer S21", false))

		approvals, reviewErr := db.WithTransaction(ctx, conn, func(q sqlc.Querier) ([]poolconfigurations.TargetApproval, error) {
			return reviewer.ReviewTargets(ctx, q, scope, actorID, targets, slots)
		})
		require.NoError(t, reviewErr)
		var b Binding
		require.NoError(t, json.Unmarshal([]byte(approvals[0].Binding), &b))
		assert.False(t, b.SV2Bridge)
	})

	t.Run("rejects SV1 firmware when bridge is unavailable", func(t *testing.T) {
		caps := stubCapabilities{sdk.CapabilityPoolConfig: true, sdk.CapabilityNativeStratumV2: false}
		reviewer := NewReviewer(stubAuthority{}, caps).WithSV2Bridge(stubSV2Bridge{available: false})

		_, reviewErr := db.WithTransaction(ctx, conn, func(q sqlc.Querier) ([]poolconfigurations.TargetApproval, error) {
			return reviewer.ReviewTargets(ctx, q, scope, actorID, targets, slots)
		})
		require.Error(t, reviewErr)
		assert.Contains(t, reviewErr.Error(), "native Stratum V2")
	})

	t.Run("rejects Fleet Node-paired SV1 miners with clear message", func(t *testing.T) {
		q := sqlc.New(conn)
		node, nodeErr := q.CreateFleetNode(ctx, sqlc.CreateFleetNodeParams{
			OrgID:            orgID,
			Name:             "edge-node-1",
			IdentityPubkey:   make([]byte, 32),
			EncryptionPubkey: make([]byte, 32),
		})
		require.NoError(t, nodeErr)
		_, pairErr := q.PairDeviceToFleetNode(ctx, sqlc.PairDeviceToFleetNodeParams{
			FleetNodeID: node.ID,
			OrgID:       orgID,
			AssignedBy:  sql.NullInt64{Int64: actorID, Valid: true},
			DeviceID:    device.DatabaseID,
		})
		require.NoError(t, pairErr)

		caps := stubCapabilities{sdk.CapabilityPoolConfig: true, sdk.CapabilityNativeStratumV2: false}
		reviewer := NewReviewer(stubAuthority{}, caps).WithSV2Bridge(stubSV2Bridge{available: true})
		assert.False(t, reviewer.BridgeEligible(ctx, "antminer", "Bitmain", "Antminer S19", true))

		_, reviewErr := db.WithTransaction(ctx, conn, func(q sqlc.Querier) ([]poolconfigurations.TargetApproval, error) {
			return reviewer.ReviewTargets(ctx, q, scope, actorID, targets, slots)
		})
		require.Error(t, reviewErr)
		assert.Contains(t, reviewErr.Error(), "Fleet Node miners")
	})
}

func TestCheckerSV2ReadbackVerification(t *testing.T) {
	const sv2URL = "stratum2+tcp://v2.pool.example.com:3336/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72"
	const localBridgeURL = "stratum+tcp://192.168.10.5:34255"
	runtime := sqlc.GetPoolConfigurationRuntimeRow{
		DriverName:   "antminer",
		Manufacturer: "Bitmain",
		Model:        "Antminer S19",
	}
	slots := []poolconfigurations.StoredSlot{
		{ID: "s1", URL: sv2URL, Username: "alice", WorkerTemplate: "{miner_name}"},
		{ID: "s2", URL: "stratum+tcp://backup.pool.example.com:3333", Username: "alice", WorkerTemplate: "{miner_name}"},
	}
	desired := []dto.MiningPool{
		{Priority: 0, URL: sv2URL, Username: "alice.rig-01", Password: "secret"},
		{Priority: 1, URL: "stratum+tcp://backup.pool.example.com:3333", Username: "alice.rig-01", Password: "secret"},
	}

	caps := stubCapabilities{sdk.CapabilityPoolConfig: true, sdk.CapabilityNativeStratumV2: false}
	reviewer := NewReviewer(stubAuthority{}, caps)
	checker := &Checker{
		reviewer:  reviewer,
		sv2Bridge: stubSV2Bridge{available: true, localURL: localBridgeURL, localPass: "x"},
	}

	verifyDesired, translatedURLs := checker.resolveSV2Desired(t.Context(), 1, runtime, "192.168.10.42", slots, desired)
	require.Equal(t, localBridgeURL, verifyDesired[0].URL)
	require.Equal(t, "x", verifyDesired[0].Password)
	require.Equal(t, "stratum+tcp://backup.pool.example.com:3333", verifyDesired[1].URL)

	passX := "x"
	passSecret := "secret"
	passEmpty := ""
	miner := verificationMiner{
		runtime: []interfaces.MinerConfiguredPool{
			{Priority: 0, URL: localBridgeURL, Username: "alice.rig-01"},
			{Priority: 1, URL: "stratum+tcp://backup.pool.example.com:3333", Username: "alice.rig-01"},
		},
		stored: []interfaces.MinerStoredPool{
			{Priority: 0, URL: localBridgeURL, Username: "alice.rig-01", Password: &passX},
			{Priority: 1, URL: "stratum+tcp://backup.pool.example.com:3333", Username: "alice.rig-01", Password: &passSecret},
			{Priority: 2, Password: &passEmpty},
		},
	}

	state, code, reported := readPools(t.Context(), miner, verifyDesired)
	markSV2TranslatedReadings(reported, translatedURLs)

	require.Equal(t, resultVerified, state)
	require.Empty(t, code)
	require.Len(t, reported, 2)
	assert.True(t, reported[0].SV2Translated)
	assert.False(t, reported[1].SV2Translated)
}

func TestEnqueueRemovalRejectsKeepSettingsForSV2BridgedTarget(t *testing.T) {
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	ctx := t.Context()
	conn := database.DB

	user := database.CreateSuperAdminUser()
	orgID := user.OrganizationID
	actorID := user.DatabaseID
	device := database.CreateDevice(orgID, "antminer")

	cipher, err := encrypt.NewService(&encrypt.Config{
		ServiceMasterKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
	})
	require.NoError(t, err)
	repo := poolconfigurations.NewRepository(cipher)
	scope := poolconfigurations.Scope{OrganizationID: orgID}

	sv2Cfg, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, q, scope, poolconfigurations.RevisionOptions{
			Name: "Bridged Removal Test Pool",
			Slots: []poolconfigurations.SlotOptions{{
				URL:      "stratum2+tcp://v2.removal.example.com:3336/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72",
				Username: "alice",
			}},
		})
	})
	require.NoError(t, err)

	rev, err := sqlc.New(conn).GetPoolConfigurationRevision(ctx, sqlc.GetPoolConfigurationRevisionParams{
		OrganizationID:  orgID,
		ConfigurationID: sv2Cfg.ID,
		RevisionID:      sv2Cfg.RevisionID,
	})
	require.NoError(t, err)

	target := poolconfigurations.AssignmentTarget{
		Kind:     poolconfigurations.TargetDevice,
		ID:       device.DatabaseID,
		DeviceID: device.DatabaseID,
	}
	checker := &Checker{conn: conn}
	principal := poolconfigurations.Principal{Scope: scope, ActorID: actorID}

	cases := []struct {
		name             string
		retainedRecovery bool
		clearSupported   bool
		state            string
		wantSubstr       string
	}{
		{"clearable verified", false, true, "verified", "clear device pools or assign a different pool configuration first"},
		{"clearable different", false, true, "different", "clear device pools or assign a different pool configuration first"},
		{"non-clearable verified (stock antminer)", false, false, "verified", "assign a different pool configuration first"},
		{"non-clearable unavailable (offline antminer)", false, false, "unavailable", "assign a different pool configuration first"},
		{"retained container recovery", true, false, "verified", "restore container module membership"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bindingBytes, marshalErr := json.Marshal(Binding{
				Version:          1,
				SV2Bridge:        true,
				RetainedRecovery: tc.retainedRecovery,
			})
			require.NoError(t, marshalErr)

			reviewID := uuid.NewString()
			targetsJSON, marshalErr := json.Marshal([]poolconfigurations.RemovalReviewTarget{{
				Change:            poolconfigurations.AssignmentChange{Target: target, ExpectedVersion: 1},
				Binding:           string(bindingBytes),
				RevisionID:        sv2Cfg.RevisionID,
				VerificationState: tc.state,
				ClearSupported:    tc.clearSupported,
			}})
			require.NoError(t, marshalErr)

			enqueueErr := db.WithTransactionNoResult(ctx, conn, func(q sqlc.Querier) error {
				if _, createErr := q.CreatePoolConfigurationReview(ctx, sqlc.CreatePoolConfigurationReviewParams{
					ReviewID:             reviewID,
					OrganizationID:       orgID,
					ConfigurationID:      sv2Cfg.ID,
					ActorID:              actorID,
					ConfigurationVersion: sv2Cfg.Version,
					AssignmentVersion:    1,
					Name:                 sv2Cfg.Name,
					Slots:                rev.Slots,
					Targets:              targetsJSON,
					Kind:                 "remove",
				}); createErr != nil {
					return createErr
				}
				return checker.EnqueueRemoval(ctx, q, principal, reviewID, true)
			})
			require.Error(t, enqueueErr)
			assert.Contains(t, enqueueErr.Error(), "Stratum V2 bridged")
			assert.Contains(t, enqueueErr.Error(), tc.wantSubstr)
		})
	}
}

type stubRemovalLibrary struct {
	principal poolconfigurations.Principal
}

func (l stubRemovalLibrary) AuthorizePoolConfiguration(_ context.Context, _ sqlc.Querier, _ string, _ poolconfigurations.Access) (poolconfigurations.Principal, error) {
	return l.principal, nil
}

func (l stubRemovalLibrary) PoolEquipmentVisibility(_ context.Context, _ sqlc.Querier, _ poolconfigurations.Principal) (func(siteID sql.NullInt64) bool, error) {
	return func(sql.NullInt64) bool { return true }, nil
}

func TestRemovalBindingProtectsInterruptedBridgedWrite(t *testing.T) {
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	ctx := t.Context()
	conn := database.DB

	user := database.CreateSuperAdminUser()
	orgID := user.OrganizationID
	actorID := user.DatabaseID

	cipher, err := encrypt.NewService(&encrypt.Config{
		ServiceMasterKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
	})
	require.NoError(t, err)
	repo := poolconfigurations.NewRepository(cipher)
	scope := poolconfigurations.Scope{OrganizationID: orgID}
	principal := poolconfigurations.Principal{Scope: scope, ActorID: actorID}

	sv2Cfg, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, q, scope, poolconfigurations.RevisionOptions{
			Name: "Interrupted Bridged Pool",
			Slots: []poolconfigurations.SlotOptions{{
				URL:      "stratum2+tcp://v2.interrupted.example.com:3336/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72",
				Username: "alice",
			}},
		})
	})
	require.NoError(t, err)

	checker := &Checker{
		conn:     conn,
		reviewer: NewReviewer(stubAuthority{}, stubCapabilities{sdk.CapabilityPoolConfig: true}),
		library:  stubRemovalLibrary{principal: principal},
	}

	cases := []struct {
		name       string
		resultCode string
		wantBridge bool
	}{
		{"interrupted physical write stays protected", codeInterrupted, true},
		{"write_uncertain stays protected", codeWriteUncertain, true},
		{"write_failed without prior bridge is removable", codeWriteFailed, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			device := database.CreateDevice(orgID, "antminer")
			target := poolconfigurations.AssignmentTarget{
				Kind:     poolconfigurations.TargetDevice,
				ID:       device.DatabaseID,
				DeviceID: device.DatabaseID,
			}
			op, assignErr := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (poolconfigurations.Operation, error) {
				return repo.Assign(ctx, q, scope, actorID, sv2Cfg.ID, sv2Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
					Target:          target,
					ExpectedVersion: 0,
					ReviewedBinding: `{"sv2_bridge":true}`,
				}})
			})
			require.NoError(t, assignErr)
			att, claimErr := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (int32, error) {
				return repo.ClaimTarget(ctx, q, scope, op.ID, target)
			})
			require.NoError(t, claimErr)
			require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(q sqlc.Querier) error {
				return repo.FinishTarget(ctx, q, scope, op.ID, target, att, "failed", tc.resultCode)
			}))

			var binding Binding
			require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(q sqlc.Querier) error {
				_, b, bindErr := checker.removalBinding(ctx, q, principal, target, uuid.Nil)
				binding = b
				return bindErr
			}))
			assert.Equal(t, tc.wantBridge, binding.SV2Bridge)
		})
	}
}
