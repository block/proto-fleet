package driver

import (
	"errors"
	"syscall"
	"testing"
	"time"

	"github.com/block/proto-fleet/plugin/antminer/internal/types"
	"github.com/block/proto-fleet/plugin/antminer/pkg/antminer"
	"github.com/block/proto-fleet/plugin/antminer/pkg/antminer/mocks"
	"github.com/block/proto-fleet/plugin/antminer/pkg/antminer/rpc"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

const (
	testIPAddress     = "192.168.1.100"
	correctPort       = "4028"
	driverTestVersion = "v1"
	driverTestName    = "antminer"
)

// createMockClientFactory creates a simple mock client factory for tests that don't need actual client functionality
func createMockClientFactory() types.ClientFactory {
	return types.ClientFactory(func(_ string, _, _ int32, _ string) (antminer.AntminerClient, error) {
		return nil, nil // Not used in basic tests
	})
}

func TestNew(t *testing.T) {
	d, err := New(createMockClientFactory())
	require.NoError(t, err)
	require.NotNil(t, d)
	assert.NotNil(t, d.clientFactory)
}

func TestHandshake(t *testing.T) {
	d, err := New(createMockClientFactory())
	require.NoError(t, err)

	ctx := t.Context()
	identifier, err := d.Handshake(ctx)
	require.NoError(t, err)

	assert.Equal(t, driverTestName, identifier.DriverName)
	assert.Equal(t, driverTestVersion, identifier.APIVersion)
}

func TestDescribeDriver(t *testing.T) {
	d, err := New(createMockClientFactory())
	require.NoError(t, err)

	ctx := t.Context()
	identifier, capabilities, err := d.DescribeDriver(ctx)
	require.NoError(t, err)

	// Verify identifier
	assert.Equal(t, driverTestName, identifier.DriverName)
	assert.Equal(t, driverTestVersion, identifier.APIVersion)

	// Check that required capabilities are present
	assert.True(t, capabilities[sdk.CapabilityPollingHost])
	assert.True(t, capabilities[sdk.CapabilityDiscovery])
	assert.True(t, capabilities[sdk.CapabilityPairing])

	// Check command capabilities
	assert.True(t, capabilities[sdk.CapabilityReboot])
	assert.True(t, capabilities[sdk.CapabilityMiningStart])
	assert.True(t, capabilities[sdk.CapabilityMiningStop])
	assert.True(t, capabilities[sdk.CapabilityCurtailFull])
	assert.False(t, capabilities[sdk.CapabilityCurtailEfficiency])
	assert.True(t, capabilities[sdk.CapabilityLEDBlink])
	assert.False(t, capabilities[sdk.CapabilityFactoryReset])
	assert.False(t, capabilities[sdk.CapabilityCoolingModeAir])
	assert.False(t, capabilities[sdk.CapabilityCoolingModeImmerse])
	assert.True(t, capabilities[sdk.CapabilityPoolConfig])
	assert.True(t, capabilities[sdk.CapabilityPoolPriority])
	assert.True(t, capabilities[sdk.CapabilityLogsDownload])

	// Power mode is model-specific, base is false
	assert.False(t, capabilities[sdk.CapabilityPowerModeEfficiency])

	// Check telemetry capabilities
	assert.True(t, capabilities[sdk.CapabilityRealtimeTelemetry])
	assert.False(t, capabilities[sdk.CapabilityHistoricalData])

	// Check firmware capabilities
	assert.True(t, capabilities[sdk.CapabilityFirmware])
	assert.False(t, capabilities[sdk.CapabilityOTAUpdate])
	assert.True(t, capabilities[sdk.CapabilityManualUpload])

	// Check authentication capabilities
	assert.True(t, capabilities[sdk.CapabilityBasicAuth])

	// Check that unsupported capabilities are false
	assert.False(t, capabilities[sdk.CapabilityPollingPlugin])
	assert.False(t, capabilities[sdk.CapabilityBatchStatus])
	assert.False(t, capabilities[sdk.CapabilityStreaming])
}

func TestGetCapabilitiesForModel(t *testing.T) {
	d, err := New(createMockClientFactory())
	require.NoError(t, err)

	ctx := t.Context()

	tests := []struct {
		name                      string
		model                     string
		expectedEfficiencySupport bool
	}{
		// S17 series - supports efficiency mode
		{
			name:                      "S17 base model",
			model:                     "Antminer S17",
			expectedEfficiencySupport: true,
		},
		{
			name:                      "S17 Pro",
			model:                     "Antminer S17 Pro",
			expectedEfficiencySupport: true,
		},
		{
			name:                      "S17+",
			model:                     "Antminer S17+",
			expectedEfficiencySupport: true,
		},
		// S19 series - supports efficiency mode
		{
			name:                      "S19 base model",
			model:                     "Antminer S19",
			expectedEfficiencySupport: true,
		},
		{
			name:                      "S19 Pro",
			model:                     "Antminer S19 Pro",
			expectedEfficiencySupport: true,
		},
		{
			name:                      "S19j Pro",
			model:                     "Antminer S19j Pro",
			expectedEfficiencySupport: true,
		},
		{
			name:                      "S19 XP",
			model:                     "Antminer S19 XP",
			expectedEfficiencySupport: true,
		},
		// T17 series - supports efficiency mode
		{
			name:                      "T17 base model",
			model:                     "Antminer T17",
			expectedEfficiencySupport: true,
		},
		{
			name:                      "T17+",
			model:                     "Antminer T17+",
			expectedEfficiencySupport: true,
		},
		// T19 series - supports efficiency mode
		{
			name:                      "T19 base model",
			model:                     "Antminer T19",
			expectedEfficiencySupport: true,
		},
		// S21 series - does NOT support efficiency mode
		{
			name:                      "S21 base model",
			model:                     "Antminer S21",
			expectedEfficiencySupport: false,
		},
		{
			name:                      "S21 Pro",
			model:                     "Antminer S21 Pro",
			expectedEfficiencySupport: false,
		},
		{
			name:                      "S21 Hyd",
			model:                     "Antminer S21 Hyd",
			expectedEfficiencySupport: false,
		},
		// T21 series - does NOT support efficiency mode
		{
			name:                      "T21 base model",
			model:                     "Antminer T21",
			expectedEfficiencySupport: false,
		},
		{
			name: "S15 unsupported model", model: "Antminer S15", expectedEfficiencySupport: false,
		},
		{
			name: "Unknown", model: "Unknown", expectedEfficiencySupport: false,
		},
		// Unknown models - default to not supported (safe default)
		{
			name:                      "Unknown model",
			model:                     "Antminer X99",
			expectedEfficiencySupport: false,
		},
		{
			name:                      "Non-Antminer model",
			model:                     "Whatsminer M50",
			expectedEfficiencySupport: false,
		},
		{
			name:                      "Empty model",
			model:                     "",
			expectedEfficiencySupport: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			caps := d.GetCapabilitiesForModel(ctx, "Bitmain", tt.model)
			require.NotNil(t, caps)
			assert.Equal(t, tt.expectedEfficiencySupport, caps[sdk.CapabilityPowerModeEfficiency],
				"model %q should have efficiency support = %v", tt.model, tt.expectedEfficiencySupport)
		})
	}
}

func TestDiscoverDevice_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockClient := mocks.NewMockAntminerClient(ctrl)

	// Create driver with mock client factory
	d, err := New(func(host string, rpcPort, webPort int32, urlScheme string) (antminer.AntminerClient, error) {
		// Verify the parameters passed to the factory
		assert.Equal(t, testIPAddress, host)
		assert.Equal(t, int32(4028), rpcPort)
		assert.Equal(t, int32(80), webPort)
		assert.Equal(t, "http", urlScheme)
		return mockClient, nil
	})
	require.NoError(t, err)

	// Set up mock expectations
	mockClient.EXPECT().
		GetVersion(gomock.Any()).
		Return(&rpc.VersionResponse{
			Status: []rpc.StatusInfo{{
				Status: "S",
				When:   time.Now().Unix(),
				Code:   1,
				Msg:    "Success",
			}},
			Version: []rpc.VersionInfo{{
				BMMiner:     "2.0.0",
				API:         "3.1",
				Miner:       "S19j Pro",
				CompileTime: "2023-01-01 00:00:00",
				Type:        "Antminer S19j Pro",
			}},
			ID: 1,
		}, nil)

	mockClient.EXPECT().
		Close().
		Times(1)

	// Test discovery
	ctx := t.Context()
	result, err := d.DiscoverDevice(ctx, testIPAddress, correctPort)
	require.NoError(t, err)

	// Verify results
	assert.Equal(t, testIPAddress, result.Host)
	assert.Equal(t, int32(4028), result.Port)
	assert.Equal(t, "http", result.URLScheme)
	assert.Equal(t, "Antminer S19j Pro", result.Model)
	assert.Equal(t, "Bitmain", result.Manufacturer)
}

func TestDiscoverDevice_WrongPort(t *testing.T) {
	d, err := New(createMockClientFactory())
	require.NoError(t, err)

	ctx := t.Context()
	_, err = d.DiscoverDevice(ctx, testIPAddress, "80")
	require.Error(t, err)
	var sdkErr sdk.SDKError
	assert.ErrorAs(t, err, &sdkErr)
	assert.Equal(t, sdk.ErrCodeDeviceNotFound, sdkErr.Code)
}

func TestDiscoverDevice_InvalidPort(t *testing.T) {
	d, err := New(createMockClientFactory())
	require.NoError(t, err)

	ctx := t.Context()
	_, err = d.DiscoverDevice(ctx, testIPAddress, "invalid")
	require.Error(t, err)
	// The driver validates port is 4028, so it will fail with device not found error
	var sdkErr sdk.SDKError
	assert.ErrorAs(t, err, &sdkErr)
	assert.Equal(t, sdk.ErrCodeDeviceNotFound, sdkErr.Code)
}

func TestDiscoverDevice_NotAntminer(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockClient := mocks.NewMockAntminerClient(ctrl)

	d, err := New(func(_ string, _, _ int32, _ string) (antminer.AntminerClient, error) {
		return mockClient, nil
	})
	require.NoError(t, err)

	// Set up mock expectations for non-Antminer device
	mockClient.EXPECT().
		GetVersion(gomock.Any()).
		Return(&rpc.VersionResponse{
			Status: []rpc.StatusInfo{{
				Status: "S",
				When:   time.Now().Unix(),
				Code:   1,
				Msg:    "Success",
			}},
			Version: []rpc.VersionInfo{{
				BMMiner: "1.0.0",
				API:     "3.0",
				Miner:   "Unknown",
				Type:    "OtherMiner", // Not an Antminer
			}},
			ID: 1,
		}, nil)

	mockClient.EXPECT().
		Close().
		Times(1)

	// Test discovery
	_, err = d.DiscoverDevice(t.Context(), testIPAddress, correctPort)
	require.Error(t, err)
	var sdkErr sdk.SDKError
	assert.ErrorAs(t, err, &sdkErr)
	assert.Equal(t, sdk.ErrCodeDeviceNotFound, sdkErr.Code)
}

func TestDiscoverDevice_RejectsNonStockFirmware(t *testing.T) {
	tests := []struct {
		name     string
		bmminer  string
		miner    string
		luxminer string
	}{
		{name: "luxos in BMMiner", bmminer: "LuxOS 2.1.0"},
		{name: "braiins in BMMiner", bmminer: "Braiins OS+ 22.08"},
		{name: "vnish in BMMiner", bmminer: "VNish 1.2.7"},
		{name: "luxos in Miner fallback", miner: "luxos-1.0"},
		{name: "marathon in BMMiner", bmminer: "MARAFW_1.0.0"},
		// LuxOS reports firmware in a custom "LUXminer" field; BMMiner is empty
		// and Miner contains only a bare version number with no recognizable marker.
		{name: "luxos via LUXminer field", luxminer: "2025.4.8.220305-57b389c7", miner: "2025.4.8.220305"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			mockClient := mocks.NewMockAntminerClient(ctrl)

			d, err := New(func(_ string, _, _ int32, _ string) (antminer.AntminerClient, error) {
				return mockClient, nil
			})
			require.NoError(t, err)

			mockClient.EXPECT().
				GetVersion(gomock.Any()).
				Return(&rpc.VersionResponse{
					Status: []rpc.StatusInfo{{
						Status: "S",
						When:   time.Now().Unix(),
						Code:   1,
						Msg:    "Success",
					}},
					Version: []rpc.VersionInfo{{
						BMMiner:  tt.bmminer,
						LUXminer: tt.luxminer,
						API:      "3.1",
						Miner:    tt.miner,
						Type:     "Antminer S19",
					}},
					ID: 1,
				}, nil)

			mockClient.EXPECT().
				Close().
				Times(1)

			// Act
			_, err = d.DiscoverDevice(t.Context(), testIPAddress, correctPort)

			// Assert
			require.Error(t, err)
			var sdkErr sdk.SDKError
			assert.ErrorAs(t, err, &sdkErr)
			assert.Equal(t, sdk.ErrCodeDeviceNotFound, sdkErr.Code)
		})
	}
}

func TestDiscoverDevice_Failures(t *testing.T) {
	for _, stage := range []string{"create_client", "get_version"} {
		t.Run(stage, func(t *testing.T) {
			failure := errors.New("controlled discovery failure")
			client := mocks.NewMockAntminerClient(gomock.NewController(t))
			d, err := New(func(_ string, _, _ int32, _ string) (antminer.AntminerClient, error) {
				if stage == "create_client" {
					return nil, failure
				}
				return client, nil
			})
			require.NoError(t, err)
			wantMessage := "failed to create client"
			if stage == "get_version" {
				client.EXPECT().GetVersion(gomock.Any()).Return(nil, failure)
				client.EXPECT().Close()
				wantMessage = "failed to get version info"
			}
			_, err = d.DiscoverDevice(t.Context(), testIPAddress, correctPort)
			require.ErrorIs(t, err, failure)
			assert.Contains(t, err.Error(), wantMessage)
		})
	}
}

func TestPairDevice_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockClient := mocks.NewMockAntminerClient(ctrl)

	d, err := New(func(_ string, _, _ int32, _ string) (antminer.AntminerClient, error) {
		return mockClient, nil
	})
	require.NoError(t, err)

	// Set up mock expectations
	mockClient.EXPECT().
		Pair(gomock.Any(), sdk.UsernamePassword{Username: "admin", Password: "password"}).
		Return(nil)

	mockClient.EXPECT().
		GetDeviceInfo(gomock.Any()).
		Return(&antminer.DeviceInfo{
			SerialNumber: "ABC123456789",
			Model:        "S19j Pro",
			Manufacturer: "Bitmain",
			MacAddress:   "00:11:22:33:44:55",
		}, nil)

	mockClient.EXPECT().
		GetVersion(gomock.Any()).
		Return(&rpc.VersionResponse{
			Version: []rpc.VersionInfo{
				{
					BMMiner: "2.0.0",
					Miner:   "1.0.0",
				},
			},
		}, nil)

	mockClient.EXPECT().
		SetCredentials(sdk.UsernamePassword{Username: "admin", Password: "password"}).
		Return(nil)

	mockClient.EXPECT().
		Close().
		Times(1)

	ctx := t.Context()
	deviceInfo := sdk.DeviceInfo{
		Host:         testIPAddress,
		Port:         80,
		URLScheme:    "http",
		Model:        "S19j Pro",
		Manufacturer: "Bitmain",
	}

	validSecret := sdk.SecretBundle{
		Kind: sdk.UsernamePassword{
			Username: "admin",
			Password: "password",
		},
	}

	result, err := d.PairDevice(ctx, deviceInfo, validSecret)
	require.NoError(t, err)
	assert.Equal(t, "S19j Pro", result.Model)
	assert.Equal(t, "ABC123456789", result.SerialNumber)
	assert.Equal(t, "00:11:22:33:44:55", result.MacAddress)
	assert.Equal(t, "2.0.0", result.FirmwareVersion)
	assert.Equal(t, deviceInfo.Host, result.Host)
	assert.Equal(t, deviceInfo.Port, result.Port)
}

func TestPairDevice_InvalidCredentials(t *testing.T) {
	d, err := New(createMockClientFactory())
	require.NoError(t, err)

	ctx := t.Context()
	deviceInfo := sdk.DeviceInfo{
		Host:         testIPAddress,
		Port:         80,
		URLScheme:    "http",
		Model:        "S19j Pro",
		Manufacturer: "Bitmain",
	}

	invalidSecret := sdk.SecretBundle{
		Kind: sdk.TLSClientCert{
			ClientCertPEM: []byte("cert"),
			KeyPEM:        []byte("key"),
		},
	}

	_, err = d.PairDevice(ctx, deviceInfo, invalidSecret)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to extract credentials")
}

func TestNewDevice_InvalidCredentials(t *testing.T) {
	d, err := New(createMockClientFactory())
	require.NoError(t, err)

	ctx := t.Context()
	deviceInfo := sdk.DeviceInfo{
		Host:         testIPAddress,
		Port:         80,
		URLScheme:    "http",
		Model:        "S19j Pro",
		Manufacturer: "Bitmain",
	}

	invalidSecret := sdk.SecretBundle{
		Kind: sdk.TLSClientCert{
			ClientCertPEM: []byte("cert"),
			KeyPEM:        []byte("key"),
		},
	}

	_, err = d.NewDevice(ctx, "test-device", deviceInfo, invalidSecret)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to extract credentials")
}

func TestNewDevice_ValidCredentialsConnectionFailure(t *testing.T) {
	client := mocks.NewMockAntminerClient(gomock.NewController(t))
	d, err := New(func(host string, rpcPort, webPort int32, scheme string) (antminer.AntminerClient, error) {
		assert.Equal(t, testIPAddress, host)
		assert.Equal(t, int32(4028), rpcPort)
		assert.Equal(t, int32(80), webPort)
		assert.Equal(t, "http", scheme)
		return client, nil
	})
	require.NoError(t, err)
	credentials := sdk.UsernamePassword{Username: "admin", Password: "password"}
	client.EXPECT().SetCredentials(credentials).Return(nil)
	failure := errors.New("controlled connection failure")
	client.EXPECT().GetStatus(gomock.Any()).Return(nil, failure)
	client.EXPECT().Close()

	_, err = d.NewDevice(t.Context(), "test-device", sdk.DeviceInfo{
		Host: testIPAddress, Port: 80, URLScheme: "http", Model: "S19j Pro", Manufacturer: "Bitmain",
	}, sdk.SecretBundle{Kind: credentials})
	require.ErrorIs(t, err, failure)
	assert.Contains(t, err.Error(), "failed to connect device")
}

func TestOpenObservedDeviceReadsRPCPoolsWhenWebAccessFails(t *testing.T) {
	const poolURL = "stratum+tcp://pool.example.com:3333"
	for _, tc := range []struct {
		name   string
		webErr error
	}{
		{name: "Digest credentials rejected", webErr: sdk.NewErrorAuthenticationFailed(testIPAddress)},
		{name: "web port unreachable", webErr: syscall.ECONNREFUSED},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := mocks.NewMockAntminerClient(gomock.NewController(t))
			d, err := New(func(_ string, _, _ int32, _ string) (antminer.AntminerClient, error) {
				return client, nil
			})
			require.NoError(t, err)
			credentials := sdk.UsernamePassword{Username: "admin", Password: "password"}
			client.EXPECT().SetCredentials(credentials).Return(nil)
			client.EXPECT().GetStatus(gomock.Any()).Return(&antminer.Status{}, nil).MaxTimes(1)
			client.EXPECT().GetTelemetry(gomock.Any()).Return(nil, tc.webErr).MaxTimes(1)
			client.EXPECT().GetVersion(gomock.Any()).Return(&rpc.VersionResponse{}, nil).MaxTimes(1)
			client.EXPECT().GetPools(gomock.Any()).Return(&rpc.PoolsResponse{
				Pools: []rpc.PoolInfo{{URL: poolURL, User: "worker"}},
			}, nil)
			client.EXPECT().Close()

			result, err := d.OpenDevice(t.Context(), "read-pools", sdk.DeviceInfo{
				Host: testIPAddress, MacAddress: "AA:BB:CC:DD:EE:FF",
			}, sdk.SecretBundle{Kind: credentials}, sdk.DeviceOpenOptions{Observe: true})
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, result.Device.Close(t.Context())) })
			pools, err := result.Device.GetMiningPools(t.Context())
			require.NoError(t, err)
			require.Equal(t, []sdk.ConfiguredPool{{URL: poolURL, Username: "worker"}}, pools)
		})
	}
}

func TestOpenAntminerWriteRequiresMatchingMAC(t *testing.T) {
	for _, tc := range []struct {
		name     string
		savedMAC string
		liveMAC  string
		match    bool
	}{
		{name: "bare firmware MAC", savedMAC: "AA:BB:CC:DD:EE:FF", liveMAC: "aabbccddeeff", match: true},
		{name: "bare saved MAC", savedMAC: "AABBCCDDEEFF", liveMAC: "aa:bb:cc:dd:ee:ff", match: true},
		{name: "different firmware MAC", savedMAC: "AA:BB:CC:DD:EE:FF", liveMAC: "aabbccddee00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := mocks.NewMockAntminerClient(gomock.NewController(t))
			d, err := New(func(_ string, _, _ int32, _ string) (antminer.AntminerClient, error) {
				return client, nil
			})
			require.NoError(t, err)
			credentials := sdk.UsernamePassword{Username: "admin", Password: "password"}
			client.EXPECT().SetCredentials(credentials).Return(nil)
			client.EXPECT().GetDeviceInfo(gomock.Any()).Return(&antminer.DeviceInfo{MacAddress: tc.liveMAC}, nil)
			client.EXPECT().Close()
			if tc.match {
				client.EXPECT().Reboot(gomock.Any()).Return(nil)
			}

			result, err := d.OpenDevice(t.Context(), "reboot", sdk.DeviceInfo{
				Host: testIPAddress, MacAddress: tc.savedMAC,
			}, sdk.SecretBundle{Kind: credentials}, sdk.DeviceOpenOptions{})
			if !tc.match {
				require.ErrorIs(t, err, sdk.ErrDeviceIdentityMismatch)
				require.Nil(t, result.Device)
				return
			}
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, result.Device.Close(t.Context())) })
			require.NoError(t, result.Device.Reboot(t.Context()))
		})
	}
}
