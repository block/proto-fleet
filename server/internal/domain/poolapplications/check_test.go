package poolapplications

import (
	"testing"

	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
)

func TestCheckBoardPoolsRequiresUnambiguousSettledMatchingSettings(t *testing.T) {
	expected := []poolconfigurations.PoolReading{{Priority: 0, URL: "stratum+tcp://pool.example", Username: "worker"}}
	for _, tc := range []struct {
		name, state string
		modify      func(*sdk.MiningGroupResult)
	}{
		{"unsupported", "applied_unverified", func(r *sdk.MiningGroupResult) { r.Supported = false }},
		{"custom tuning with matching pools", "verified", func(r *sdk.MiningGroupResult) { r.Groups[0].CustomPolicy = true }},
		{"custom tuning with wrong worker", "different", func(r *sdk.MiningGroupResult) {
			r.Groups[0].CustomPolicy = true
			r.Groups[0].Pools[0].Username = "changed"
		}},
		{"matching", "verified", func(*sdk.MiningGroupResult) {}},
		{"redacted endpoint", "applied_unverified", func(r *sdk.MiningGroupResult) {
			r.Groups[0].Pools[0].URLRedacted = true
		}},
		{"redacted endpoint with different worker", "different", func(r *sdk.MiningGroupResult) {
			r.Groups[0].Pools[0].URLRedacted = true
			r.Groups[0].Pools[0].Username = "changed"
		}},
		{"manual edit", "different", func(r *sdk.MiningGroupResult) { r.Groups[0].Pools[0].Username = "changed" }},
		{"pending", "applied_unverified", func(r *sdk.MiningGroupResult) { r.Pending = true }},
		{"disabled", "applied_unverified", func(r *sdk.MiningGroupResult) { r.Enabled = false }},
		{"suspended", "applied_unverified", func(r *sdk.MiningGroupResult) { r.Suspended = true }},
		{"missing board", "applied_unverified", func(r *sdk.MiningGroupResult) { r.Groups[0].MACs = nil }},
		{"duplicate membership", "applied_unverified", func(r *sdk.MiningGroupResult) { r.Groups = append(r.Groups, r.Groups[0]) }},
		{"disabled pool", "different", func(r *sdk.MiningGroupResult) { r.Groups[0].Pools[0].Enabled = false }},
		{"weighted pool", "different", func(r *sdk.MiningGroupResult) { r.Groups[0].Pools[0].ShareWeight = new(float64) }},
		{"priority differs", "different", func(r *sdk.MiningGroupResult) { r.Groups[0].Pools[0].Priority = 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := sdk.MiningGroupResult{Supported: true, Enabled: true, Groups: []sdk.MiningGroup{{MACs: []string{"mac"}, Pools: []sdk.MiningGroupPool{{URL: expected[0].URL, Username: expected[0].Username, Enabled: true}}}}}
			tc.modify(&r)
			state, _, _ := CheckBoardPools(r, "mac", expected)
			require.Equal(t, tc.state, state)
		})
	}
}

func TestReportedBoardPoolsPreservesSettingsForDisplay(t *testing.T) {
	observed := sdk.MiningGroupResult{Supported: true, Enabled: true, Groups: []sdk.MiningGroup{{MACs: []string{"board"}, CustomPolicy: true, Pools: []sdk.MiningGroupPool{
		{Priority: 1, URL: "backup", Username: "worker", Enabled: false, ShareWeight: new(float64)},
		{Priority: 0, URL: "primary", Username: "worker", Enabled: true},
	}}}}
	readback := reportedBoardPools(observed, "board")
	require.True(t, readback.UnsupportedPoolSettings)
	require.True(t, readback.Available, "weighted and disabled settings remain visible even though they cannot verify a configuration")
	require.Equal(t, []poolconfigurations.PoolReading{{Priority: 0, URL: "primary", Username: "worker"}, {Priority: 1, URL: "backup", Username: "worker"}}, readback.Pools)
	observed.Groups = append(observed.Groups, observed.Groups[0])
	readback = reportedBoardPools(observed, "board")
	require.False(t, readback.Available, "ambiguous membership is not a reliable readback")
	state, _, _ := CheckBoardPools(observed, "board", readback.Pools)
	require.Equal(t, resultUnverified, state, "ambiguous membership cannot establish a reliable policy comparison")
}

func TestCheckBoardPoolsPreservesReadablePolicyMismatches(t *testing.T) {
	for _, policy := range []string{"weighted", "disabled"} {
		t.Run(policy, func(t *testing.T) {
			expected := []poolconfigurations.PoolReading{{Priority: 0, URL: "stratum+tcp://pool.example", Username: "worker"}}
			observed := sdk.MiningGroupResult{Supported: true, Enabled: true, Groups: []sdk.MiningGroup{{MACs: []string{"mac"}, Pools: []sdk.MiningGroupPool{{Priority: 0, URL: expected[0].URL, Username: expected[0].Username, Enabled: true}}}}}
			observed.Groups[0].CustomPolicy = true
			switch policy {
			case "weighted":
				observed.Groups[0].Pools[0].ShareWeight = new(float64)
			case "disabled":
				observed.Groups[0].Pools[0].Enabled = false
			}
			state, code, reported := CheckBoardPools(observed, "mac", expected)
			require.Equal(t, resultDifferent, state)
			require.Equal(t, codeSettingsDiffer, code)
			require.Equal(t, expected, reported, "a policy mismatch must retain readable URLs and usernames")

			observed.Groups = append(observed.Groups, observed.Groups[0])
			state, code, reported = CheckBoardPools(observed, "mac", expected)
			require.Equal(t, resultUnverified, state, "ambiguous membership cannot supply reliable readback")
			require.Equal(t, codeReadbackUnavailable, code)
			require.Empty(t, reported)
		})
	}
}

func TestCheckBoardPoolsRedactedEndpoints(t *testing.T) {
	const endpoint = "stratum+tcp://pool.example:3333"
	for _, tc := range []struct {
		name, expected, reported string
		different                bool
	}{
		{"different host", endpoint, "stratum+tcp://other.example:3333", true},
		{"different scheme", endpoint, "stratum+ssl://pool.example:3333", true},
		{"different port", endpoint, "stratum+tcp://pool.example:4444", true},
		{"shorthand with different host", endpoint, "other.example:3333", true},
		{"different host without port", endpoint, "stratum+tcp://other.example", true},
		{"different IPv6 address", "stratum+tcp://[2001:db8::1]:3333", "[2001:db8::2]:3333", true},
		{"same IPv6 address", "stratum+tcp://[2001:db8::1]:3333", "[2001:0db8:0:0:0:0:0:1]:3333", false},
		{"same endpoint", endpoint, endpoint, false},
		{"same host and port", endpoint, "STRATUM+TCP://POOL.example:03333", false},
		{"unknown scheme", "stratum+ssl://pool.example:3333", "pool.example:3333", false},
		{"unknown port", endpoint, "stratum+tcp://pool.example", false},
		{"unspecified expected port", "stratum+tcp://pool.example", endpoint, false},
		{"hidden path", "stratum2+tcp://pool.example:3333/key", "stratum2+tcp://pool.example:3333", false},
		{"empty", endpoint, "", false},
		{"missing host", endpoint, "stratum+ssl://:4444", false},
		{"malformed", endpoint, "stratum+tcp://[bad", false},
		{"invalid port", endpoint, "pool.example:70000", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expected := []poolconfigurations.PoolReading{{URL: tc.expected, Username: "worker"}}
			observed := sdk.MiningGroupResult{Supported: true, Enabled: true, Groups: []sdk.MiningGroup{{
				ID: "default", MACs: []string{"board"}, Pools: []sdk.MiningGroupPool{{
					URL: tc.reported, URLRedacted: true, Username: "worker", Enabled: true,
				}},
			}}}
			state, code, reported := CheckBoardPools(observed, "board", expected)
			if tc.different {
				require.Equal(t, resultDifferent, state)
				require.Equal(t, codeSettingsDiffer, code)
			} else {
				require.Equal(t, resultUnverified, state)
				require.Equal(t, codeReadbackUnavailable, code)
			}
			require.Len(t, reported, 1)
			require.True(t, reported[0].URLRedacted)
			require.Equal(t, tc.reported, reported[0].URL)
		})
	}
}

func TestCheckBoardPoolsRedactedPrimaryDoesNotHideBackupMismatch(t *testing.T) {
	expected := []poolconfigurations.PoolReading{
		{URL: "stratum+tcp://primary.example", Username: "worker"},
		{Priority: 1, URL: "stratum+tcp://backup.example", Username: "worker"},
	}
	observed := sdk.MiningGroupResult{Supported: true, Enabled: true, Groups: []sdk.MiningGroup{{
		ID: "default", MACs: []string{"board"}, Pools: []sdk.MiningGroupPool{
			{URL: expected[0].URL, URLRedacted: true, Username: "worker", Enabled: true},
			{Priority: 1, URL: "stratum+tcp://other.example", URLRedacted: true, Username: "worker", Enabled: true},
		},
	}}}
	state, code, _ := CheckBoardPools(observed, "board", expected)
	require.Equal(t, resultDifferent, state)
	require.Equal(t, codeSettingsDiffer, code)
}
