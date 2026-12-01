package telemetry

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gomock "go.uber.org/mock/gomock"

	"github.com/block/proto-fleet/server/internal/domain/telemetry/models"
)

func TestSendCombinedMetricUpdate_ChecksDeviceOwnershipForEachUpdate(t *testing.T) {
	svc, dataStore, deviceStore := newSiteScopeService(t)
	query := models.StreamCombinedMetricsQuery{
		OrganizationID:   42,
		DeviceIDs:        []models.DeviceIdentifier{"device-a", "device-b"},
		MeasurementTypes: []models.MeasurementType{models.MeasurementTypeHashrate},
		Granularity:      time.Minute,
		UpdateInterval:   time.Minute,
	}

	// device-b leaves the org between the two updates.
	gomock.InOrder(
		deviceStore.EXPECT().
			FilterDeviceIdentifiersByOrg(gomock.Any(), []string{"device-a", "device-b"}, int64(42)).
			Return([]string{"device-a", "device-b"}, nil),
		deviceStore.EXPECT().
			FilterDeviceIdentifiersByOrg(gomock.Any(), []string{"device-a", "device-b"}, int64(42)).
			Return([]string{"device-a"}, nil),
	)
	var queried [][]models.DeviceIdentifier
	dataStore.EXPECT().
		GetCombinedMetrics(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, q models.CombinedMetricsQuery) (models.CombinedMetric, error) {
			queried = append(queried, q.DeviceIDs)
			return models.CombinedMetric{}, nil
		}).
		Times(2)

	updates := make(chan models.CombinedMetric, 2)
	require.NoError(t, svc.sendCombinedMetricUpdate(t.Context(), updates, query, time.Minute))
	require.NoError(t, svc.sendCombinedMetricUpdate(t.Context(), updates, query, time.Minute))

	assert.Equal(t, [][]models.DeviceIdentifier{{"device-a", "device-b"}, {"device-a"}}, queried)
}

func TestCombinedMetrics_OwnershipLookupErrorStopsTheRead(t *testing.T) {
	lookupErr := errors.New("device lookup failed")
	devices := []models.DeviceIdentifier{"device-a"}

	t.Run("GetCombinedMetrics", func(t *testing.T) {
		svc, dataStore, deviceStore := newSiteScopeService(t)
		deviceStore.EXPECT().
			FilterDeviceIdentifiersByOrg(gomock.Any(), []string{"device-a"}, int64(42)).
			Return(nil, lookupErr)
		dataStore.EXPECT().GetCombinedMetrics(gomock.Any(), gomock.Any()).Times(0)

		_, err := svc.GetCombinedMetrics(t.Context(), models.CombinedMetricsQuery{OrganizationID: 42, DeviceIDs: devices})

		require.ErrorIs(t, err, lookupErr)
	})

	t.Run("stream update", func(t *testing.T) {
		svc, dataStore, deviceStore := newSiteScopeService(t)
		deviceStore.EXPECT().
			FilterDeviceIdentifiersByOrg(gomock.Any(), []string{"device-a"}, int64(42)).
			Return(nil, lookupErr)
		dataStore.EXPECT().GetCombinedMetrics(gomock.Any(), gomock.Any()).Times(0)

		updates := make(chan models.CombinedMetric, 1)
		err := svc.sendCombinedMetricUpdate(t.Context(), updates, models.StreamCombinedMetricsQuery{
			OrganizationID: 42,
			DeviceIDs:      devices,
			Granularity:    time.Minute,
			UpdateInterval: time.Minute,
		}, time.Minute)

		require.ErrorIs(t, err, lookupErr)
		assert.Empty(t, updates)
	})
}
