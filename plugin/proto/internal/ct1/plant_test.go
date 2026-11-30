package ct1

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	mdk "github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestDryCoolerTemperatureIsDedicatedOptionalReading(t *testing.T) {
	now := time.Now().UTC()
	for _, tc := range []struct {
		body string
		want *float64
	}{
		{`{"plant":{"inletTemperatureC":45,"dryCoolerInletTemperatureC":0}}`, new(0.0)},
		{`{"plant":{"inletTemperatureC":45,"dryCoolerInletTemperatureC":48.2}}`, new(48.2)},
		{`{"plant":{"inletTemperatureC":45}}`, nil},
	} {
		var response plantResponse
		require.NoError(t, json.Unmarshal([]byte(tc.body), &response))
		response.Timestamp = now
		require.Equal(t, tc.want, response.observation(now).DryCoolerInletTemperatureC)
		response.Timestamp = now.Add(-3 * time.Minute)
		require.Nil(t, response.observation(now))
	}
}

func TestMeterEnergyCountersKeepOnlyReadingsAMeterCanProduce(t *testing.T) {
	now := time.Now().UTC()
	health := func(facility *float64, pdus ...*mdk.PlantPowerDistribution) *mdk.GetContainerHealthResponse {
		return &mdk.GetContainerHealthResponse{Timestamp: timestamppb.New(now), Plant: &mdk.PlantHealth{ActiveEnergyKwh: facility}, PowerDistributions: pdus}
	}
	pdu := func(id string, power, energy *float64) *mdk.PlantPowerDistribution {
		return &mdk.PlantPowerDistribution{ComponentId: id, ActivePowerW: power, ActiveEnergyKwh: energy}
	}

	got := plantObservation(health(new(1234567.5), pdu("pdu-1", new(42000.0), new(9876.25)), pdu("pdu-2", nil, nil))).observation(now)
	require.Equal(t, new(1234567.5), got.ActiveEnergyKWh)
	require.Equal(t, []sdk.ContainerPowerDistribution{
		{ComponentID: "pdu-1", ActivePowerW: new(42000.0), ActiveEnergyKWh: new(9876.25)},
		{ComponentID: "pdu-2"},
	}, got.PowerDistributions)

	// Zero is a reading: it shows a reset or a failed read, so it must arrive.
	got = plantObservation(health(new(0.0), pdu("pdu-1", new(0.0), new(0.0)))).observation(now)
	require.Equal(t, new(0.0), got.ActiveEnergyKWh)
	require.Equal(t, []sdk.ContainerPowerDistribution{{ComponentID: "pdu-1", ActivePowerW: new(0.0), ActiveEnergyKWh: new(0.0)}}, got.PowerDistributions)

	for _, invalid := range []float64{-1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		got = plantObservation(health(&invalid, pdu("pdu-1", &invalid, &invalid))).observation(now)
		require.Nil(t, got.ActiveEnergyKWh)
		require.Equal(t, []sdk.ContainerPowerDistribution{{ComponentID: "pdu-1"}}, got.PowerDistributions)
	}

	// A counter without a meter identity cannot be attributed.
	got = plantObservation(health(nil, pdu("", new(1.0), new(2.0)))).observation(now)
	require.Nil(t, got.ActiveEnergyKWh)
	require.Empty(t, got.PowerDistributions)

	stale := health(new(1.0), pdu("pdu-1", new(1.0), new(2.0)))
	stale.Timestamp = timestamppb.New(now.Add(-3 * time.Minute))
	require.Nil(t, plantObservation(stale).observation(now))
}
