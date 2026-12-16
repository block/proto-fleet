package minerproxy

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"connectrpc.com/authn"
	containerspb "github.com/block/proto-fleet/server/generated/grpc/containers/v1"
	"github.com/block/proto-fleet/server/internal/domain/authz"
	"github.com/block/proto-fleet/server/internal/domain/session"
	"github.com/block/proto-fleet/server/internal/handlers/middleware"
	"github.com/stretchr/testify/require"
)

func TestV2AllowlistCapabilityTable(t *testing.T) {
	seen := map[string]bool{}
	for _, endpoint := range v2AllowlistedEndpoints {
		key := endpoint.method + " " + endpoint.rest
		require.False(t, seen[key], "duplicate allowlist entry %s", key)
		seen[key] = true
		require.NotEmpty(t, endpoint.permissions, "%s needs Fleet permissions", key)
		require.Equal(t, endpoint.permissions, permissionsFor(endpoint.method, endpoint.proxyPath()), "permissionsFor must equal the table for %s", key)
		if endpoint.method == http.MethodGet {
			require.Equal(t, containerspb.EmbeddedCapability_EMBEDDED_CAPABILITY_UNSPECIFIED, endpoint.capability, "read %s must not unlock a capability", key)
			require.Equal(t, []string{authz.PermMinerRead}, endpoint.permissions, "read %s", key)
			continue
		}
		// Each write belongs to exactly one capability: the field holds one value,
		// and it must be a named capability.
		require.NotEqual(t, containerspb.EmbeddedCapability_EMBEDDED_CAPABILITY_UNSPECIFIED, endpoint.capability, "write %s needs a capability", key)
		require.Contains(t, containerspb.EmbeddedCapability_name, int32(endpoint.capability), "write %s", key)
	}
}

func TestEmbeddedCapabilitiesUseEveryRoutePermissionAtTheSite(t *testing.T) {
	site, other := int64(42), int64(43)
	capabilitiesFor := func(scope authz.ScopeType, grantedSite *int64, permissions ...string) []containerspb.EmbeddedCapability {
		ctx := authn.SetInfo(context.Background(), &session.Info{UserID: 1, OrganizationID: 1})
		ctx = middleware.WithEffectivePermissions(ctx, authz.NewEffectivePermissions([]authz.Assignment{{ScopeType: scope, SiteID: grantedSite, Permissions: permissions}}))
		return EmbeddedCapabilities(ctx, &site)
	}

	require.Empty(t, capabilitiesFor(authz.ScopeOrg, nil, authz.PermMinerRead), "a read-only role holds no write capability")
	require.Empty(t, capabilitiesFor(authz.ScopeOrg, nil, authz.PermMinerStartMining), "mining needs start and stop for every mining route")
	require.Equal(t,
		[]containerspb.EmbeddedCapability{containerspb.EmbeddedCapability_EMBEDDED_CAPABILITY_MINING},
		capabilitiesFor(authz.ScopeSite, &site, authz.PermMinerStartMining, authz.PermMinerStopMining))
	require.Empty(t, capabilitiesFor(authz.ScopeSite, &other, authz.PermMinerStartMining, authz.PermMinerStopMining), "a grant at another site does not apply")
	require.Equal(t,
		[]containerspb.EmbeddedCapability{containerspb.EmbeddedCapability_EMBEDDED_CAPABILITY_IDENTIFY},
		capabilitiesFor(authz.ScopeOrg, nil, authz.PermMinerBlinkLED), "plant controls also need cooling mode")

	fanReversal := containerspb.EmbeddedCapability_EMBEDDED_CAPABILITY_FAN_REVERSAL
	require.Contains(t, capabilitiesFor(authz.ScopeSite, &site, authz.PermMinerSetCoolingMode), fanReversal)
	require.NotContains(t, capabilitiesFor(authz.ScopeSite, &other, authz.PermMinerSetCoolingMode), fanReversal)
	_, allowed := v2EndpointPermissions(http.MethodPost, "/api/v2/power/container/dry-cooler/fan-reverse")
	require.False(t, allowed)
	require.True(t, isUnproxyableEndpoint(http.MethodPost, "/api/v2/power/container/dry-cooler/fan-reverse"))

	all := capabilitiesFor(authz.ScopeOrg, nil, authz.PermMinerStartMining, authz.PermMinerStopMining, authz.PermMinerBlinkLED, authz.PermMinerSetPowerTarget, authz.PermMinerSetCoolingMode, authz.PermContainerPowerFeed, authz.PermContainerMainBreaker, authz.PermSiteRead, authz.PermFleetRead, authz.PermMinerRead)
	require.Equal(t, []containerspb.EmbeddedCapability{
		containerspb.EmbeddedCapability_EMBEDDED_CAPABILITY_MINING,
		containerspb.EmbeddedCapability_EMBEDDED_CAPABILITY_IDENTIFY,
		containerspb.EmbeddedCapability_EMBEDDED_CAPABILITY_POWER_TARGET,
		containerspb.EmbeddedCapability_EMBEDDED_CAPABILITY_PLANT_CONTROLS,
		containerspb.EmbeddedCapability_EMBEDDED_CAPABILITY_PLANT_ALARMS,
		containerspb.EmbeddedCapability_EMBEDDED_CAPABILITY_FAN_REVERSAL,
		containerspb.EmbeddedCapability_EMBEDDED_CAPABILITY_MAIN_BREAKER,
		containerspb.EmbeddedCapability_EMBEDDED_CAPABILITY_POWER_FEEDS,
		containerspb.EmbeddedCapability_EMBEDDED_CAPABILITY_MODULE_VOLTAGE,
		containerspb.EmbeddedCapability_EMBEDDED_CAPABILITY_RUN_IN,
	}, all)
	for capability := range containerspb.EmbeddedCapability_name {
		if _, routed := capabilityPermissions()[containerspb.EmbeddedCapability(capability)]; !routed {
			require.False(t, slices.Contains(all, containerspb.EmbeddedCapability(capability)), "a capability with no route is never granted")
		}
	}
}
