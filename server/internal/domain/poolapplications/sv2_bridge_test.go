package poolapplications

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/miner/dto"
	"github.com/block/proto-fleet/server/internal/domain/miner/interfaces"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	"github.com/block/proto-fleet/server/internal/infrastructure/encrypt"
	"github.com/block/proto-fleet/server/internal/infrastructure/networking"
	"github.com/block/proto-fleet/server/internal/testutil"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubSV2Bridge struct {
	available    bool
	localURL     string
	localPass    string
	wantUsername string
}

func (b stubSV2Bridge) Available() bool { return b.available }

func (b stubSV2Bridge) ExpectedEndpoint(_ context.Context, _ int64, _, username, _ string) (string, string, bool, error) {
	if !b.available || b.localURL == "" {
		return "", "", false, nil
	}
	if b.wantUsername != "" && username != b.wantUsername {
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
		assert.Contains(t, reviewErr.Error(), "SV2_TRANSLATOR_ENABLED=true")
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

	verifyDesired, translatedURLs := checker.resolveSV2Desired(t.Context(), 1, true, "192.168.10.42", slots, desired)
	require.Equal(t, localBridgeURL, verifyDesired[0].URL)
	require.Equal(t, "x", verifyDesired[0].Password)
	require.Equal(t, "stratum+tcp://backup.pool.example.com:3333", verifyDesired[1].URL)

	// Even if the driver later reports native SV2 support, a saved sv2_bridge=true
	// assignment still resolves against the local bridge endpoint.
	checker.reviewer = NewReviewer(stubAuthority{}, stubCapabilities{sdk.CapabilityPoolConfig: true, sdk.CapabilityNativeStratumV2: true})
	verifyAfterCapUpgrade, _ := checker.resolveSV2Desired(t.Context(), 1, true, "192.168.10.42", slots, desired)
	require.Equal(t, localBridgeURL, verifyAfterCapUpgrade[0].URL)
	require.Equal(t, "x", verifyAfterCapUpgrade[0].Password)

	// Conversely, an assignment saved with sv2_bridge=false verifies against the upstream SV2 URL.
	verifyNative, nativeTranslated := checker.resolveSV2Desired(t.Context(), 1, false, "192.168.10.42", slots, desired)
	require.Equal(t, sv2URL, verifyNative[0].URL)
	require.Empty(t, nativeTranslated)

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
				row, loadErr := checker.loadRemoval(ctx, q, principal, reviewID)
				require.NoError(t, loadErr)
				preflight := removalResult(row)
				assert.False(t, preflight.KeepSettingsSupported, "removal preflight must report keep_settings_supported=false before confirmation")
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
		{"completed write failure (write_failed) stays protected", codeWriteFailed, true},
		{"pre-dispatch unavailable without prior bridge is removable", codeUnavailable, false},
		{"pre-dispatch rejected without prior bridge is removable", "rejected", false},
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

type staticMinerGetter struct {
	miner interfaces.Miner
}

func (g staticMinerGetter) GetMinerForCommand(context.Context, int64) (interfaces.Miner, error) {
	return g.miner, nil
}

type connectionVerificationMiner struct {
	verificationMiner
	ip string
}

func (m connectionVerificationMiner) GetConnectionInfo() networking.ConnectionInfo {
	return networking.ConnectionInfo{IPAddress: networking.IPAddress(m.ip)}
}

type driverCapabilities map[string]sdk.Capabilities

func (c driverCapabilities) GetRawCapabilitiesForDevice(_ context.Context, driver, _, _ string) sdk.Capabilities {
	return c[driver]
}

func TestCheckConfigurationUsesSavedBridgeDecisionAfterCapabilityChange(t *testing.T) {
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	ctx := t.Context()
	conn := database.DB
	q := sqlc.New(conn)

	user := database.CreateSuperAdminUser()
	orgID := user.OrganizationID
	actorID := user.DatabaseID
	device := database.CreateDevice(orgID, "antminer")
	_, err = q.UpsertDevicePairing(ctx, sqlc.UpsertDevicePairingParams{
		DeviceID:      device.DatabaseID,
		PairingStatus: sqlc.PairingStatusEnumPAIRED,
	})
	require.NoError(t, err)

	cipher, err := encrypt.NewService(&encrypt.Config{
		ServiceMasterKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
	})
	require.NoError(t, err)
	repo := poolconfigurations.NewRepository(cipher)
	scope := poolconfigurations.Scope{OrganizationID: orgID}
	principal := poolconfigurations.Principal{Scope: scope, ActorID: actorID}
	target := poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: device.DatabaseID, DeviceID: device.DatabaseID}

	const sv2URL = "stratum2+tcp://v2.capchange.example.com:3336/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72"
	const localBridgeURL = "stratum+tcp://192.168.10.5:24015"
	secret := "secret"
	sv2Cfg, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, tq, scope, poolconfigurations.RevisionOptions{
			Name:  "Saved Bridge Decision Pool",
			Slots: []poolconfigurations.SlotOptions{{URL: sv2URL, Username: "alice", Password: &secret}},
		})
	})
	require.NoError(t, err)

	// Assign with saved sv2_bridge=true before the driver had native SV2 capability.
	bindingBytes, err := json.Marshal(Binding{Version: 1, SV2Bridge: true, Usernames: []string{"alice"}})
	require.NoError(t, err)
	op, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, tq, scope, actorID, sv2Cfg.ID, sv2Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ReviewedBinding: string(bindingBytes),
		}})
	})
	require.NoError(t, err)
	att, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (int32, error) {
		return repo.ClaimTarget(ctx, tq, scope, op.ID, target)
	})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(tq sqlc.Querier) error {
		return repo.FinishTarget(ctx, tq, scope, op.ID, target, att, "applied_unverified", "readback_unavailable")
	}))

	// Upgrade the driver capabilities so it NOW advertises CapabilityNativeStratumV2: true.
	upgradedReviewer := NewReviewer(stubAuthority{}, stubCapabilities{
		sdk.CapabilityPoolConfig:      true,
		sdk.CapabilityNativeStratumV2: true,
	}).WithSV2Bridge(stubSV2Bridge{available: true, localURL: localBridgeURL, localPass: "x"})

	passX := "x"
	passEmpty := ""
	miner := connectionVerificationMiner{
		ip: "192.168.10.42",
		verificationMiner: verificationMiner{
			runtime: []interfaces.MinerConfiguredPool{{Priority: 0, URL: localBridgeURL, Username: "alice"}},
			stored: []interfaces.MinerStoredPool{
				{Priority: 0, URL: localBridgeURL, Username: "alice", Password: &passX},
				{Priority: 1, Password: &passEmpty},
				{Priority: 2, Password: &passEmpty},
			},
		},
	}
	checker := NewChecker(conn, upgradedReviewer, staticMinerGetter{miner: miner}, cipher, stubRemovalLibrary{principal: principal}).
		WithSV2Bridge(stubSV2Bridge{available: true, localURL: localBridgeURL, localPass: "x"})

	res, err := checker.CheckConfiguration(ctx, principal, sv2Cfg.ID, target)
	require.NoError(t, err)
	assert.Equal(t, "verified", res.State, "CheckConfiguration must honor saved binding.SV2Bridge after driver gains native SV2")
	require.Len(t, res.Reported, 1)
	assert.True(t, res.Reported[0].SV2Translated)
}

func TestFleetNodePoolApplicationsAndAtomicMixedSV2Rejection(t *testing.T) {
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	ctx := t.Context()
	conn := database.DB
	q := sqlc.New(conn)

	user := database.CreateSuperAdminUser()
	orgID := user.OrganizationID
	actorID := user.DatabaseID

	localSV1Device := database.CreateDevice(orgID, "antminer")
	fleetNodeSV1Device := database.CreateDevice(orgID, "antminer")
	fleetNodeNativeSV2Device := database.CreateDevice(orgID, "asicrs")

	nodeRow, err := q.CreateFleetNode(ctx, sqlc.CreateFleetNodeParams{
		OrgID:            orgID,
		Name:             "Site Node 1",
		IdentityPubkey:   []byte("0123456789abcdef0123456789abcdef"),
		EncryptionPubkey: []byte("fedcba9876543210fedcba9876543210"),
	})
	require.NoError(t, err)
	for _, devID := range []int64{fleetNodeSV1Device.DatabaseID, fleetNodeNativeSV2Device.DatabaseID} {
		n, pairErr := q.PairDeviceToFleetNode(ctx, sqlc.PairDeviceToFleetNodeParams{
			FleetNodeID: nodeRow.ID,
			DeviceID:    devID,
			OrgID:       orgID,
			AssignedBy:  sql.NullInt64{Int64: actorID, Valid: true},
		})
		require.NoError(t, pairErr)
		require.EqualValues(t, 1, n)
	}

	cipher, err := encrypt.NewService(&encrypt.Config{
		ServiceMasterKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
	})
	require.NoError(t, err)
	repo := poolconfigurations.NewRepository(cipher)
	scope := poolconfigurations.Scope{OrganizationID: orgID}

	caps := driverCapabilities{
		"antminer": {sdk.CapabilityPoolConfig: true, sdk.CapabilityNativeStratumV2: false},
		"asicrs":   {sdk.CapabilityPoolConfig: true, sdk.CapabilityNativeStratumV2: true},
	}
	reviewer := NewReviewer(stubAuthority{}, caps).WithSV2Bridge(stubSV2Bridge{
		available: true,
		localURL:  "stratum+tcp://192.168.10.5:24020",
		localPass: "x",
	})
	svc := poolconfigurations.NewService(conn, repo, stubRemovalLibrary{principal: poolconfigurations.Principal{Scope: scope, ActorID: actorID}}, reviewer)

	sv1Pool, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, tq, scope, poolconfigurations.RevisionOptions{
			Name:  "Fleet Node SV1 Pool",
			Slots: []poolconfigurations.SlotOptions{{URL: "stratum+tcp://sv1.pool.example.com:3333", Username: "miner"}},
		})
	})
	require.NoError(t, err)

	sv2Pool, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, tq, scope, poolconfigurations.RevisionOptions{
			Name:  "Fleet Node SV2 Pool",
			Slots: []poolconfigurations.SlotOptions{{URL: "stratum2+tcp://v2.pool.example.com:3336/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72", Username: "miner"}},
		})
	})
	require.NoError(t, err)

	authCtx := testutil.MockAuthContextForTesting(ctx, actorID, orgID)

	// 1. Fleet Node SV1 pool application reviews and confirms cleanly.
	sv1Review, err := svc.ReviewSelection(authCtx, "", sv1Pool.ID, sv1Pool.Version, nil, []int64{fleetNodeSV1Device.DatabaseID}, nil)
	require.NoError(t, err)
	require.Len(t, sv1Review.Equipment, 1)
	assert.False(t, sv1Review.Equipment[0].SV2Bridge)
	sv1Confirmed, err := svc.ConfirmReview(authCtx, "", sv1Review.ID, poolconfigurations.Confirmation{Password: "password"})
	require.NoError(t, err)
	require.NotNil(t, sv1Confirmed.Operation)

	// 2. Fleet Node native SV2 pool application reviews and confirms cleanly without bridge translation.
	nativeSV2Review, err := svc.ReviewSelection(authCtx, "", sv2Pool.ID, sv2Pool.Version, nil, []int64{fleetNodeNativeSV2Device.DatabaseID}, nil)
	require.NoError(t, err)
	require.Len(t, nativeSV2Review.Equipment, 1)
	assert.False(t, nativeSV2Review.Equipment[0].SV2Bridge)
	nativeConfirmed, err := svc.ConfirmReview(authCtx, "", nativeSV2Review.ID, poolconfigurations.Confirmation{Password: "password"})
	require.NoError(t, err)
	require.NotNil(t, nativeConfirmed.Operation)

	// 3. Mixed assignment (local SV1 miner + unsupported Fleet Node SV1 miner with an SV2 pool)
	// fails atomically during review before creating a review record or changing localSV1Device's assignment.
	_, err = svc.ReviewSelection(authCtx, "", sv2Pool.ID, sv2Pool.Version, nil, []int64{localSV1Device.DatabaseID, fleetNodeSV1Device.DatabaseID}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Fleet Node miners")

	_, assignErr := q.GetPoolConfigurationAssignment(ctx, sqlc.GetPoolConfigurationAssignmentParams{
		OrganizationID: orgID,
		TargetKind:     poolconfigurations.TargetDevice,
		TargetID:       localSV1Device.DatabaseID,
	})
	assert.ErrorIs(t, assignErr, sql.ErrNoRows, "failed mixed review must not create or alter assignments for eligible miners in the batch")
}

type containerVerificationMiner struct {
	connectionVerificationMiner
	groups sdk.MiningGroupResult
}

func (m containerVerificationMiner) MiningGroups(context.Context, sdk.MiningGroupRequest) (sdk.MiningGroupResult, error) {
	return m.groups, nil
}

func TestPeriodicCheckControllerPoolsUsesRawUsernameForBridgedWorkerSuffix(t *testing.T) {
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	ctx := t.Context()
	conn := database.DB
	q := sqlc.New(conn)

	user := database.CreateSuperAdminUser()
	orgID := user.OrganizationID
	actorID := user.DatabaseID

	discoveredID, err := q.UpsertDiscoveredDevice(ctx, sqlc.UpsertDiscoveredDeviceParams{
		OrgID:            orgID,
		DeviceIdentifier: "ct1-periodic-sv2-suffix",
		IpAddress:        "10.88.1.10",
		Port:             "8080",
		UrlScheme:        "http",
		IsActive:         true,
		DriverName:       "proto",
		DeviceClass:      2,
	})
	require.NoError(t, err)
	containerID, err := q.InsertDevice(ctx, sqlc.InsertDeviceParams{
		DeviceIdentifier:   "ct1-periodic-sv2-suffix",
		OrgID:              orgID,
		MacAddress:         "AA:BB:CC:DD:EE:10",
		DiscoveredDeviceID: discoveredID,
	})
	require.NoError(t, err)
	_, err = q.UpsertDevicePairing(ctx, sqlc.UpsertDevicePairingParams{
		DeviceID:      containerID,
		PairingStatus: sqlc.PairingStatusEnumPAIRED,
	})
	require.NoError(t, err)
	pendingTransitions, err := q.ListPendingPoolLifecycleTransitions(ctx)
	require.NoError(t, err)
	for _, tr := range pendingTransitions {
		_, finishErr := q.FinishPoolLifecycleTransition(ctx, sqlc.FinishPoolLifecycleTransitionParams{
			TransitionID: tr.TransitionID,
			State:        "superseded",
		})
		require.NoError(t, finishErr)
	}
	require.NoError(t, q.EnsureDeviceWriteFences(ctx, []int64{containerID}))
	_, err = q.UpdateDeviceWorkerName(ctx, sqlc.UpdateDeviceWorkerNameParams{
		DeviceIdentifier: "ct1-periodic-sv2-suffix",
		WorkerName:       sql.NullString{String: "rig1", Valid: true},
	})
	require.NoError(t, err)

	now := time.Now().UTC()
	_, err = q.AdvanceContainerInventory(ctx, sqlc.AdvanceContainerInventoryParams{
		DeviceIdentifier: "ct1-periodic-sv2-suffix",
		ObservedAt:       now,
	})
	require.NoError(t, err)
	tanksJSON, err := json.Marshal([]map[string]any{{"position": 1}})
	require.NoError(t, err)
	require.NoError(t, q.ReconcileContainerTanks(ctx, sqlc.ReconcileContainerTanksParams{
		DeviceID:   containerID,
		ObservedAt: now,
		Tanks:      tanksJSON,
	}))
	modulesJSON, err := json.Marshal([]map[string]any{{
		"tank_position":      1,
		"position":           1,
		"reported_id":        "mod-1",
		"identity_confirmed": true,
		"state":              "active",
		"observed_at":        now,
	}})
	require.NoError(t, err)
	require.NoError(t, q.ReconcileContainerModules(ctx, sqlc.ReconcileContainerModulesParams{
		DeviceID:   containerID,
		ObservedAt: now,
		Modules:    modulesJSON,
	}))
	modules, err := q.ListHashboardModules(ctx, containerID)
	require.NoError(t, err)
	require.Len(t, modules, 1)
	moduleID := modules[0].ID

	boardsIn, err := json.Marshal([]map[string]any{{
		"mac_address": "aa:bb:cc:00:00:01",
		"serial":      "hb-periodic-1",
	}})
	require.NoError(t, err)
	ensured, err := q.EnsureHashboards(ctx, sqlc.EnsureHashboardsParams{
		OrgID:      orgID,
		ObservedAt: now,
		Boards:     boardsIn,
	})
	require.NoError(t, err)
	require.Len(t, ensured, 1)
	boardID := ensured[0].ID

	installsJSON, err := json.Marshal([]map[string]any{{
		"board_id":  boardID,
		"module_id": moduleID,
		"position":  1,
		"metadata":  map[string]any{"macAddress": "aa:bb:cc:00:00:01"},
	}})
	require.NoError(t, err)
	require.NoError(t, q.UpsertHashboardInstallations(ctx, sqlc.UpsertHashboardInstallationsParams{
		ObservedAt: now,
		Boards:     installsJSON,
	}))
	slotsJSON, err := json.Marshal([]map[string]any{
		{
			"module_id":         moduleID,
			"board_id":          boardID,
			"position":          1,
			"occupancy":         "occupied",
			"time":              now,
			"state":             "active",
			"state_observed_at": now,
			"mining_state":      "mining",
		},
		{
			"module_id": moduleID,
			"position":  2,
			"occupancy": "empty",
			"state":     "empty",
		},
		{
			"module_id": moduleID,
			"position":  3,
			"occupancy": "empty",
			"state":     "empty",
		},
	})
	require.NoError(t, err)
	require.NoError(t, q.UpsertHashboardSlots(ctx, sqlc.UpsertHashboardSlotsParams{
		ObservedAt: now,
		Slots:      slotsJSON,
	}))
	obsJSON, err := json.Marshal([]map[string]any{{
		"board_id":  boardID,
		"source_at": now,
		"occupancy": "occupied",
	}})
	require.NoError(t, err)
	require.NoError(t, q.UpsertHashboardObservations(ctx, sqlc.UpsertHashboardObservationsParams{
		DeviceID:   containerID,
		ObservedAt: now,
		Boards:     obsJSON,
	}))
	require.NoError(t, q.EnsureMiningGroupState(ctx, sqlc.EnsureMiningGroupStateParams{
		DeviceID:       containerID,
		OrganizationID: orgID,
	}))

	cipher, err := encrypt.NewService(&encrypt.Config{
		ServiceMasterKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
	})
	require.NoError(t, err)
	repo := poolconfigurations.NewRepository(cipher)
	scope := poolconfigurations.Scope{OrganizationID: orgID}
	target := poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: containerID, DeviceID: containerID}

	const sv2URL = "stratum2+tcp://v2.ct1-periodic.example.com:3336/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72"
	const localBridgeURL = "stratum+tcp://192.168.10.5:24031"
	secret := "secret"
	sv2Cfg, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, tq, scope, poolconfigurations.RevisionOptions{
			Name: "CT1 Bridged Worker Suffix Pool",
			Slots: []poolconfigurations.SlotOptions{{
				URL:            sv2URL,
				Username:       "alice",
				WorkerTemplate: "{miner_name}",
				Password:       &secret,
			}},
		})
	})
	require.NoError(t, err)

	bindingBytes, err := json.Marshal(Binding{Version: 1, SV2Bridge: true, Usernames: []string{"alice.rig1"}})
	require.NoError(t, err)
	op, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, tq, scope, actorID, sv2Cfg.ID, sv2Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ReviewedBinding: string(bindingBytes),
		}})
	})
	require.NoError(t, err)
	att, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (int32, error) {
		return repo.ClaimTarget(ctx, tq, scope, op.ID, target)
	})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(tq sqlc.Querier) error {
		return repo.FinishTarget(ctx, tq, scope, op.ID, target, att, "applied_unverified", "readback_unavailable")
	}))

	// Route lookup in ExpectedEndpoint only matches the raw payout username ("alice"),
	// while the miner reports the rendered worker username ("alice.rig1").
	bridge := stubSV2Bridge{
		available:    true,
		localURL:     localBridgeURL,
		localPass:    "x",
		wantUsername: "alice",
	}
	reviewer := NewReviewer(stubAuthority{}, stubCapabilities{
		sdk.CapabilityPoolConfig:      true,
		sdk.CapabilityNativeStratumV2: false,
	}).WithSV2Bridge(bridge)

	passX := "x"
	passEmpty := ""
	miner := containerVerificationMiner{
		connectionVerificationMiner: connectionVerificationMiner{
			ip: "10.88.1.10",
			verificationMiner: verificationMiner{
				runtime: []interfaces.MinerConfiguredPool{{Priority: 0, URL: localBridgeURL, Username: "alice.rig1"}},
				stored: []interfaces.MinerStoredPool{
					{Priority: 0, URL: localBridgeURL, Username: "alice.rig1", Password: &passX},
					{Priority: 1, Password: &passEmpty},
					{Priority: 2, Password: &passEmpty},
				},
			},
		},
		groups: sdk.MiningGroupResult{Supported: true, Enabled: false},
	}
	principal := poolconfigurations.Principal{Scope: scope, ActorID: actorID}
	checker := NewChecker(conn, reviewer, staticMinerGetter{miner: miner}, cipher, stubRemovalLibrary{principal: principal}).
		WithSV2Bridge(bridge)

	require.NoError(t, checker.CheckControllerPools(ctx, containerID))

	installIDs, err := q.ListPoolReadbackInstallations(ctx, containerID)
	require.NoError(t, err)
	require.Len(t, installIDs, 1)
	readback, err := q.GetHashboardReadback(ctx, sqlc.GetHashboardReadbackParams{
		OrganizationID:    orgID,
		InstallationID:    installIDs[0],
		AccountID:         0,
		AssignmentVersion: 1,
		ConfigurationID:   sv2Cfg.ID,
	})
	require.NoError(t, err)
	assert.Equal(t, "verified", readback.State, "periodic CheckControllerPools must look up bridge routes by raw payout username and verify rendered worker credentials")
	assert.Empty(t, readback.ResultCode)
}

func TestReviewRemovalRefreshesBindingAfterVerificationConfirmsNonBridgedReplacement(t *testing.T) {
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	ctx := t.Context()
	conn := database.DB
	q := sqlc.New(conn)

	user := database.CreateSuperAdminUser()
	orgID := user.OrganizationID
	actorID := user.DatabaseID
	device := database.CreateDevice(orgID, "antminer")
	_, err = q.UpsertDevicePairing(ctx, sqlc.UpsertDevicePairingParams{
		DeviceID:      device.DatabaseID,
		PairingStatus: sqlc.PairingStatusEnumPAIRED,
	})
	require.NoError(t, err)
	require.NoError(t, q.EnsureDeviceWriteFences(ctx, []int64{device.DatabaseID}))

	cipher, err := encrypt.NewService(&encrypt.Config{
		ServiceMasterKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
	})
	require.NoError(t, err)
	repo := poolconfigurations.NewRepository(cipher)
	scope := poolconfigurations.Scope{OrganizationID: orgID}
	principal := poolconfigurations.Principal{Scope: scope, ActorID: actorID}
	target := poolconfigurations.AssignmentTarget{Kind: poolconfigurations.TargetDevice, ID: device.DatabaseID, DeviceID: device.DatabaseID}

	sv2Cfg, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, tq, scope, poolconfigurations.RevisionOptions{
			Name:  "Initial SV2 Bridged Pool",
			Slots: []poolconfigurations.SlotOptions{{URL: "stratum2+tcp://v2.removal-refresh.example.com:3336/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72", Username: "alice"}},
		})
	})
	require.NoError(t, err)

	const sv1URL = "stratum+tcp://sv1.replacement.example.com:3333"
	secret := "secret"
	sv1Cfg, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Configuration, error) {
		return repo.Create(ctx, tq, scope, poolconfigurations.RevisionOptions{
			Name:  "Unverified SV1 Replacement Pool",
			Slots: []poolconfigurations.SlotOptions{{URL: sv1URL, Username: "bob", Password: &secret}},
		})
	})
	require.NoError(t, err)

	// 1. Apply SV2 bridged pool (version 1) -> verified.
	op1, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, tq, scope, actorID, sv2Cfg.ID, sv2Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ReviewedBinding: `{"sv2_bridge":true}`,
		}})
	})
	require.NoError(t, err)
	att1, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (int32, error) {
		return repo.ClaimTarget(ctx, tq, scope, op1.ID, target)
	})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(tq sqlc.Querier) error {
		return repo.FinishTarget(ctx, tq, scope, op1.ID, target, att1, "verified", "")
	}))

	// 2. Apply SV1 non-bridged replacement (version 2) -> applied_unverified.
	op2, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (poolconfigurations.Operation, error) {
		return repo.Assign(ctx, tq, scope, actorID, sv1Cfg.ID, sv1Cfg.RevisionID, []poolconfigurations.AssignmentChange{{
			Target:          target,
			ExpectedVersion: 1,
			ReviewedBinding: `{"sv2_bridge":false}`,
		}})
	})
	require.NoError(t, err)
	att2, err := db.WithTransaction(ctx, conn, func(tq sqlc.Querier) (int32, error) {
		return repo.ClaimTarget(ctx, tq, scope, op2.ID, target)
	})
	require.NoError(t, err)
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(tq sqlc.Querier) error {
		return repo.FinishTarget(ctx, tq, scope, op2.ID, target, att2, "applied_unverified", "readback_unavailable")
	}))

	passSecret := "secret"
	passEmpty := ""
	miner := connectionVerificationMiner{
		ip: "192.168.10.55",
		verificationMiner: verificationMiner{
			runtime: []interfaces.MinerConfiguredPool{{Priority: 0, URL: sv1URL, Username: "bob"}},
			stored: []interfaces.MinerStoredPool{
				{Priority: 0, URL: sv1URL, Username: "bob", Password: &passSecret},
				{Priority: 1, Password: &passEmpty},
				{Priority: 2, Password: &passEmpty},
			},
		},
	}
	reviewer := NewReviewer(stubAuthority{}, stubCapabilities{sdk.CapabilityPoolConfig: true})
	checker := NewChecker(conn, reviewer, staticMinerGetter{miner: miner}, cipher, stubRemovalLibrary{principal: principal})

	// Before ReviewRemoval's verification read, the device still appears bridge-dependent.
	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(tq sqlc.Querier) error {
		_, preBinding, bindErr := checker.removalBinding(ctx, tq, principal, target, uuid.Nil)
		require.NoError(t, bindErr)
		assert.True(t, preBinding.SV2Bridge)
		return nil
	}))

	// ReviewRemoval verifies the SV1 replacement on hardware, retires the prior bridge
	// dependency, refreshes SV2Bridge in the saved review binding, and allows keep-settings removal.
	removal, err := checker.ReviewRemoval(ctx, principal, target)
	require.NoError(t, err)
	assert.Equal(t, "verified", removal.VerificationState)
	assert.True(t, removal.KeepSettingsSupported)

	require.NoError(t, db.WithTransactionNoResult(ctx, conn, func(tq sqlc.Querier) error {
		return checker.EnqueueRemoval(ctx, tq, principal, removal.ID, true)
	}))
}
