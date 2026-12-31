package minerproxy

import (
	"context"
	"net/http"
	"slices"
	"strings"

	containerspb "github.com/block/proto-fleet/server/generated/grpc/containers/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/domain/commandtype"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/handlers/middleware"
)

// v2Endpoint describes an allowed method and path. A single-segment wildcard
// is used only for hashboard/module identifiers, never for control names.
// Fleet authorization is required independently of miner bearer authentication.
type v2Endpoint struct {
	method       string
	rest         string
	requiresAuth bool
	// nil keeps unclassified operations conservative; zero is StartMining.
	commandKind *commandtype.Type
	// Every permission the caller must hold at the device site.
	permissions []string
	// The embedded ProtoOS write function this route serves. Reads have none.
	capability containerspb.EmbeddedCapability
}

// proxyPath returns the canonical upstream path this endpoint forwards to.
func (e v2Endpoint) proxyPath() string {
	return "/api/v2/" + e.rest
}

// Board detail shares its path prefix with named control operations.
const macOctetPattern = "[0-9a-fA-F][0-9a-fA-F]"

var (
	permsRead        = []string{authz.PermMinerRead}
	permsStart       = []string{authz.PermMinerStartMining}
	permsStop        = []string{authz.PermMinerStopMining}
	permsStartStop   = []string{authz.PermMinerStartMining, authz.PermMinerStopMining}
	permsBlinkLED    = []string{authz.PermMinerBlinkLED}
	permsPowerTarget = []string{authz.PermMinerSetPowerTarget}
	permsCoolingMode = []string{authz.PermMinerSetCoolingMode}
	permsRunIn       = []string{authz.PermMinerStartMining, authz.PermMinerStopMining, authz.PermMinerSetPowerTarget}
	// Same permissions as the Fleet equipment commands (authorizeEquipmentWrite).
	permsEquipment = []string{authz.PermSiteRead, authz.PermFleetRead, authz.PermMinerRead, authz.PermMinerSetCoolingMode, authz.PermMinerSetPowerTarget}
	// Same reads as the Fleet power-feed RPCs (authorizePowerFeedControl), so a
	// control grant without them cannot reach the controller through the proxy.
	permsPowerFeed    = []string{authz.PermSiteRead, authz.PermFleetRead, authz.PermMinerRead, authz.PermContainerPowerFeed}
	permsMainBreaker  = []string{authz.PermSiteRead, authz.PermFleetRead, authz.PermMinerRead, authz.PermContainerMainBreaker}
	capMining         = containerspb.EmbeddedCapability_EMBEDDED_CAPABILITY_MINING
	capIdentify       = containerspb.EmbeddedCapability_EMBEDDED_CAPABILITY_IDENTIFY
	capPowerTarget    = containerspb.EmbeddedCapability_EMBEDDED_CAPABILITY_POWER_TARGET
	capPlantControls  = containerspb.EmbeddedCapability_EMBEDDED_CAPABILITY_PLANT_CONTROLS
	capRunIn          = containerspb.EmbeddedCapability_EMBEDDED_CAPABILITY_RUN_IN
	capPlantAlarms    = containerspb.EmbeddedCapability_EMBEDDED_CAPABILITY_PLANT_ALARMS
	capPowerFeeds     = containerspb.EmbeddedCapability_EMBEDDED_CAPABILITY_POWER_FEEDS
	capMainBreaker    = containerspb.EmbeddedCapability_EMBEDDED_CAPABILITY_MAIN_BREAKER
	capModuleVoltage  = containerspb.EmbeddedCapability_EMBEDDED_CAPABILITY_MODULE_VOLTAGE
	setContainerCtrl  = new(commandtype.SetContainerControl)
	setTankMiningKind = new(commandtype.SetTankMining)
	alarmActionKind   = new(commandtype.ContainerAlarmAction)
	powerFeedKind     = new(commandtype.ControlPowerFeed)
)

// v2AllowlistedEndpoints is the single source of truth for which MDK v2
// endpoints the proxy accepts, their miner authentication, their Fleet
// permissions, the embedded capability each write serves, and any qualified
// synchronous command contract. Unclassified mutations retain recovery evidence.
// CT1 endpoints do not use MDK v1 login; Fleet still authenticates the caller,
// validates the miner target, and checks the operation permissions.
var v2AllowlistedEndpoints = []v2Endpoint{
	{method: http.MethodGet, rest: "system/info", permissions: permsRead},
	{method: http.MethodGet, rest: "system/status", permissions: permsRead},
	{method: http.MethodGet, rest: "system/ha", permissions: permsRead},
	{method: http.MethodGet, rest: "container/map", permissions: permsRead},
	{method: http.MethodGet, rest: "mining/status", permissions: permsRead},
	{method: http.MethodGet, rest: "mining/target-power", permissions: permsRead},
	{method: http.MethodGet, rest: "telemetry/container", permissions: permsRead},
	{method: http.MethodGet, rest: "telemetry/container/alarms", permissions: permsRead},
	{method: http.MethodGet, rest: "telemetry/container/events", permissions: permsRead},
	{method: http.MethodGet, rest: "telemetry/timeseries", permissions: permsRead},
	{method: http.MethodGet, rest: "telemetry/shares/history", permissions: permsRead},
	{method: http.MethodGet, rest: "pools", permissions: permsRead},
	{method: http.MethodGet, rest: "pools/diagnostics", permissions: permsRead},
	{method: http.MethodGet, rest: "power/container/controls", permissions: permsRead},
	{method: http.MethodGet, rest: "power/feeds", permissions: permsRead},
	{method: http.MethodGet, rest: "power/recovery/active", permissions: permsRead},
	{method: http.MethodGet, rest: "mining/modules/voltage", permissions: permsRead},
	{method: http.MethodGet, rest: "hashboards/" + strings.Repeat(macOctetPattern+":", 5) + macOctetPattern, permissions: permsRead},
	{method: http.MethodGet, rest: "hashboards/*/asics", permissions: permsRead},
	{method: http.MethodPut, rest: "mining/target-power", commandKind: new(commandtype.SetPowerTarget), permissions: permsPowerTarget, capability: capPowerTarget},
	{method: http.MethodPost, rest: "mining/start", commandKind: new(commandtype.StartMining), permissions: permsStart, capability: capMining},
	{method: http.MethodPost, rest: "mining/stop", commandKind: new(commandtype.StopMining), permissions: permsStop, capability: capMining},
	{method: http.MethodPost, rest: "mining/scoped/start", commandKind: setTankMiningKind, permissions: permsStart, capability: capMining},
	{method: http.MethodPost, rest: "mining/scoped/stop", commandKind: setTankMiningKind, permissions: permsStop, capability: capMining},
	// Clearing isolation re-aligns boards with the cluster's mining intent,
	// which can either start or stop mining.
	{method: http.MethodPost, rest: "mining/isolation", permissions: permsStartStop, capability: capMining},
	{method: http.MethodPost, rest: "hashboards/identify-led", permissions: permsBlinkLED, capability: capIdentify},
	{method: http.MethodPost, rest: "modules/*/run-in", permissions: permsRunIn, capability: capRunIn},
	{method: http.MethodPost, rest: "power/container/controls/coolant_pump", commandKind: setContainerCtrl, permissions: permsCoolingMode, capability: capPlantControls},
	{method: http.MethodPost, rest: "power/container/controls/dry_cooler", commandKind: setContainerCtrl, permissions: permsCoolingMode, capability: capPlantControls},
	{method: http.MethodPost, rest: "power/container/controls/dry_cooler_auto", commandKind: setContainerCtrl, permissions: permsCoolingMode, capability: capPlantControls},
	{method: http.MethodPost, rest: "power/container/controls/tank_led_light", commandKind: setContainerCtrl, permissions: permsBlinkLED, capability: capPlantControls},
	{method: http.MethodPost, rest: "power/container/controls/air_conditioner_1", commandKind: setContainerCtrl, permissions: permsCoolingMode, capability: capPlantControls},
	{method: http.MethodPost, rest: "power/container/controls/air_conditioner_2", commandKind: setContainerCtrl, permissions: permsCoolingMode, capability: capPlantControls},
	{method: http.MethodPost, rest: "power/container/setpoints/coolant_pump_speed_hz", commandKind: setContainerCtrl, permissions: permsCoolingMode, capability: capPlantControls},
	{method: http.MethodPost, rest: "power/container/setpoints/dry_cooler_auto_temp_c", commandKind: setContainerCtrl, permissions: permsCoolingMode, capability: capPlantControls},
	{method: http.MethodPost, rest: "power/container/setpoints/dry_cooler_manual_speed_percent", commandKind: setContainerCtrl, permissions: permsCoolingMode, capability: capPlantControls},
	{method: http.MethodPost, rest: "power/container/setpoints/air_conditioner_1_temp_c", commandKind: setContainerCtrl, permissions: permsCoolingMode, capability: capPlantControls},
	{method: http.MethodPost, rest: "power/container/setpoints/air_conditioner_2_temp_c", commandKind: setContainerCtrl, permissions: permsCoolingMode, capability: capPlantControls},
	// Alarm and feed writes are single synchronous controller calls, as on the
	// Fleet command path. A returned call leaves no unresolved write.
	{method: http.MethodPost, rest: "power/container/alarm/mute", commandKind: alarmActionKind, permissions: permsEquipment, capability: capPlantAlarms},
	{method: http.MethodPost, rest: "power/container/alarm/reset", commandKind: alarmActionKind, permissions: permsEquipment, capability: capPlantAlarms},
	{method: http.MethodPost, rest: "power/container/main-circuit-breaker", permissions: permsMainBreaker, capability: capMainBreaker},
	// The controller owns a cycle's restore and reports it as its recovery cycle.
	{method: http.MethodPost, rest: "power/feeds/*/state", commandKind: powerFeedKind, permissions: permsPowerFeed, capability: capPowerFeeds},
	// The ProtoOS view re-reads the setting after each voltage write.
	{method: http.MethodPut, rest: "mining/modules/*/voltage/fixed", permissions: permsPowerTarget, capability: capModuleVoltage},
	{method: http.MethodDelete, rest: "mining/modules/*/voltage/fixed", permissions: permsPowerTarget, capability: capModuleVoltage},
}

// v2EndpointPermissions returns the table permissions for an allowlisted MDK v2
// proxy path, or false for any other path.
func v2EndpointPermissions(method, proxyPath string) ([]string, bool) {
	rest, ok := strings.CutPrefix(proxyPath, "/api/v2/")
	if !ok {
		return nil, false
	}
	endpoint, ok := lookupV2Endpoint(method, rest)
	if !ok {
		return nil, false
	}
	return endpoint.permissions, true
}

// changesMining reports a request that can start or stop boards of a container.
func changesMining(method, proxyPath string) bool {
	rest, _ := strings.CutPrefix(proxyPath, "/api/v2/")
	endpoint, ok := lookupV2Endpoint(method, rest)
	return ok && (endpoint.capability == capMining || endpoint.capability == capRunIn)
}

// refuseCurtailed applies the lock that also refuses operator commands. While
// mining groups are disabled, the controller accepts a start during an event. This
// check needs the binding locks, because the stop command of the event waits for
// them too. Thus a request that waited cannot start the container after that stop.
func refuseCurtailed(ctx context.Context, q sqlc.Querier, binding sqlc.GetProtoMinerProxyTargetRow) error {
	curtailed, err := q.ListActiveCurtailedDevicesByOrg(ctx, binding.OrgID)
	if err != nil {
		return fleeterror.NewInternalErrorf("failed to list curtailed devices: %v", err)
	}
	if slices.Contains(curtailed, binding.DeviceIdentifier) {
		return fleeterror.NewFailedPreconditionError("this container is part of an active curtailment event")
	}
	return nil
}

// capabilityPermissions includes dedicated Fleet commands and the proxy routes each capability unlocks.
func capabilityPermissions() map[containerspb.EmbeddedCapability][]string {
	result := map[containerspb.EmbeddedCapability][]string{
		// The PLC procedure exceeds the proxy timeout. Only the dedicated RPC can start it.
		containerspb.EmbeddedCapability_EMBEDDED_CAPABILITY_FAN_REVERSAL: permsCoolingMode,
	}
	for _, endpoint := range v2AllowlistedEndpoints {
		if endpoint.capability == containerspb.EmbeddedCapability_EMBEDDED_CAPABILITY_UNSPECIFIED {
			continue
		}
		permissions := slices.Concat(result[endpoint.capability], endpoint.permissions)
		slices.Sort(permissions)
		result[endpoint.capability] = slices.Compact(permissions)
	}
	return result
}

// EmbeddedCapabilities returns the embedded ProtoOS write functions whose every
// route the caller can use at the device site. The proxy still authorizes each
// request; this list lets the embedded view hide controls that would fail.
func EmbeddedCapabilities(ctx context.Context, siteID *int64) []containerspb.EmbeddedCapability {
	byCapability := capabilityPermissions()
	held := map[string]bool{}
	result := []containerspb.EmbeddedCapability{}
	for capability, permissions := range byCapability {
		granted := len(permissions) > 0
		for _, permission := range permissions {
			allowed, seen := held[permission]
			if !seen {
				_, err := middleware.RequirePermission(ctx, permission, authz.ResourceContext{SiteID: siteID})
				allowed = err == nil
				held[permission] = allowed
			}
			if !allowed {
				granted = false
				break
			}
		}
		if granted {
			result = append(result, capability)
		}
	}
	slices.Sort(result)
	return result
}
