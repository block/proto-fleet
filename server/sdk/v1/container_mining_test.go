package sdk

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestContainerMiningRequestRejectsIgnoredFieldsAndInvalidPower(t *testing.T) {
	for _, r := range []ContainerMiningRequest{
		{Action: "status"}, {Action: "power_target"},
		{Action: "set_mining", Mining: new(false)}, {Action: ContainerMiningResume}, {Action: ContainerMiningSleep},
		{Action: "set_power_target", Power: &ContainerPowerTarget{Watts: 100000, PerformanceMode: "PERFORMANCE_MODE_EFFICIENCY", BalanceBays: new(false)}},
	} {
		require.NoError(t, r.Validate())
	}
	for _, r := range []ContainerMiningRequest{
		{}, {Action: "start"}, {Action: "set_mining"},
		{Action: "status", Mining: new(true)}, {Action: ContainerMiningResume, Mining: new(true)}, {Action: ContainerMiningSleep, Mining: new(false)},
		{Action: "power_target", Power: &ContainerPowerTarget{Watts: 5}},
		{Action: "set_mining", Mining: new(true), Power: &ContainerPowerTarget{Watts: 5}},
		{Action: "set_power_target", Power: &ContainerPowerTarget{Watts: 0}},
		{Action: "set_power_target", Power: &ContainerPowerTarget{Watts: math.Inf(1)}},
		{Action: "set_power_target", Power: &ContainerPowerTarget{Watts: math.NaN()}},
		{Action: "set_power_target", Power: &ContainerPowerTarget{Watts: 5, PerformanceMode: "unknown"}},
	} {
		require.Error(t, r.Validate(), "%+v", r)
	}
}

func TestContainerMiningResultsRequireExplicitObservation(t *testing.T) {
	for _, tc := range []struct{ action, payload string }{
		{"status", `{}`}, {"status", `{"status":{}}`}, {"status", `{"status":{"mining":null}}`},
		{"power_target", `{"power":{}}`}, {"power_target", `{"power":{"watts":null}}`},
	} {
		_, err := DecodeContainerMiningResult([]byte(tc.payload), ContainerMiningRequest{Action: tc.action})
		require.Error(t, err)
	}
	_, err := DecodeContainerMiningResult([]byte(`{"status":{"mining":false}}`), ContainerMiningRequest{Action: "status"})
	require.NoError(t, err)
	_, err = DecodeContainerMiningResult([]byte(`{"power":{"watts":0}}`), ContainerMiningRequest{Action: "power_target"})
	require.NoError(t, err)
}

func TestContainerMiningWriteResults(t *testing.T) {
	for _, action := range []string{"set_mining", "set_power_target", ContainerMiningResume, ContainerMiningSleep} {
		t.Run(action, func(t *testing.T) {
			request := ContainerMiningRequest{Action: action}
			result, err := DecodeContainerMiningResult([]byte(`{}`), request)
			require.NoError(t, err)
			require.Equal(t, ContainerMiningResult{}, result)
			for _, payload := range []string{
				`{"status":{"mining":false}}`, `{"power":{"watts":0}}`,
				`{"unknown":true}`, `{`, `{} {}`,
			} {
				_, err := DecodeContainerMiningResult([]byte(payload), request)
				require.Error(t, err, payload)
			}
		})
	}
}

func TestContainerGroupCurtailNeedsUpdate(t *testing.T) {
	for version, want := range map[string]bool{
		"0.2.35": true, "v0.2.35": true, "0.1.99": true, "v0.2.35-7-g1a2b3c4": true,
		"0.2.36": false, "v0.2.36": false, "0.3.0": false, "1.0.0": false, "v0.2.36-5-g1a2b3c4": false,
		"": false, "dev": false, "docker": false, "1a2b3c4": false,
	} {
		require.Equal(t, want, ContainerGroupCurtailNeedsUpdate(version), version)
	}
}
