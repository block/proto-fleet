package sdk

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/block/proto-fleet/server/sdk/v1/errors"
)

// DriverIdentifier contains driver identification information
type DriverIdentifier struct {
	DriverName string
	APIVersion string
}

// Capabilities represents feature supported by a driver or device
type Capabilities map[string]bool

// ============================================================================
// V2 Telemetry Model - Go Types
// ============================================================================

// MetricKind represents the kind of metric
type MetricKind int

const (
	// MetricKindUnspecified represents an unspecified metric kind
	MetricKindUnspecified MetricKind = iota
	// MetricKindGauge represents instantaneous best-effort metric (point-in-time measurement)
	MetricKindGauge
	// MetricKindRate represents rate derived from counter over window (rate of change per second)
	MetricKindRate
	// MetricKindCounter represents monotonically increasing metric
	MetricKindCounter
)

// MetricValue represents a single telemetry measurement with optional statistical metadata
type MetricValue struct {
	Value    float64
	Kind     MetricKind
	MetaData *MetricValueMetaData
}

// MetricValueMetaData provides statistical context for a metric value
type MetricValueMetaData struct {
	Window    *time.Duration
	Min       *float64
	Max       *float64
	Avg       *float64
	StdDev    *float64
	Timestamp *time.Time
}

// ComponentStatus represents the health and operational state of an individual component
type ComponentStatus int

const (
	// ComponentStatusUnspecified represents an unspecified component status
	ComponentStatusUnspecified ComponentStatus = iota
	// ComponentStatusUnknown represents unknown status (no telemetry data)
	ComponentStatusUnknown
	// ComponentStatusHealthy represents operating normally within acceptable parameters
	ComponentStatusHealthy
	// ComponentStatusWarning represents degraded performance but still functional
	ComponentStatusWarning
	// ComponentStatusCritical represents failed, malfunctioning, or out of safe operating range
	ComponentStatusCritical
	// ComponentStatusOffline represents not responding or unreachable
	ComponentStatusOffline
	// ComponentStatusDisabled represents intentionally disabled by operator or firmware
	ComponentStatusDisabled
)

// ComponentInfo contains common metadata for all hardware components
type ComponentInfo struct {
	Index        int32
	Name         string
	Status       ComponentStatus
	StatusReason *string
	Timestamp    *time.Time
}

// HashBoardMetrics represents telemetry from an ASIC hashboard
type HashBoardMetrics struct {
	ComponentInfo
	SerialNumber *string

	// Performance metrics
	HashRateHS *MetricValue
	TempC      *MetricValue

	// Electrical metrics
	VoltageV *MetricValue
	CurrentA *MetricValue

	// Temperature sensors
	InletTempC   *MetricValue
	OutletTempC  *MetricValue
	AmbientTempC *MetricValue

	// Chip information
	ChipCount        *int32
	ChipFrequencyMHz *MetricValue

	// Sub-components
	ASICs      []ASICMetrics
	FanMetrics []FanMetrics
}

// ASICMetrics represents telemetry from an individual ASIC chip
type ASICMetrics struct {
	ComponentInfo

	TempC        *MetricValue
	FrequencyMHz *MetricValue
	VoltageV     *MetricValue
	HashrateHS   *MetricValue
}

// PSUMetrics represents telemetry from a power supply unit
type PSUMetrics struct {
	ComponentInfo

	// Output measurements
	OutputPowerW   *MetricValue
	OutputVoltageV *MetricValue
	OutputCurrentA *MetricValue

	// Input measurements
	InputPowerW   *MetricValue
	InputVoltageV *MetricValue
	InputCurrentA *MetricValue

	// Additional metrics
	HotSpotTempC      *MetricValue
	EfficiencyPercent *MetricValue

	// Sub-components
	FanMetrics []FanMetrics
}

// FanMetrics represents telemetry from a cooling fan
type FanMetrics struct {
	ComponentInfo

	RPM     *MetricValue
	TempC   *MetricValue
	Percent *MetricValue
}

// ControlBoardMetrics represents telemetry from the device control board
type ControlBoardMetrics struct {
	ComponentInfo
}

// SensorMetrics represents miscellaneous sensors on the device
type SensorMetrics struct {
	ComponentInfo

	Type  string
	Unit  string
	Value *MetricValue
}

// DeviceMetrics represents the complete telemetry snapshot for a mining device
type DeviceMetrics struct {
	// Container is present only for a controller observation, never for a miner.
	Container *ContainerSnapshot

	// Identity
	DeviceID        string
	Timestamp       time.Time
	FirmwareVersion string

	// UptimeSeconds is whole elapsed seconds since the device booted; nil means unknown.
	// UptimeObservedAt is the start of the device request that sampled uptime.
	// Preserve both values together when caching; a zero observation time is unusable.
	UptimeSeconds    *uint64
	UptimeObservedAt time.Time

	// Device-level health
	Health       HealthStatus
	HealthReason *string

	// DefaultPasswordActive is non-nil only when the plugin determined the state:
	// true means the rig still uses its factory password; nil means undetermined
	// (e.g. probe failed) and consumers must not change remediation state.
	DefaultPasswordActive *bool

	// Device-level aggregated metrics
	HashrateHS   *MetricValue
	TempC        *MetricValue
	FanRPM       *MetricValue
	PowerW       *MetricValue
	EfficiencyJH *MetricValue

	// Component-level metrics
	HashBoards          []HashBoardMetrics
	PSUMetrics          []PSUMetrics
	ControlBoardMetrics []ControlBoardMetrics
	FanMetrics          []FanMetrics
	SensorMetrics       []SensorMetrics
}

// ============================================================================
// Error Reporting Types
// ============================================================================

// DeviceError represents an error reported by a plugin for a device.
// This is the plugin-facing error type without the fleet-managed ErrorID field.
// Plugins populate this type and return it from GetErrors().
type DeviceError = errors.DeviceError

// DeviceErrors contains all plugin-reported errors for a specific device.
// This is returned by plugin GetErrors() calls.
type DeviceErrors = errors.DeviceErrors

// MinerError represents the standardized classification of device errors
type MinerError = errors.MinerError

// Severity represents the criticality level of an error
type Severity = errors.Severity

// ComponentType represents the type of hardware component
type ComponentType = errors.ComponentType

// ============================================================================
// Other SDK Types
// ============================================================================

// CoolingMode represents the cooling mode of a device
type CoolingMode int

const (
	// CoolingModeUnspecified represents an unspecified cooling mode
	CoolingModeUnspecified CoolingMode = iota
	// CoolingModeAirCooled represents air cooling
	CoolingModeAirCooled
	// CoolingModeImmersionCooled represents immersion cooling
	CoolingModeImmersionCooled
	// CoolingModeManual represents manual cooling mode (e.g., user sets fan speed manually)
	CoolingModeManual
)

// PerformanceMode represents the power/performance profile for mining operations
type PerformanceMode int

const (
	// PerformanceModeUnspecified represents an unspecified performance mode
	PerformanceModeUnspecified PerformanceMode = iota
	// PerformanceModeMaximumHashrate push miner for peak hashrate output
	PerformanceModeMaximumHashrate
	// PerformanceModeEfficiency limit miner to conserve energy consumption
	PerformanceModeEfficiency
)

// CurtailLevel mirrors curtailment.v1 CurtailmentLevel values.
type CurtailLevel int32

const (
	// CurtailLevelUnspecified is unset.
	CurtailLevelUnspecified CurtailLevel = 0
	// CurtailLevelEfficiency requests the device's lowest-energy supported mining mode.
	CurtailLevelEfficiency CurtailLevel = 1
	// CurtailLevelFull is the v1 full-shutdown level.
	CurtailLevelFull CurtailLevel = 2
)

// CurtailRequest describes a curtailment request for a device.
type CurtailRequest struct {
	Level CurtailLevel
}

// UncurtailRequest describes a request to restore a previously curtailed device.
type UncurtailRequest struct{}

// CurtailmentConfig configures the rig-local curtailment fallback. Fleet sends
// the complete desired configuration so rig state does not depend on a
// sequence of incremental updates.
type CurtailmentConfig struct {
	Enabled               bool
	FailPolicy            string
	RestorePolicy         string
	NATSURL               string
	MCDDGRPCAddress       string
	StatusPublishInterval string
	Providers             []CurtailmentProviderConfig
}

// CurtailmentProviderConfig configures one Maestro MQTT source on a rig.
type CurtailmentProviderConfig struct {
	Name             string
	Type             string
	Enabled          bool
	Brokers          []string
	Port             int32
	Username         string
	Password         string
	Topic            string
	QOS              int32
	StaleAfter       string
	ReconnectBackoff string
}

// UsernamePassword represents username/password authentication
type UsernamePassword struct {
	Username string
	Password string
}

func (u UsernamePassword) String() string {
	return fmt.Sprintf("UsernamePassword(%s/*****)", u.Username)
}

// BearerToken represents bearer token authentication
type BearerToken struct {
	Token string
}

func (b BearerToken) String() string {
	return "BearerToken(*****)"
}

// TLSClientCert represents TLS client certificate authentication
type TLSClientCert struct {
	ClientCertPEM []byte
	KeyPEM        []byte
	CACertPEM     []byte
}

func (t TLSClientCert) String() string {
	return "TLSClientCert(*****)"
}

// SecretBundle represents authentication credentials
type SecretBundle struct {
	Version string
	Kind    interface{} // can be UsernamePassword, BearerToken, or TLSClientCert
	TTL     *time.Duration
}

// MiningPoolConfig represents a mining pool configuration for setting pools on a device
type MiningPoolConfig struct {
	Priority   int32
	URL        string
	WorkerName string
	// Password is the credential to write, including an explicitly empty value.
	Password string `json:"-"`
}

func (p MiningPoolConfig) String() string {
	return fmt.Sprintf("MiningPoolConfig{Priority:%d URL:%q WorkerName:%q Password:[redacted]}", p.Priority, p.URL, p.WorkerName)
}

func (p MiningPoolConfig) GoString() string {
	return p.String()
}

// ConfiguredPool represents a pool currently configured on a device
// This is returned by GetMiningPools to show the miner's actual pool configuration
type ConfiguredPool struct {
	Priority int32
	URL      string
	Username string // Worker name / username configured on the miner
}

// StoredMiningPool is a private observation of a stored firmware slot.
// Password is nil when unavailable or masked; a pointer to "" proves empty.
// Never infer this value from desired configuration or a write acknowledgement.
type StoredMiningPool struct {
	Priority int32
	URL      string
	Username string
	Password *string `json:"-"`
}

func (p StoredMiningPool) String() string {
	return fmt.Sprintf("StoredMiningPool{Priority:%d URL:%q Username:%q Password:[redacted]}", p.Priority, p.URL, p.Username)
}

func (p StoredMiningPool) GoString() string { return p.String() }

// DeviceStoredPoolReader is optional and separate from runtime pool telemetry.
// Implementations read every stored slot, including disabled slots, without
// filtering or truncation. Password presence is actual firmware evidence; hidden
// or masked values remain nil. A write ACK or cached desired state is not proof.
// Unsupported firmware must return an error rather than runtime telemetry.
type DeviceStoredPoolReader interface {
	GetStoredMiningPools(ctx context.Context) ([]StoredMiningPool, error)
}

// NewDeviceResult contains the result of creating a new device
type NewDeviceResult struct {
	Device Device
}

// DeviceClass identifies the independently discoverable hardware unit.
type DeviceClass int32

const (
	DeviceClassUnspecified DeviceClass = iota
	DeviceClassRig
	DeviceClassContainer
)

// DeviceEndpoint is a discovered address for a device. The plugin supplies
// ID (endpoint identity) and DeviceKey (shared device identity). Fleet treats
// both as opaque values and scopes DeviceKey by driver and network owner.
type DeviceEndpoint struct {
	ID        string
	DeviceKey string
	// MemberIDs declares current group members so discovery can retire replaced endpoints.
	MemberIDs []string
	Host      string
	Port      int32
	URLScheme string
	RPCPort   int32
	RPCTLS    bool
}

// DeviceInfo represents information about a discovered device.
type DeviceInfo struct {
	Endpoints []DeviceEndpoint
	// RPCPort and RPCTLS select a separate native RPC listener on Host.
	// Zero port uses the driver's default; Port/URLScheme remain the web endpoint.
	RPCPort         int32
	RPCTLS          bool
	DeviceClass     DeviceClass
	Host            string // e.g., "192.168.1.100" (maps to proto 'host')
	Port            int32  // e.g., 4028 (maps to proto 'port')
	URLScheme       string // e.g., "http", "https", "ssh" (maps to proto 'url_scheme')
	SerialNumber    string // e.g., "SN123456789" (maps to proto 'serial_number')
	Model           string // e.g., "Antminer S19" (maps to proto 'model')
	Manufacturer    string // e.g., "Bitmain" (maps to proto 'manufacturer')
	MacAddress      string // e.g., "00:1A:2B:3C:4D:5E" (maps to proto 'mac_address')
	FirmwareVersion string // e.g., "1.2.3" (maps to proto 'firmware_version')
	// DefaultPasswordActive is set by PairDevice: non-nil true means the device is
	// paired but still on its factory password; nil means undetermined.
	DefaultPasswordActive *bool
}

// HealthStatus represents the health status of a device
type HealthStatus int

const (
	// HealthStatusUnspecified represents an unspecified health status
	HealthStatusUnspecified HealthStatus = iota
	// HealthUnknown represents unknown health state (device unreachable)
	HealthUnknown
	// HealthHealthyActive represents mining and all systems healthy
	HealthHealthyActive
	// HealthHealthyInactive represents all systems healthy but not actively mining
	HealthHealthyInactive
	// HealthWarning represents degraded performance but still operational
	HealthWarning
	// HealthCritical represents failed, non-functional, or requires immediate attention
	HealthCritical
	// HealthNeedsMiningPool represents device is online but needs mining pool configured
	HealthNeedsMiningPool
)

// DeviceCore represents the core functionality that all devices must implement
type DeviceCore interface {
	// ID returns the unique device instance identifier
	ID() string

	// DescribeDevice returns device info and capabilities
	DescribeDevice(ctx context.Context) (DeviceInfo, Capabilities, error)

	// Status returns current device status (CoreV1 - required)
	Status(ctx context.Context) (DeviceMetrics, error)

	// Close releases device resources
	Close(ctx context.Context) error
}

// DeviceControl represents mining control operations
type DeviceControl interface {
	// CoreV1 - Control methods (required)
	StartMining(ctx context.Context) error
	StopMining(ctx context.Context) error
	BlinkLED(ctx context.Context) error
	Reboot(ctx context.Context) error
}

// DeviceCurtailment is optional and should match reported curtail capabilities.
type DeviceCurtailment interface {
	Curtail(ctx context.Context, req CurtailRequest) error
	Uncurtail(ctx context.Context, req UncurtailRequest) error
}

// DeviceCurtailmentConfigurator is optional. Devices advertising this
// interface accept Fleet's complete desired rig-local fallback config.
type DeviceCurtailmentConfigurator interface {
	ApplyCurtailmentConfig(ctx context.Context, config CurtailmentConfig) error
}

// DeviceConfiguration represents device configuration operations
type DeviceConfiguration interface {
	// CoreV1 - Configuration methods (required)
	SetCoolingMode(ctx context.Context, mode CoolingMode) error
	// GetCoolingMode returns the current cooling mode configuration from the device
	GetCoolingMode(ctx context.Context) (CoolingMode, error)
	SetPowerTarget(ctx context.Context, performanceMode PerformanceMode) error
	UpdateMiningPools(ctx context.Context, pools []MiningPoolConfig) error
	// UpdateMinerPassword updates the web UI password
	// currentPassword is the existing password for verification (required by some miner APIs)
	UpdateMinerPassword(ctx context.Context, currentPassword string, newPassword string) error
	// GetMiningPools returns the currently configured pools on the device
	GetMiningPools(ctx context.Context) ([]ConfiguredPool, error)
}

// FirmwareFile represents a firmware file to be uploaded to a device.
type FirmwareFile struct {
	Reader   io.Reader
	ID       string
	Filename string
	Size     int64
	SHA256   string
	FilePath string // On-disk path for gRPC bridge passthrough (plugins share the server's filesystem)
	// RequestID is stable across automatic retries of one Fleet command and
	// unique to that command, even across Fleet databases; empty when unknown.
	// Fleet sends the same file and RequestID again when the device reports
	// FirmwareStateContinue.
	RequestID string
}

// DeviceMaintenance represents device maintenance operations
type DeviceMaintenance interface {
	DownloadLogs(ctx context.Context, since *time.Time, batchLogUUID string) (logData string, moreData bool, err error)
	FirmwareUpdate(ctx context.Context, firmware FirmwareFile) error
	// Unpair clears device credentials during fleet unpairing
	Unpair(ctx context.Context) error
}

// FirmwareStateContinue is the FirmwareUpdateStatus.State a device reports
// when its update has a further step that changes the device. Fleet then
// calls FirmwareUpdate again with the same file and RequestID, which passes
// write admission like the first call, and resumes polling.
const FirmwareStateContinue = "continue"

// FirmwareUpdateStatus represents the current firmware installation state on a device.
type FirmwareUpdateStatus struct {
	// "current", "downloading", "downloaded", "installing", "installed",
	// "confirming", "success", or "error". Devices declaring
	// CapabilityFirmwareSelfManaged report "completed" once the updater
	// rebooted and verified every component, or "failed" once it finished with
	// component failures; Fleet neither reboots nor automatically retries them.
	// They report FirmwareStateContinue between steps that each need
	// FirmwareUpdate to start them.
	State string
	// Progress is the install percentage, 0 to 100. While State is
	// "installing", "downloaded", or FirmwareStateContinue, each report higher
	// than every earlier one restarts the firmware command's timeout, so an
	// update that keeps advancing is not timed out.
	Progress *int
	Error    *string
}

// FirmwareUpdateStatusProvider is an optional interface that devices can implement
// to report firmware installation progress after a file has been uploaded.
// Plugins that do not support install status polling should not implement this.
// GetFirmwareUpdateStatus must only read: Fleet does not admit it as a device
// write, so it must never start or change an update. An update that needs
// another step reports FirmwareStateContinue and starts it in FirmwareUpdate.
type FirmwareUpdateStatusProvider interface {
	GetFirmwareUpdateStatus(ctx context.Context) (*FirmwareUpdateStatus, error)
}

// DeviceErrorReporting represents device error reporting operations
type DeviceErrorReporting interface {
	// CoreV1 - Error System (required)
	// GetErrors returns all active and historical errors for the device
	GetErrors(ctx context.Context) (DeviceErrors, error)
}

// DeviceOptional represents optional device capabilities
type DeviceOptional interface {
	// Optional capabilities - return (result, false, nil) if unsupported
	// TryBatchStatus accepts captured device handles so remote adapters retain
	// each backend generation; callers must not substitute newer registrations.
	TryBatchStatus(ctx context.Context, devices []Device) (map[string]DeviceMetrics, bool, error)
	TrySubscribe(ctx context.Context, ids []string) (<-chan DeviceMetrics, bool, error)
	TryGetWebViewURL(ctx context.Context) (string, bool, error)
	TryGetTimeSeriesData(ctx context.Context, metricNames []string, startTime, endTime time.Time, granularity *time.Duration, maxPoints int32, pageToken string) (series []DeviceMetrics, nextPageToken string, supported bool, err error)
}

// Device represents a single device instance managed by a driver
// It composes all the device interfaces to maintain backward compatibility
type Device interface {
	DeviceCore
	DeviceControl
	DeviceConfiguration
	DeviceMaintenance
	DeviceErrorReporting
	DeviceOptional
}

// Driver represents a miner driver that can create and manage device instances
type Driver interface {
	// CoreV1 - Driver Info (required)
	Handshake(ctx context.Context) (DriverIdentifier, error)
	DescribeDriver(ctx context.Context) (DriverIdentifier, Capabilities, error)

	// CoreV1 - Device Pairing (required)
	DiscoverDevice(ctx context.Context, ipAddress, port string) (DeviceInfo, error)
	PairDevice(ctx context.Context, device DeviceInfo, access SecretBundle) (DeviceInfo, error) // returns updated device info after pairing

	// CoreV1 - Device Management (required)
	NewDevice(ctx context.Context, deviceID string, deviceInfo DeviceInfo, secret SecretBundle) (NewDeviceResult, error)
}

// DeviceOpenOptions selects the work needed when opening an independent handle.
type DeviceOpenOptions struct {
	Observe      bool
	SessionScope []byte
}

// DeviceOpener can defer observation to the operation and share safe state
// below independent handles. An empty SessionScope disables sharing.
type DeviceOpener interface {
	OpenDevice(ctx context.Context, id string, info DeviceInfo, secret SecretBundle, options DeviceOpenOptions) (NewDeviceResult, error)
}

// DriverPoolReader reads live pools without registering a device handle.
type DriverPoolReader interface {
	ReadMiningPools(ctx context.Context, info DeviceInfo, secret SecretBundle) ([]ConfiguredPool, error)
}

// ScopedDeviceResolver preserves an existing backend for an exact trusted
// lifecycle scope and complete connection/secret configuration. NewDevice keeps
// its unconditional replacement semantics.
type ScopedDeviceResolver interface {
	GetOrCreateDevice(ctx context.Context, id string, info DeviceInfo, secret SecretBundle, scope string) (NewDeviceResult, error)
}

const CapabilityScopedDeviceReuse = "sdk_scoped_device_reuse"

// DefaultCredentialsProvider is an optional interface that drivers can implement
// to provide default credentials for auto-authentication during pairing.
// If a driver implements this interface and returns credentials, the server
// will attempt pairing with each credential before requiring manual input.
type DefaultCredentialsProvider interface {
	// GetDefaultCredentials returns credentials to try for the given device.
	// Pass empty strings to get all known credentials (fallback for unknown devices).
	GetDefaultCredentials(ctx context.Context, manufacturer, firmwareVersion string) []UsernamePassword
}

// ModelCapabilitiesProvider returns per-(manufacturer, model) capability
// overrides merged onto the driver's base caps. Manufacturer is the
// firmware-derived display name so plugins like asicrs that handle
// multiple firmware variants on the same hardware model (S21+Braiins
// vs S21+VNish) can distinguish.
type ModelCapabilitiesProvider interface {
	GetCapabilitiesForModel(ctx context.Context, manufacturer, model string) Capabilities
}

// DiscoveryPortsProvider is an optional interface that drivers can implement
// to provide canonical discovery scan ports for server-side port derivation.
type DiscoveryPortsProvider interface {
	// GetDiscoveryPorts returns canonical discovery ports in driver-preferred order.
	// Return nil or an empty slice when the driver does not advertise discovery ports.
	GetDiscoveryPorts(ctx context.Context) []string
}

// Standard capability flags
const (
	// CoreV1 capabilities
	CapabilityPollingHost = "polling_host" // Host-side polling supported

	// Optional capabilities
	CapabilityPollingPlugin = "polling_plugin" // Plugin-side polling with Subscribe()
	CapabilityBatchStatus   = "batch_status"   // BatchStatus() support
	CapabilityStreaming     = "streaming"      // Stream-based updates

	// Discovery and pairing capabilities
	CapabilityDiscovery = "discovery" // Device discovery support
	CapabilityPairing   = "pairing"   // Device pairing support

	// CapabilityGetErrors declares that GetErrors returns the device's errors.
	// It is the name the Rust and Python SDKs already use, and is independent
	// of CapabilityErrorCount telemetry.
	CapabilityGetErrors = "get_errors"

	// Command capabilities
	CapabilityReboot             = "reboot"               // Device reboot support
	CapabilityMiningStart        = "mining_start"         // Start mining support
	CapabilityMiningStop         = "mining_stop"          // Stop mining support
	CapabilityLEDBlink           = "led_blink"            // LED blink support
	CapabilityFactoryReset       = "factory_reset"        // Factory reset support
	CapabilityCoolingModeAir     = "cooling_mode_air"     // Air cooling mode support
	CapabilityCoolingModeImmerse = "cooling_mode_immerse" // Immersion cooling mode support
	CapabilityPoolClear          = "pool_clear"           // Explicit whole-device empty-stack support with complete stored readback.
	CapabilityPoolConfig         = "pool_config"          // Pool configuration support
	// CapabilityWorkerNameDefaultNone opts out of the SDK default MAC suffix.
	// Unset worker names use the full MAC address unless this is true.
	CapabilityWorkerNameDefaultNone = "worker_name_default_none"
	CapabilityPoolPriority          = "pool_priority"     // Pool priority support
	CapabilityNativeStratumV2       = "native_stratum_v2" // Firmware speaks Stratum V2 natively
	CapabilityLogsDownload          = "logs_download"     // Device logs download support
	CapabilityLogLevels             = "log_levels"        // Device logs include a per-line log-level field
	//#nosec G101 -- Capability constant name, not actual credentials
	CapabilityUpdateMinerPassword = "update_miner_password" // Update miner web UI password support

	// Power mode capabilities
	CapabilityPowerModeEfficiency = "power_mode_efficiency" // Efficiency/low power mode support

	// Curtailment capabilities
	CapabilityCurtailFull       = "curtail_full"       // Curtail/Uncurtail support (FULL level)
	CapabilityCurtailEfficiency = "curtail_efficiency" // Efficiency-mode curtailment support

	// Telemetry capabilities
	CapabilityRealtimeTelemetry = "realtime_telemetry"    // Real-time telemetry support
	CapabilityHistoricalData    = "historical_data"       // Historical data support
	CapabilityHashrateReported  = "hashrate_reported"     // Hashrate reported
	CapabilityPowerUsage        = "power_usage_reported"  // Power usage reported
	CapabilityTemperature       = "temperature_reported"  // Temperature reported
	CapabilityFanSpeed          = "fan_speed_reported"    // Fan speed reported
	CapabilityEfficiency        = "efficiency_reported"   // Efficiency reported
	CapabilityUptime            = "uptime_reported"       // Uptime reported
	CapabilityErrorCount        = "error_count_reported"  // Error count reported
	CapabilityMinerStatus       = "miner_status_reported" // Miner status reported
	CapabilityPoolStats         = "pool_stats_reported"   // Pool stats reported
	CapabilityPerChipStats      = "per_chip_stats"        // Per-chip stats reported
	CapabilityPerBoardStats     = "per_board_stats"       // Per-board stats reported
	CapabilityPSUStats          = "psu_stats_reported"    // PSU stats reported

	// Firmware capabilities
	CapabilityFirmware            = "firmware"              // Firmware update support (generic)
	CapabilityFirmwareSelfManaged = "firmware_self_managed" // Updater reboots/verifies components and reports completed.
	CapabilityOTAUpdate           = "ota_update"            // OTA update support
	CapabilityManualUpload        = "manual_upload"         // Manual firmware upload support

	// Authentication capabilities
	CapabilityBasicAuth = "basic_auth" // Basic (username/password) authentication
)
