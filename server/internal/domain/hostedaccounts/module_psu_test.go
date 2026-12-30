package hostedaccounts

import (
	"fmt"
	"testing"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/stretchr/testify/require"
)

func TestModulePSUInvalidPowerWithdraws(t *testing.T) {
	for _, values := range [][]string{{"-1"}, {"null"}, {"3100", "-1"}, {"-1", "3100"}, {"3100", "null"}, {"null", "3100"}} {
		t.Run(fmt.Sprint(values), func(t *testing.T) {
			now := time.Now()
			var psu modulePsu
			for _, value := range values {
				require.NoError(t, psu.add(sqlc.ListHostedAccountModuleBoardsRow{ObservedAt: now, Health: []byte(fmt.Sprintf(`{"psuElectrical":{"inputPower":%s,"sampleAgeMs":0}}`, value))}, now, func(time.Time) (bool, error) { return true, nil }))
			}
			require.NotNil(t, psu.view())
			require.Nil(t, psu.view().InputPowerW)
		})
	}
}

func TestModulePSUNewSampleReplacesInvalidPower(t *testing.T) {
	now := time.Now()
	var psu modulePsu
	for index, value := range []string{"-1", "3100"} {
		require.NoError(t, psu.add(sqlc.ListHostedAccountModuleBoardsRow{ObservedAt: now.Add(time.Duration(index) * time.Millisecond), Health: []byte(fmt.Sprintf(`{"psuElectrical":{"inputPower":%s,"sampleAgeMs":0}}`, value))}, now, func(time.Time) (bool, error) { return true, nil }))
	}
	require.Equal(t, 3100.0, *psu.view().InputPowerW)
}
