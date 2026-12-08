// Package driver implements the Fleet SDK Driver interface for Proto miners.
//
// The Driver is responsible for:
//   - Plugin lifecycle management
//   - Device discovery and pairing
//   - Device instance creation and management
//   - Driver-level capabilities reporting
//
// This implementation demonstrates best practices for:
//   - Clean SDK interface implementation
//   - Proper error handling and logging
//   - Resource management and cleanup
package driver

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"

	"github.com/block/proto-fleet/plugin/proto/internal/ct1"
	"github.com/block/proto-fleet/plugin/proto/internal/device"
	"github.com/block/proto-fleet/plugin/proto/internal/session"
	"github.com/block/proto-fleet/plugin/proto/pkg/proto"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

const (
	driverName               = "proto"
	apiVersion               = "v2"
	maxValidPortNumber       = math.MaxUint16
	containerFallbackTimeout = time.Second
)

var errMissingDeviceIdentity = errors.New("device did not provide")

// defaultCredentials are the factory defaults for Proto rigs, tried during
// auto-authentication when the operator does not supply credentials.
var defaultCredentials = []sdk.UsernamePassword{
	{Username: "admin", Password: "proto"},
}

var _ sdk.Driver = (*Driver)(nil)
var _ sdk.DiscoveryPortsProvider = (*Driver)(nil)
var _ sdk.DefaultCredentialsProvider = (*Driver)(nil)

// Driver implements the SDK Driver interface for Proto miners.
type Driver struct {
	requiredPort int
	rigSessions  session.Cache[*proto.Client]
	controllers  session.Cache[[]*ct1.Client]
}

// New creates a new Proto driver instance.
//
// This function demonstrates proper driver initialization:
//   - Sets up authentication services
//   - Handles initialization errors gracefully
func New(port int) (*Driver, error) {
	return &Driver{
		requiredPort: port,
	}, nil
}

// Handshake implements the SDK Driver interface.
//
// This method identifies the plugin to the Fleet server.
// It should return consistent values across plugin restarts.
func (d *Driver) Handshake(ctx context.Context) (sdk.DriverIdentifier, error) {
	return sdk.DriverIdentifier{
		DriverName: driverName,
		APIVersion: apiVersion,
	}, nil
}

// DescribeDriver implements the SDK Driver interface.
//
// This method reports the driver's capabilities to the Fleet server.
// Capabilities determine which SDK methods the server will call.
func (d *Driver) DescribeDriver(ctx context.Context) (sdk.DriverIdentifier, sdk.Capabilities, error) {
	deviceInfo := sdk.DriverIdentifier{
		DriverName: driverName,
		APIVersion: apiVersion,
	}

	capabilities := sdk.Capabilities{
		// Core capabilities - required for basic operation
		sdk.CapabilityPollingHost: true, // We support host-side status polling
		sdk.CapabilityDiscovery:   true, // We can discover devices on the network
		sdk.CapabilityPairing:     true, // We can pair with discovered devices

		// Command capabilities
		sdk.CapabilityReboot:             true,  // We can reboot devices
		sdk.CapabilityMiningStart:        true,  // We can start mining
		sdk.CapabilityMiningStop:         true,  // We can stop mining
		sdk.CapabilityCurtailFull:        true,  // FULL curtailment uses mining start/stop.
		sdk.CapabilityCurtailEfficiency:  true,  // Efficiency curtailment uses power target mode.
		sdk.CapabilityLEDBlink:           true,  // We can blink LED for identification
		sdk.CapabilityFactoryReset:       false, // Factory reset not supported
		sdk.CapabilityCoolingModeAir:     true,  // We support air cooling mode
		sdk.CapabilityCoolingModeImmerse: true,  // We support immersion cooling mode
		sdk.CapabilityPoolConfig:         true,  // We can configure mining pools
		sdk.CapabilityPoolClear:          true,
		sdk.CapabilityPoolPriority:       true, // We can set pool priority
		sdk.CapabilityLogsDownload:       true, // We can download device logs

		// Power mode capabilities
		sdk.CapabilityPowerModeEfficiency: true, // We support efficiency/low power mode

		// Security capabilities
		sdk.CapabilityUpdateMinerPassword: true, // We can update miner web UI password

		sdk.CapabilityLogLevels: true, // Device logs include a per-line log-level field

		// Telemetry capabilities
		sdk.CapabilityRealtimeTelemetry: true, // We support real-time telemetry
		sdk.CapabilityHistoricalData:    true, // We support historical data
		sdk.CapabilityHashrateReported:  true, // We report hashrate
		sdk.CapabilityPowerUsage:        true, // We report power usage
		sdk.CapabilityTemperature:       true, // We report temperature
		sdk.CapabilityFanSpeed:          true, // We report fan speed
		sdk.CapabilityEfficiency:        true, // We report efficiency
		sdk.CapabilityUptime:            true, // We report uptime
		sdk.CapabilityErrorCount:        true, // We report error count
		sdk.CapabilityMinerStatus:       true, // We report miner status
		sdk.CapabilityPoolStats:         true, // We report pool stats
		sdk.CapabilityPerChipStats:      true, // We report per-chip stats
		sdk.CapabilityPerBoardStats:     true, // We report per-board stats
		sdk.CapabilityPSUStats:          true, // We report PSU stats

		// Firmware capabilities
		sdk.CapabilityFirmware:     true, // We can update device firmware
		sdk.CapabilityOTAUpdate:    true, // We support OTA updates
		sdk.CapabilityManualUpload: true, // We support manual firmware upload

		// Authentication capabilities
		sdk.CapabilityBasicAuth: true, // We authenticate with username/password credentials

		// Advanced capabilities - not yet implemented
		sdk.CapabilityPollingPlugin: false, // Plugin-side polling not supported
		sdk.CapabilityBatchStatus:   false, // Batch operations not supported
		sdk.CapabilityStreaming:     false, // Real-time streaming not supported
	}

	return deviceInfo, capabilities, nil
}

// GetDiscoveryPorts returns discovery ports in the order they should be tried.
// An explicit driver port override restricts discovery to that port.
func (d *Driver) GetDiscoveryPorts(_ context.Context) []string {
	if d.requiredPort > 0 {
		return []string{fmt.Sprintf("%d", d.requiredPort)}
	}
	return []string{"443", "80", "8080", "9095"}
}

// DiscoverDevice implements the SDK Driver interface.
//
// This method attempts to discover a Proto miner at the given network address.
// It demonstrates:
//   - Network connectivity testing
//   - Protocol negotiation (HTTPS vs HTTP)
//   - Device identification and validation
func (d *Driver) DiscoverDevice(ctx context.Context, ipAddress, port string) (sdk.DeviceInfo, error) {
	slog.Debug("Plugin DiscoverDevice called",
		"ip", ipAddress,
		"port", port,
		"required_port", d.requiredPort)

	portInt32, err := sdk.ParsePort(port)
	if err != nil {
		return sdk.DeviceInfo{}, typedDiscoveryError(sdk.ErrCodeInvalidConfig, err)
	}

	portInt := int(portInt32)

	// Note: In integration tests, we may use different ports due to Docker port mapping
	if !d.isAllowedDiscoveryPort(portInt) {
		return sdk.DeviceInfo{}, typedDiscoveryError(sdk.ErrCodeDeviceNotFound,
			fmt.Errorf("proto miners are configured for %s, got %s", d.expectedDiscoveryPorts(), port))
	}

	if strings.TrimSpace(ipAddress) == "" {
		return sdk.DeviceInfo{}, typedDiscoveryError(sdk.ErrCodeInvalidConfig, fmt.Errorf("host address cannot be empty"))
	}

	if portInt32 == ct1.DefaultRPCPort {
		return discoverContainer(ctx, ipAddress, portInt32, true)
	}
	if d.requiredPort > 0 {
		info, err := discoverContainer(ctx, ipAddress, portInt32, true)
		if err == nil {
			return info, nil
		}
		if code := grpcstatus.Code(err); terminalRPCDiscoveryError(err) || code != codes.Unavailable && code != codes.DeadlineExceeded && code != codes.Unimplemented && code != codes.Unknown {
			return sdk.DeviceInfo{}, err
		}
	}

	schemes := []string{"https", "http"}

	var conclusiveErr error
	var schemeMismatchErr error
	var incompleteErr error

	for _, scheme := range schemes {
		deviceInfo, err := d.discoverWithScheme(ctx, ipAddress, portInt32, scheme)
		if err == nil {
			slog.Debug("Plugin successfully discovered device",
				"ip", ipAddress,
				"port", port,
				"scheme", scheme,
				"serial", deviceInfo.SerialNumber,
				"model", deviceInfo.Model,
				"manufacturer", deviceInfo.Manufacturer)
			return deviceInfo, nil
		}

		if conclusiveDiscoveryMiss(err) {
			conclusiveErr = err
		} else if discoverySchemeMismatch(err) {
			schemeMismatchErr = err
		} else {
			incompleteErr = err
		}
	}
	if portInt32 != ct1.DefaultRPCPort && d.requiredPort == 0 {
		// Bound opportunistic RPC checks on web ports. Explicit CT1 discovery
		// keeps the longer budget for sequential identity requests.
		probeCtx, cancel := context.WithTimeout(ctx, containerFallbackTimeout)
		defer cancel()
		if info, err := discoverContainer(probeCtx, ipAddress, portInt32, false); err == nil {
			return info, nil
		} else if terminalRPCDiscoveryError(err) {
			return sdk.DeviceInfo{}, err
		}
	}
	// A response successfully negotiated over either scheme is authoritative.
	// The expected failure of trying the other transport must not turn a 404,
	// 405, or structurally non-Proto response into an incomplete subnet scan.
	if conclusiveErr != nil {
		return sdk.DeviceInfo{}, typedDiscoveryError(sdk.ErrCodeDeviceNotFound, conclusiveErr)
	}
	if incompleteErr != nil {
		return sdk.DeviceInfo{}, typedDiscoveryError(sdk.ErrCodeDeviceUnavailable,
			fmt.Errorf("failed to discover proto miner at %s:%s: %w", ipAddress, port, incompleteErr))
	}

	if schemeMismatchErr != nil {
		return sdk.DeviceInfo{}, typedDiscoveryError(sdk.ErrCodeDeviceNotFound, schemeMismatchErr)
	}

	return sdk.DeviceInfo{}, typedDiscoveryError(sdk.ErrCodeDeviceNotFound,
		fmt.Errorf("failed to discover proto miner at %s:%s", ipAddress, port))
}

func terminalRPCDiscoveryError(err error) bool {
	var config sdk.SDKError
	if errors.As(err, &config) && config.Code == sdk.ErrCodeInvalidConfig {
		return true
	}
	switch grpcstatus.Code(err) { //nolint:exhaustive // other statuses allow probing the existing R2 protocol
	case codes.Unauthenticated, codes.PermissionDenied, codes.InvalidArgument, codes.FailedPrecondition, codes.Canceled:
		return true
	default:
		return false
	}
}

func typedDiscoveryError(code sdk.ErrorCode, err error) sdk.SDKError {
	return sdk.SDKError{Code: code, Message: err.Error(), Err: err}
}

func conclusiveDiscoveryMiss(err error) bool {
	if errors.Is(err, errMissingDeviceIdentity) || errors.Is(err, proto.ErrHTMLResponse) {
		return true
	}
	var statusErr *proto.HTTPStatusError
	return errors.As(err, &statusErr) &&
		(statusErr.StatusCode == http.StatusNotFound || statusErr.StatusCode == http.StatusMethodNotAllowed)
}

func discoverySchemeMismatch(err error) bool {
	if strings.Contains(err.Error(), "server gave HTTP response to HTTPS client") {
		return true
	}
	var tlsErr tls.RecordHeaderError
	return errors.As(err, &tlsErr)
}

func (d *Driver) isAllowedDiscoveryPort(port int) bool {
	return d.requiredPort == 0 || port == d.requiredPort
}
func (d *Driver) expectedDiscoveryPorts() string { return fmt.Sprintf("port %d", d.requiredPort) }

func getAndValidateDeviceInfo(ctx context.Context, client *proto.Client) (*proto.DeviceInfo, error) {
	info, err := client.GetDeviceInfo(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get device info: %w", err)
	}

	if info.SerialNumber == "" {
		return nil, fmt.Errorf("%w serial number", errMissingDeviceIdentity)
	}
	if info.MacAddress == "" {
		return nil, fmt.Errorf("%w MAC address", errMissingDeviceIdentity)
	}

	return info, nil
}

// discoverWithScheme attempts device discovery using a specific URL scheme.
func (d *Driver) discoverWithScheme(ctx context.Context, ipAddress string, port int32, scheme string) (sdk.DeviceInfo, error) {
	client, err := proto.NewClient(ipAddress, port, scheme)
	if err != nil {
		return sdk.DeviceInfo{}, fmt.Errorf("failed to create client: %w", err)
	}
	defer client.Close()

	info, err := getAndValidateDeviceInfo(ctx, client)
	if err != nil {
		return sdk.DeviceInfo{}, err
	}

	// Get firmware version during discovery
	firmwareVersion := ""
	fwVersion, err := client.GetFirmwareVersion(ctx)
	if err != nil {
		slog.Debug("failed to get firmware version during discovery", "error", err)
	} else {
		firmwareVersion = fwVersion
	}

	return sdk.DeviceInfo{
		DeviceClass:     sdk.DeviceClassRig,
		Host:            ipAddress,
		Port:            port,
		URLScheme:       scheme,
		SerialNumber:    info.SerialNumber,
		Model:           info.Model,
		Manufacturer:    info.Manufacturer,
		MacAddress:      info.MacAddress,
		FirmwareVersion: firmwareVersion,
	}, nil
}

// PairDevice implements the SDK Driver interface.
//
// This method establishes a trusted relationship with a discovered device.
// It demonstrates:
//   - Authentication credential exchange
//   - Secure communication setup
//   - Pairing verification
func (d *Driver) PairDevice(ctx context.Context, deviceInfo sdk.DeviceInfo, access sdk.SecretBundle) (sdk.DeviceInfo, error) {
	if deviceInfo.DeviceClass == sdk.DeviceClassContainer {
		credentials, err := containerCredentials(access)
		if err != nil {
			return sdk.DeviceInfo{}, err
		}
		device, err := ct1.NewDevice(ctx, "pairing", deviceInfo, credentials)
		if err != nil {
			return sdk.DeviceInfo{}, err
		}
		defer device.Close(ctx)
		info, _, err := device.DescribeDevice(ctx)
		return info, err
	}

	slog.Debug("Plugin PairDevice called",
		"serial", deviceInfo.SerialNumber,
		"host", deviceInfo.Host,
		"port", deviceInfo.Port,
		"url_scheme", deviceInfo.URLScheme)

	client, err := proto.NewClient(deviceInfo.Host, deviceInfo.Port, deviceInfo.URLScheme)
	if err != nil {
		return sdk.DeviceInfo{}, fmt.Errorf("failed to create client: %w", err)
	}
	defer client.Close()

	info, err := getAndValidateDeviceInfo(ctx, client)
	if err != nil {
		return sdk.DeviceInfo{}, err
	}
	deviceInfo.DeviceClass = sdk.DeviceClassRig
	deviceInfo.SerialNumber = info.SerialNumber
	deviceInfo.MacAddress = info.MacAddress

	credentials, ok := access.Kind.(sdk.UsernamePassword)
	if !ok {
		return sdk.DeviceInfo{}, fmt.Errorf("expected UsernamePassword in secret bundle for pairing, got %T", access.Kind)
	}

	if credentials.Password == "" {
		return sdk.DeviceInfo{}, sdk.NewErrorAuthenticationFailed(deviceInfo.SerialNumber, fmt.Errorf("password is required to authenticate"))
	}

	if err := client.SetCredentials(credentials); err != nil {
		return sdk.DeviceInfo{}, fmt.Errorf("failed to set credentials: %w", err)
	}

	if err := client.Authenticate(ctx); err != nil {
		// Only the firmware's explicit rejection permits another credential trial.
		// Transport, cancellation and malformed responses leave the result unknown.
		if grpcstatus.Code(err) == codes.Unauthenticated {
			return sdk.DeviceInfo{}, sdk.NewErrorAuthenticationFailed(deviceInfo.SerialNumber, err)
		}
		return sdk.DeviceInfo{}, sdk.NewErrorDeviceUnavailable(deviceInfo.SerialNumber, err)
	}

	// Record default-password state at pair time so the server can flag remediation
	// without waiting for the first poll; leave unset on a probe failure.
	if active, err := client.IsDefaultPasswordActive(ctx); err != nil {
		slog.Debug("failed to read default-password status during pairing",
			"serial", deviceInfo.SerialNumber, "error", err)
	} else {
		deviceInfo.DefaultPasswordActive = &active
	}

	return deviceInfo, nil
}

// NewDevice implements the SDK Driver interface.
//
// This method creates a new device instance for management.
// It demonstrates:
//   - Device instance lifecycle management
//   - Credential handling and storage
func (d *Driver) NewDevice(ctx context.Context, deviceID string, deviceInfo sdk.DeviceInfo, secret sdk.SecretBundle) (sdk.NewDeviceResult, error) {
	slog.Debug("Plugin NewDevice called",
		"device_id", deviceID,
		"serial", deviceInfo.SerialNumber,
		"host", deviceInfo.Host,
		"port", deviceInfo.Port)

	dev, err := newDeviceFromSecret(ctx, deviceID, deviceInfo, secret)
	if err != nil {
		return sdk.NewDeviceResult{}, fmt.Errorf("failed to create device: %w", err)
	}

	return sdk.NewDeviceResult{Device: dev}, nil
}

func (d *Driver) OpenDevice(ctx context.Context, id string, info sdk.DeviceInfo, secret sdk.SecretBundle, options sdk.DeviceOpenOptions) (sdk.NewDeviceResult, error) {
	switch info.DeviceClass {
	case sdk.DeviceClassContainer:
		if len(info.Endpoints) == 0 || len(options.SessionScope) == 0 {
			return d.NewDevice(ctx, id, info, secret)
		}
		credentials, err := containerCredentials(secret)
		if err != nil {
			return sdk.NewDeviceResult{}, err
		}
		key, err := session.Key(options.SessionScope, info, credentials)
		if err != nil {
			return sdk.NewDeviceResult{}, err
		}
		clients, release, err := d.controllers.Acquire(key, func() ([]*ct1.Client, func() error, error) {
			return ct1.OpenControllerConnections(info, credentials)
		})
		if err != nil {
			return sdk.NewDeviceResult{}, err
		}
		return sdk.NewDeviceResult{Device: ct1.OpenWithConnections(id, info, clients, release)}, nil
	case sdk.DeviceClassRig:
		if proto.HasDeviceIdentity(info.SerialNumber, info.MacAddress) {
			return d.openRig(ctx, id, info, secret, options)
		}
	case sdk.DeviceClassUnspecified:
		// Old descriptors do not identify a rig or controller.
	}
	return d.NewDevice(ctx, id, info, secret)
}

func (d *Driver) openRig(ctx context.Context, id string, info sdk.DeviceInfo, secret sdk.SecretBundle, options sdk.DeviceOpenOptions) (sdk.NewDeviceResult, error) {
	credentials, err := credentialsFromSecret(secret)
	if err != nil {
		return sdk.NewDeviceResult{}, err
	}
	open := func() (*proto.Client, func() error, error) {
		client, err := device.NewBoundClient(info, credentials)
		if err != nil {
			return nil, nil, err
		}
		return client, client.Close, nil
	}
	var client *proto.Client
	var release func() error
	if len(options.SessionScope) == 0 {
		client, _, err = open()
	} else {
		key, keyErr := session.Key(options.SessionScope, info, credentials)
		if keyErr != nil {
			return sdk.NewDeviceResult{}, keyErr
		}
		client, release, err = d.rigSessions.Acquire(key, open)
	}
	if err != nil {
		return sdk.NewDeviceResult{}, err
	}
	dev, err := device.OpenWithClient(ctx, id, info, client, release, options.Observe)
	if err != nil {
		return sdk.NewDeviceResult{}, err
	}
	return sdk.NewDeviceResult{Device: dev}, nil
}

// ReadMiningPools reads a Proto rig's pool settings without opening a device handle.
func (d *Driver) ReadMiningPools(ctx context.Context, info sdk.DeviceInfo, secret sdk.SecretBundle) ([]sdk.ConfiguredPool, error) {
	if info.DeviceClass != sdk.DeviceClassRig {
		return nil, sdk.NewErrUnsupportedCapability("direct pool reads require a Proto rig")
	}
	if !proto.HasDeviceIdentity(info.SerialNumber, info.MacAddress) {
		return nil, sdk.NewErrUnsupportedCapability("direct pool reads require a usable rig identity")
	}
	credentials, err := credentialsFromSecret(secret)
	if err != nil {
		return nil, err
	}
	return device.ReadMiningPools(ctx, info, credentials)
}

func newDeviceFromSecret(ctx context.Context, deviceID string, deviceInfo sdk.DeviceInfo, secret sdk.SecretBundle) (sdk.Device, error) {
	if deviceInfo.DeviceClass == sdk.DeviceClassContainer {
		credentials, err := containerCredentials(secret)
		if err != nil {
			return nil, err
		}
		return ct1.NewDevice(ctx, deviceID, deviceInfo, credentials)
	}
	credentials, err := credentialsFromSecret(secret)
	if err != nil {
		return nil, err
	}
	return device.New(ctx, deviceID, deviceInfo, credentials)
}

// GetDefaultCredentials implements sdk.DefaultCredentialsProvider, enabling the
// server to auto-authenticate Proto rigs with factory defaults during pairing.
func (d *Driver) GetDefaultCredentials(_ context.Context, _, _ string) []sdk.UsernamePassword {
	return defaultCredentials
}

// credentialsFromSecret extracts the credentials from a secret bundle. Missing
// credentials and explicit empty passwords are rejected rather than upgraded to
// factory defaults.
func credentialsFromSecret(secret sdk.SecretBundle) (sdk.UsernamePassword, error) {
	switch kind := secret.Kind.(type) {
	case nil:
		return sdk.UsernamePassword{}, fmt.Errorf("credentials are required in secret bundle")
	case sdk.UsernamePassword:
		if kind.Password == "" {
			return sdk.UsernamePassword{}, fmt.Errorf("password is required in secret bundle")
		}
		return kind, nil
	default:
		return sdk.UsernamePassword{}, fmt.Errorf("expected UsernamePassword in secret bundle, got %T", secret.Kind)
	}
}

// GetCapabilitiesForModel prevents the shared Proto driver from advertising rig
// commands on a CT1 controller. Container commands are a separate workstream.
func (d *Driver) GetCapabilitiesForModel(ctx context.Context, manufacturer, model string) sdk.Capabilities {
	if model != "CT1" {
		return nil
	}
	_, base, _ := d.DescribeDriver(ctx)
	for key := range base {
		base[key] = false
	}
	for key, value := range ct1.Capabilities() {
		base[key] = value
	}
	return base
}

// A container credential with an empty username is the controller's MDK bearer
// token, sent only to the paired endpoints. Stored REST credentials remain
// accepted as input but are never sent as RPC metadata.
func containerCredentials(secret sdk.SecretBundle) (sdk.UsernamePassword, error) {
	if secret.Kind == nil {
		return sdk.UsernamePassword{}, nil
	}
	return credentialsFromSecret(secret)
}

// A discovered RPC port never replaces the HTTP endpoint used by ProtoOS.
// listProtected lists a controller that requires a token, identity unknown, at
// an explicit CT1 RPC port. Opportunistic probes of web ports never do: any
// gRPC service with an auth gate would otherwise be listed as a CT1.
func discoverContainer(ctx context.Context, host string, port int32, listProtected bool) (sdk.DeviceInfo, error) {
	info := sdk.DeviceInfo{Host: host, Port: 8080, URLScheme: "http", RPCPort: port}
	if value := os.Getenv("CT1_WEB_PORT"); value != "" {
		p, err := sdk.ParsePort(value)
		if err != nil {
			return sdk.DeviceInfo{}, typedDiscoveryError(sdk.ErrCodeInvalidConfig, err)
		}
		info.Port = p
	}
	if value := os.Getenv("CT1_WEB_SCHEME"); value != "" {
		info.URLScheme = value
	}
	if value := os.Getenv("CT1_RPC_TLS"); value != "" {
		tls, err := strconv.ParseBool(value)
		if err != nil {
			return sdk.DeviceInfo{}, typedDiscoveryError(sdk.ErrCodeInvalidConfig, fmt.Errorf("invalid CT1_RPC_TLS: %w", err))
		}
		info.RPCTLS = tls
	}
	c, err := ct1.NewClient(info, sdk.UsernamePassword{})
	if err != nil {
		return sdk.DeviceInfo{}, typedDiscoveryError(sdk.ErrCodeInvalidConfig, err)
	}
	defer c.Close()
	discovered, err := c.Discover(ctx, info)
	if listProtected && errors.Is(err, ct1.ErrIdentityRequiresToken) {
		return ct1.UnidentifiedController(info), nil
	}
	return discovered, err
}
