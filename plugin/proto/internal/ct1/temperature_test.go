package ct1

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPlausibleTemperatureBounds(t *testing.T) {
	for _, bounds := range []temperatureBounds{coolantTemperatureC, componentTemperatureC} {
		for _, v := range []float64{bounds.min, -40, -0.5, 0, 25, bounds.max} {
			require.Equal(t, &v, bounds.plausible(&v), "%v", v)
		}
		for _, v := range []float64{-69, bounds.min - 0.1, bounds.max + 0.1, math.NaN(), math.Inf(1), math.Inf(-1)} {
			require.Nil(t, bounds.plausible(&v), "%v", v)
		}
		require.Nil(t, bounds.plausible(nil))
	}
}

func TestImplausibleBoardTemperatureIsAbsent(t *testing.T) {
	now := time.Now().UTC()
	board := func(temperature float64) Board {
		return Board{MACAddress: "a", MiningState: miningStateMining, Health: &Health{Timestamp: now, Hashrate: new(100.0), AverageAsicTemperatureC: &temperature}}
	}
	for _, tc := range []struct {
		temperature float64
		want        *float64
	}{{-69, nil}, {151, nil}, {-20, new(-20.0)}, {55, new(55.0)}} {
		b := board(tc.temperature)
		got := hashboardObservations([]Slot{{Occupied: true, Hashboard: &b}}, now)
		require.Equal(t, tc.want, got[0].TemperatureC, "%v", tc.temperature)
		require.NotNil(t, got[0].HashrateHS, "other readings of the same board remain")
	}

	// A module mean needs every board, so one implausible board withdraws it
	// exactly as a missing reading does.
	require.Nil(t, moduleMetrics([]Board{board(-69), board(55)}, now).TemperatureC)
	require.Equal(t, 17.5, *moduleMetrics([]Board{board(-20), board(55)}, now).TemperatureC)
}

func TestImplausiblePlantTemperaturesAreAbsent(t *testing.T) {
	now := time.Now().UTC()
	var response plantResponse
	require.NoError(t, json.Unmarshal([]byte(`{"plant":{"inletTemperatureC":-69,"outletTemperatureC":-30,"dryCoolerInletTemperatureC":121,"totalPowerW":5000}}`), &response))
	response.Timestamp = now
	got := response.observation(now)
	require.Nil(t, got.InletTemperatureC)
	require.Equal(t, new(-30.0), got.OutletTemperatureC)
	require.Nil(t, got.DryCoolerInletTemperatureC)
	require.Equal(t, new(5000.0), got.TotalPowerW)
}
