package poolconfigurations

import (
	"testing"

	domain "github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
	"github.com/stretchr/testify/require"
)

func TestCheckResponseRedactsDevicePoolURLs(t *testing.T) {
	const raw = "stratum+tcp://owner:secret@pool.example:3333/private?token=key#worker"
	result := domain.CheckResult{UnsupportedPoolSettings: true, Reported: []domain.PoolReading{
		{Priority: 1, URL: raw, Username: "worker"},
		{Priority: 2, URL: "backup.example:3333"},
	}}
	response := checkResponse(result)
	require.True(t, response.UnsupportedPoolSettings)
	require.True(t, response.ReportedUrlRedacted)
	require.Len(t, response.Reported, 2)
	require.Equal(t, "stratum+tcp://pool.example:3333", response.Reported[0].Url)
	require.Equal(t, "worker", response.Reported[0].Username)
	require.Equal(t, "backup.example:3333", response.Reported[1].Url)
	require.Equal(t, raw, result.Reported[0].URL)
}
