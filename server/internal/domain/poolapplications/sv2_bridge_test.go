package poolapplications

import (
	"context"
	"encoding/json"
	"testing"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/miner/dto"
	"github.com/block/proto-fleet/server/internal/domain/miner/interfaces"
	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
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

type stubReviewQuerier struct {
	sqlc.Querier
	fleetNodePaired bool
	deviceClass     commonpb.DeviceClass
}

func (q stubReviewQuerier) LockPoolEquipmentOrganization(context.Context, int64) (int64, error) {
	return 1, nil
}

func (q stubReviewQuerier) ListPoolEquipmentIdentities(_ context.Context, p sqlc.ListPoolEquipmentIdentitiesParams) ([]sqlc.ListPoolEquipmentIdentitiesRow, error) {
	rows := make([]sqlc.ListPoolEquipmentIdentitiesRow, len(p.DeviceIds))
	for i, id := range p.DeviceIds {
		rows[i] = sqlc.ListPoolEquipmentIdentitiesRow{ID: id, IdentityKeys: []string{"serial:1"}}
	}
	return rows, nil
}

func (q stubReviewQuerier) IsRetiredDeviceWriteDrained(context.Context, []string) (bool, error) {
	return true, nil
}

func (q stubReviewQuerier) LockDeviceWriteIdentities(context.Context, []string) error { return nil }
func (q stubReviewQuerier) LockMinerBindingDevice(context.Context, int64) (int64, error) {
	return 10, nil
}
func (q stubReviewQuerier) LockMinerBindingDiscovery(context.Context, int64) (int64, error) {
	return 10, nil
}
func (q stubReviewQuerier) LockMinerBindingPairing(context.Context, int64) ([]int64, error) {
	return nil, nil
}
func (q stubReviewQuerier) LockMinerBindingCredentials(context.Context, int64) ([]int64, error) {
	return nil, nil
}
func (q stubReviewQuerier) LockMinerBindingRoutes(context.Context, int64) ([]int64, error) {
	return nil, nil
}
func (q stubReviewQuerier) GetDeviceWriteIdentityKeys(context.Context, int64) ([]string, error) {
	return []string{"serial:1"}, nil
}
func (q stubReviewQuerier) EnsureDeviceWriteFences(context.Context, []int64) error { return nil }
func (q stubReviewQuerier) LockDeviceWriteFences(_ context.Context, ids []int64) ([]sqlc.DeviceWriteFence, error) {
	fences := make([]sqlc.DeviceWriteFence, len(ids))
	for i, id := range ids {
		fences[i] = sqlc.DeviceWriteFence{DeviceID: id, OrganizationID: 1, State: "host"}
	}
	return fences, nil
}
func (q stubReviewQuerier) HasRetainedContainerPoolHandoff(context.Context, sqlc.HasRetainedContainerPoolHandoffParams) (bool, error) {
	return false, nil
}
func (q stubReviewQuerier) ListUnresolvedDeviceWriteAttempts(context.Context, sqlc.ListUnresolvedDeviceWriteAttemptsParams) ([]sqlc.DeviceWriteAttempt, error) {
	return nil, nil
}
func (q stubReviewQuerier) ListActivePoolRemovals(context.Context, sqlc.ListActivePoolRemovalsParams) ([]sqlc.ListActivePoolRemovalsRow, error) {
	return nil, nil
}
func (q stubReviewQuerier) ListUnfinishedDeviceWriteCommands(context.Context, sqlc.ListUnfinishedDeviceWriteCommandsParams) ([]string, error) {
	return nil, nil
}
func (q stubReviewQuerier) GetPoolConfigurationRuntime(_ context.Context, p sqlc.GetPoolConfigurationRuntimeParams) (sqlc.GetPoolConfigurationRuntimeRow, error) {
	cls := q.deviceClass
	if cls == 0 {
		cls = commonpb.DeviceClass_DEVICE_CLASS_RIG
	}
	return sqlc.GetPoolConfigurationRuntimeRow{
		ID:               p.ID,
		DeviceIdentifier: "miner-1",
		WorkerName:       "rig-01",
		WorkerNameSet:    true,
		DriverName:       "antminer",
		Manufacturer:     "Bitmain",
		Model:            "Antminer S19",
		DeviceClass:      int32(cls),
		State:            "host",
		IdentityKeys:     []string{"serial:1"},
	}, nil
}
func (q stubReviewQuerier) IsDeviceFleetNodePaired(context.Context, sqlc.IsDeviceFleetNodePairedParams) (bool, error) {
	return q.fleetNodePaired, nil
}

func TestReviewerSV2BridgeSelectionAndGates(t *testing.T) {
	const sv2URL = "stratum2+tcp://v2.pool.example.com:3336/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72"
	scope := poolconfigurations.Scope{OrganizationID: 1}
	targets := []poolconfigurations.AssignmentTarget{{Kind: poolconfigurations.TargetDevice, ID: 42, DeviceID: 42}}
	slots := []poolconfigurations.Endpoint{{ID: "s1", URL: sv2URL, Username: "alice", WorkerTemplate: "{miner_name}"}}

	t.Run("activates SV2 bridge for local SV1 firmware", func(t *testing.T) {
		caps := stubCapabilities{sdk.CapabilityPoolConfig: true, sdk.CapabilityNativeStratumV2: false}
		reviewer := NewReviewer(stubAuthority{}, caps).WithSV2Bridge(stubSV2Bridge{available: true})
		assert.True(t, reviewer.BridgeEligible(t.Context(), "antminer", "Bitmain", "Antminer S19", false))

		approvals, err := reviewer.ReviewTargets(t.Context(), stubReviewQuerier{}, scope, 7, targets, slots)
		require.NoError(t, err)
		require.Len(t, approvals, 1)

		var b Binding
		require.NoError(t, json.Unmarshal([]byte(approvals[0].Binding), &b))
		assert.True(t, b.SV2Bridge)
		assert.Equal(t, []string{"alice.rig-01"}, b.Usernames)
	})

	t.Run("skips SV2 bridge when firmware supports native Stratum V2", func(t *testing.T) {
		caps := stubCapabilities{sdk.CapabilityPoolConfig: true, sdk.CapabilityNativeStratumV2: true}
		reviewer := NewReviewer(stubAuthority{}, caps).WithSV2Bridge(stubSV2Bridge{available: true})
		assert.False(t, reviewer.BridgeEligible(t.Context(), "asicrs", "Braiins", "Antminer S21", false))

		approvals, err := reviewer.ReviewTargets(t.Context(), stubReviewQuerier{}, scope, 7, targets, slots)
		require.NoError(t, err)
		var b Binding
		require.NoError(t, json.Unmarshal([]byte(approvals[0].Binding), &b))
		assert.False(t, b.SV2Bridge)
	})

	t.Run("rejects Fleet Node-paired SV1 miners with clear message", func(t *testing.T) {
		caps := stubCapabilities{sdk.CapabilityPoolConfig: true, sdk.CapabilityNativeStratumV2: false}
		reviewer := NewReviewer(stubAuthority{}, caps).WithSV2Bridge(stubSV2Bridge{available: true})
		assert.False(t, reviewer.BridgeEligible(t.Context(), "antminer", "Bitmain", "Antminer S19", true))

		_, err := reviewer.ReviewTargets(t.Context(), stubReviewQuerier{fleetNodePaired: true}, scope, 7, targets, slots)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "Fleet Node miners")
	})

	t.Run("rejects SV1 firmware when bridge is unavailable", func(t *testing.T) {
		caps := stubCapabilities{sdk.CapabilityPoolConfig: true, sdk.CapabilityNativeStratumV2: false}
		reviewer := NewReviewer(stubAuthority{}, caps).WithSV2Bridge(stubSV2Bridge{available: false})

		_, err := reviewer.ReviewTargets(t.Context(), stubReviewQuerier{}, scope, 7, targets, slots)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "native Stratum V2")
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

type stubRemovalQuerier struct {
	sqlc.Querier
	row sqlc.GetPoolRemovalRow
}

func (q stubRemovalQuerier) GetPoolRemoval(context.Context, sqlc.GetPoolRemovalParams) (sqlc.GetPoolRemovalRow, error) {
	return q.row, nil
}

func TestEnqueueRemovalRejectsKeepSettingsForSV2BridgedTarget(t *testing.T) {
	bindingBytes, err := json.Marshal(Binding{Version: 1, SV2Bridge: true})
	require.NoError(t, err)

	removalID := uuid.New()
	checker := &Checker{}
	principal := poolconfigurations.Principal{Scope: poolconfigurations.Scope{OrganizationID: 1}, ActorID: 7}

	cases := []struct {
		name           string
		clearSupported bool
		state          string
		wantSubstr     string
	}{
		{"clearable verified", true, "verified", "clear device pools or assign a different pool configuration first"},
		{"clearable different", true, "different", "clear device pools or assign a different pool configuration first"},
		{"non-clearable verified (stock antminer)", false, "verified", "assign a different pool configuration first"},
		{"non-clearable unavailable (offline antminer)", false, "unavailable", "assign a different pool configuration first"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q := stubRemovalQuerier{
				row: sqlc.GetPoolRemovalRow{
					RemovalID:         removalID,
					State:             "reviewed",
					ReviewedBinding:   string(bindingBytes),
					ClearSupported:    tc.clearSupported,
					VerificationState: tc.state,
				},
			}
			err := checker.EnqueueRemoval(t.Context(), q, principal, removalID.String(), true)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "Stratum V2 bridged assignment")
			assert.Contains(t, err.Error(), tc.wantSubstr)
		})
	}
}
