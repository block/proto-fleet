package fleetimport

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestGroupDeviceIDs(t *testing.T) {
	minerMapping := map[string]string{"1": "device-1", "2": "device-2", "3": "device-3"}

	tests := []struct {
		name           string
		rackDeviceIDs  []string
		minerSourceIDs []string
		expected       []string
	}{
		{
			name:          "rack members only",
			rackDeviceIDs: []string{"device-1", "device-2"},
			expected:      []string{"device-1", "device-2"},
		},
		{
			name:           "direct members only",
			minerSourceIDs: []string{"2", "3"},
			expected:       []string{"device-2", "device-3"},
		},
		{
			name:           "a device in the two sources occurs one time",
			rackDeviceIDs:  []string{"device-1"},
			minerSourceIDs: []string{"1", "2", "2"},
			expected:       []string{"device-1", "device-2"},
		},
		{
			name:           "a miner that is not a paired device is ignored",
			minerSourceIDs: []string{"not-paired", "3"},
			expected:       []string{"device-3"},
		},
		{
			name:           "no paired member",
			minerSourceIDs: []string{"not-paired"},
			expected:       []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, groupDeviceIDs(tt.rackDeviceIDs, tt.minerSourceIDs, minerMapping))
		})
	}
}
