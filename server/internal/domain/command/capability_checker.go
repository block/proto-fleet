package command

import (
	"context"
	"database/sql"
	"math"

	capabilitiespb "github.com/block/proto-fleet/server/generated/grpc/capabilities/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/minercommand/v1"
	pairingpb "github.com/block/proto-fleet/server/generated/grpc/pairing/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

// CapabilitiesProvider retrieves miner capabilities for devices.
// This interface is implemented by the plugins.Service.
type CapabilitiesProvider interface {
	GetMinerCapabilitiesForDevice(ctx context.Context, device *pairingpb.Device) *capabilitiespb.MinerCapabilities
}

type commandCapabilityChecker interface {
	SetDeviceIdentifierResolver(resolver DeviceIdentifierResolver)
	CheckCapabilities(ctx context.Context, selector *pb.DeviceSelector, commandType pb.CommandType, orgID int64) (*pb.CheckCommandCapabilitiesResponse, error)
	CheckCurtailCapabilities(ctx context.Context, selector *pb.DeviceSelector, level sdk.CurtailLevel, orgID int64) (CurtailSupport, error)
}

// CurtailSupport reports which devices can run a curtail level. A device in
// neither set has no live record, or its driver is not loaded, so a later
// attempt can still succeed.
type CurtailSupport struct {
	Supported   map[string]bool
	Unsupported map[string]bool
}

// CheckCurtailCapabilities validates the exact requested level at admission.
func (c *CapabilityChecker) CheckCurtailCapabilities(ctx context.Context, selector *pb.DeviceSelector, level sdk.CurtailLevel, orgID int64) (CurtailSupport, error) {
	capability := sdk.CapabilityCurtailFull
	switch level {
	case sdk.CurtailLevelFull:
	case sdk.CurtailLevelEfficiency:
		capability = sdk.CapabilityCurtailEfficiency
	case sdk.CurtailLevelUnspecified:
		return CurtailSupport{}, fleeterror.NewInvalidArgumentError("curtail level is required")
	default:
		return CurtailSupport{}, fleeterror.NewInvalidArgumentError("curtail level is required")
	}
	devices, err := c.getDeviceInfo(ctx, selector, orgID)
	if err != nil {
		return CurtailSupport{}, err
	}
	return c.curtailSupport(ctx, devices, capability), nil
}

func (c *CapabilityChecker) curtailSupport(ctx context.Context, devices []deviceInfo, capability string) CurtailSupport {
	support := CurtailSupport{Supported: map[string]bool{}, Unsupported: map[string]bool{}}
	for _, device := range devices {
		capabilities := c.minerCapabilities(ctx, device)
		if capabilities == nil || capabilities.Commands == nil {
			continue
		}
		if hasCapability(capabilities.Commands, capabilities.Firmware, capability) {
			support.Supported[device.DeviceIdentifier] = true
		} else {
			support.Unsupported[device.DeviceIdentifier] = true
		}
	}
	return support
}

// CapabilityChecker validates command support for devices.
type CapabilityChecker struct {
	conn                 *sql.DB
	capabilitiesProvider CapabilitiesProvider
	deviceResolver       DeviceIdentifierResolver
}

// NewCapabilityChecker creates a new capability checker.
func NewCapabilityChecker(conn *sql.DB, provider CapabilitiesProvider) *CapabilityChecker {
	return &CapabilityChecker{
		conn:                 conn,
		capabilitiesProvider: provider,
	}
}

// SetDeviceIdentifierResolver injects the rich-filter resolver used to resolve
// the all_matching_filter selector case to device identifiers before the
// capability lookup. See Service.SetDeviceIdentifierResolver.
func (c *CapabilityChecker) SetDeviceIdentifierResolver(r DeviceIdentifierResolver) {
	c.deviceResolver = r
}

// deviceInfo holds device information needed for capability checking.
type deviceInfo struct {
	DeviceIdentifier string
	Manufacturer     string
	Model            string
	FirmwareVersion  string
	DriverName       string
}

// newDeviceInfo creates a deviceInfo from raw database fields.
func newDeviceInfo(deviceIdentifier string, manufacturer, model, firmwareVersion sql.NullString, driverName string) deviceInfo {
	return deviceInfo{
		DeviceIdentifier: deviceIdentifier,
		Manufacturer:     stringOrEmpty(manufacturer),
		Model:            stringOrEmpty(model),
		FirmwareVersion:  stringOrEmpty(firmwareVersion),
		DriverName:       driverName,
	}
}

// CheckCapabilities validates command support for all devices in the selector.
// Returns a response with supported/unsupported counts, groups, and identifiers.
func (c *CapabilityChecker) CheckCapabilities(
	ctx context.Context,
	selector *pb.DeviceSelector,
	cmdType pb.CommandType,
	orgID int64,
) (*pb.CheckCommandCapabilitiesResponse, error) {
	if selector == nil {
		return nil, fleeterror.NewInvalidArgumentError("device selector is required")
	}

	requiredCaps := GetRequiredCapabilities(cmdType)
	if len(requiredCaps) == 0 {
		return nil, fleeterror.NewInvalidArgumentErrorf("unknown or unsupported command type: %v", cmdType)
	}

	// DEFAULT_PASSWORD miners are command-eligible in Fleet; the miner firmware
	// or driver decides whether a specific operation is currently allowed.
	devices, err := c.getDeviceInfo(ctx, selector, orgID)
	if err != nil {
		return nil, err
	}

	return c.checkDeviceCapabilities(ctx, devices, requiredCaps), nil
}

// getDeviceInfo retrieves device information based on the selector.
func (c *CapabilityChecker) getDeviceInfo(
	ctx context.Context,
	selector *pb.DeviceSelector,
	orgID int64,
) ([]deviceInfo, error) {
	switch x := selector.SelectionType.(type) {
	case *pb.DeviceSelector_AllDevices:
		return c.getAllDeviceInfo(ctx, orgID)
	case *pb.DeviceSelector_IncludeDevices:
		return c.getDeviceInfoByDeviceIdentifiers(ctx, x.IncludeDevices.DeviceIdentifiers, orgID)
	case *pb.DeviceSelector_AllMatchingFilter:
		// Filtered "select all": resolve the rich filter to identifiers first so
		// the capability check evaluates exactly the filtered set instead of the
		// whole org.
		if c.deviceResolver == nil {
			return nil, fleeterror.NewInternalError("device identifier resolver not configured for all_matching_filter selector")
		}
		identifiers, err := c.deviceResolver.ResolveDeviceIdentifiers(ctx, fleetSelectorForMatchingFilter(x.AllMatchingFilter), orgID)
		if err != nil {
			return nil, err
		}
		return c.getDeviceInfoByDeviceIdentifiers(ctx, identifiers, orgID)
	default:
		return nil, fleeterror.NewInternalErrorf("unknown device selector type: %T", x)
	}
}

// getAllDeviceInfo retrieves info for command-eligible devices in the organization.
func (c *CapabilityChecker) getAllDeviceInfo(ctx context.Context, orgID int64) ([]deviceInfo, error) {
	return db.WithTransaction(ctx, c.conn, func(q sqlc.Querier) ([]deviceInfo, error) {
		rows, err := q.GetAllDeviceInfoForCapabilityCheck(ctx, orgID)
		if err != nil {
			return nil, fleeterror.NewInternalErrorf("error getting device info: %v", err)
		}

		devices := make([]deviceInfo, len(rows))
		for i, row := range rows {
			devices[i] = newDeviceInfo(row.DeviceIdentifier, row.Manufacturer, row.Model, row.FirmwareVersion, row.DriverName)
		}
		return devices, nil
	})
}

// getDeviceInfoByDeviceIdentifiers retrieves info for specific device identifiers.
func (c *CapabilityChecker) getDeviceInfoByDeviceIdentifiers(
	ctx context.Context,
	deviceIdentifiers []string,
	orgID int64,
) ([]deviceInfo, error) {
	if len(deviceIdentifiers) == 0 {
		return []deviceInfo{}, nil
	}

	return db.WithTransaction(ctx, c.conn, func(q sqlc.Querier) ([]deviceInfo, error) {
		rows, err := q.GetDeviceInfoForCapabilityCheck(ctx, sqlc.GetDeviceInfoForCapabilityCheckParams{
			DeviceIdentifiers: deviceIdentifiers,
			OrgID:             orgID,
		})
		if err != nil {
			return nil, fleeterror.NewInternalErrorf("error getting device info: %v", err)
		}

		devices := make([]deviceInfo, len(rows))
		for i, row := range rows {
			devices[i] = newDeviceInfo(row.DeviceIdentifier, row.Manufacturer, row.Model, row.FirmwareVersion, row.DriverName)
		}
		return devices, nil
	})
}

// checkDeviceCapabilities checks capabilities for each device and groups results.
func (c *CapabilityChecker) checkDeviceCapabilities(
	ctx context.Context,
	devices []deviceInfo,
	requiredCaps []string,
) *pb.CheckCommandCapabilitiesResponse {
	var supportedIdentifiers []string
	unsupportedByGroup := make(map[string]*pb.UnsupportedMinerGroup)

	for _, device := range devices {
		if c.deviceSupportsCommand(ctx, device, requiredCaps) {
			supportedIdentifiers = append(supportedIdentifiers, device.DeviceIdentifier)
		} else {
			groupKey := device.Model + "|" + device.FirmwareVersion
			if group, exists := unsupportedByGroup[groupKey]; exists {
				group.Count++
			} else {
				model := device.Model
				if model == "" {
					model = "Unknown"
				}
				firmware := device.FirmwareVersion
				if firmware == "" {
					firmware = "Unknown"
				}
				unsupportedByGroup[groupKey] = &pb.UnsupportedMinerGroup{
					FirmwareVersion: firmware,
					Model:           model,
					Count:           1,
				}
			}
		}
	}

	unsupportedGroups := make([]*pb.UnsupportedMinerGroup, 0, len(unsupportedByGroup))
	for _, group := range unsupportedByGroup {
		unsupportedGroups = append(unsupportedGroups, group)
	}

	supportedCount := safeIntToInt32(len(supportedIdentifiers))
	unsupportedCount := safeIntToInt32(len(devices)) - supportedCount
	totalCount := safeIntToInt32(len(devices))

	return &pb.CheckCommandCapabilitiesResponse{
		SupportedCount:             supportedCount,
		UnsupportedCount:           unsupportedCount,
		TotalCount:                 totalCount,
		AllSupported:               unsupportedCount == 0,
		NoneSupported:              supportedCount == 0 && totalCount > 0,
		UnsupportedGroups:          unsupportedGroups,
		SupportedDeviceIdentifiers: supportedIdentifiers,
	}
}

// minerCapabilities returns nil when the device's driver is not loaded.
func (c *CapabilityChecker) minerCapabilities(ctx context.Context, device deviceInfo) *capabilitiespb.MinerCapabilities {
	return c.capabilitiesProvider.GetMinerCapabilitiesForDevice(ctx, &pairingpb.Device{
		Manufacturer: device.Manufacturer,
		Model:        device.Model,
		DriverName:   device.DriverName,
	})
}

// deviceSupportsCommand checks if a device supports the command.
func (c *CapabilityChecker) deviceSupportsCommand(
	ctx context.Context,
	device deviceInfo,
	requiredCaps []string,
) bool {
	capabilities := c.minerCapabilities(ctx, device)

	if capabilities == nil || capabilities.Commands == nil {
		return false
	}

	if requiresAllCapabilities(requiredCaps) {
		if capabilities.Firmware.GetSelfManagedCompletion() {
			return capabilities.Firmware.GetManualUploadSupported()
		}
		return hasAllCapabilities(capabilities.Commands, capabilities.Firmware, requiredCaps)
	}

	return hasAnyCapability(capabilities.Commands, capabilities.Firmware, requiredCaps)
}

func requiresAllCapabilities(requiredCaps []string) bool {
	hasManualUpload := false
	hasReboot := false
	for _, cap := range requiredCaps {
		switch cap {
		case sdk.CapabilityManualUpload:
			hasManualUpload = true
		case sdk.CapabilityReboot:
			hasReboot = true
		}
	}
	return hasManualUpload && hasReboot
}

func hasAllCapabilities(commands *capabilitiespb.CommandCapabilities, firmware *capabilitiespb.FirmwareCapabilities, requiredCaps []string) bool {
	for _, cap := range requiredCaps {
		if !hasCapability(commands, firmware, cap) {
			return false
		}
	}
	return true
}

// hasAnyCapability checks if the device capabilities include any of the required capabilities.
func hasAnyCapability(commands *capabilitiespb.CommandCapabilities, firmware *capabilitiespb.FirmwareCapabilities, requiredCaps []string) bool {
	for _, cap := range requiredCaps {
		if hasCapability(commands, firmware, cap) {
			return true
		}
	}
	return false
}

func hasCapability(commands *capabilitiespb.CommandCapabilities, firmware *capabilitiespb.FirmwareCapabilities, capability string) bool {
	switch capability {
	case sdk.CapabilityReboot:
		return commands.RebootSupported
	case sdk.CapabilityMiningStart:
		return commands.MiningStartSupported
	case sdk.CapabilityMiningStop:
		return commands.MiningStopSupported
	case sdk.CapabilityLEDBlink:
		return commands.LedBlinkSupported
	case sdk.CapabilityCoolingModeAir:
		return commands.AirCoolingSupported
	case sdk.CapabilityCoolingModeImmerse:
		return commands.ImmersionCoolingSupported
	case sdk.CapabilityPoolConfig:
		return commands.PoolSwitchingSupported
	case sdk.CapabilityLogsDownload:
		return commands.LogsDownloadSupported
	case sdk.CapabilityManualUpload:
		return firmware != nil && firmware.ManualUploadSupported
	case sdk.CapabilityFactoryReset:
		return commands.FactoryResetSupported
	case sdk.CapabilityPowerModeEfficiency:
		return commands.PowerModeEfficiencySupported
	case sdk.CapabilityUpdateMinerPassword:
		return commands.UpdateMinerPasswordSupported
	case sdk.CapabilityCurtailFull:
		return commands.CurtailFullSupported
	case sdk.CapabilityCurtailEfficiency:
		return commands.CurtailEfficiencySupported
	default:
		return false
	}
}

// stringOrEmpty returns the string value or empty string if the sql.NullString is not valid.
func stringOrEmpty(ns sql.NullString) string {
	if ns.Valid {
		return ns.String
	}
	return ""
}

// safeIntToInt32 safely converts int to int32.
func safeIntToInt32(i int) int32 {
	if i > math.MaxInt32 || i < math.MinInt32 {
		return 0
	}
	return int32(i)
}
