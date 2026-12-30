package deployment

import (
	"errors"
	"fmt"
	"math"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"
)

var fleetDeploymentEnvironmentKeys = []string{
	"HTTP_TRUSTED_PROXY_CIDRS",
	"FLEET_RUNTIME_METRICS_ENABLED",
	"TIMESCALEDB_TRACK_TELEMETRY_FRESHNESS",
	"TELEMETRY_METRIC_TIMEOUT",
	"DD_API_KEY",
	"DD_ENV",
	"DD_SITE",
	"ENABLE_BETA_ALERTS",
	"ENABLE_SYSTEM_MONITORING",
	"ENABLE_TRACING",
	"FLEET_TELEMETRY_SAMPLE_RATE",
	"FLEET_TELEMETRY_TRUST_INCOMING_TRACES",
	"MARKET_DATA_ENABLED",
	"MARKET_DATA_REFRESH_INTERVAL",
	"MARKET_DATA_PRICE_PROVIDER",
	"MARKET_DATA_COINBASE_URL",
	"MARKET_DATA_COINGECKO_URL",
	"MARKET_DATA_COINGECKO_API_KEY",
	"MARKET_DATA_MEMPOOL_URL",
	"SV2_TRANSLATOR_ENABLED",
	"SV2_TRANSLATOR_LISTEN_ADDRESS",
	"SV2_TRANSLATOR_ADVERTISE_HOST",
	"SV2_TRANSLATOR_AUTO_ADVERTISE_SUBNETS",
	"SV2_TRANSLATOR_MINING_SUBNETS",
	"SV2_TRANSLATOR_PORT_MIN",
	"SV2_TRANSLATOR_PORT_MAX",
}

type fleetApplicationProfile map[string]string

func fleetApplicationEnvironment(lookup func(string) (string, bool)) (fleetApplicationProfile, error) {
	values := make(map[string]string, len(fleetDeploymentEnvironmentKeys))
	for _, key := range fleetDeploymentEnvironmentKeys {
		value, ok := lookup(key)
		if !ok {
			continue
		}
		if !envLine.MatchString(key + "=" + value) {
			return nil, fmt.Errorf("%s contains an unsupported value", key)
		}
		values[key] = value
	}
	return fleetApplicationProfileFromValues(values, true)
}

func captureFleetApplicationEnvironment() (fleetApplicationProfile, error) {
	profile, profileErr := fleetApplicationEnvironment(os.LookupEnv)
	unsetErr := clearFleetApplicationAPIKeys()
	if profileErr != nil {
		return nil, profileErr
	}
	if unsetErr != nil {
		return nil, unsetErr
	}
	return profile, nil
}

func clearFleetApplicationAPIKeys() error {
	for _, key := range []string{"DD_API_KEY", "MARKET_DATA_COINGECKO_API_KEY"} {
		if err := os.Unsetenv(key); err != nil {
			return fmt.Errorf("clear %s from the installer environment: %w", key, err)
		}
	}
	return nil
}

func loadFleetApplicationProfileFile(path string, defaultBetaAlerts bool) (fleetApplicationProfile, error) {
	values, err := loadFleetEnvironment(path)
	if err != nil {
		return nil, fmt.Errorf("Fleet environment rejected: %w", err)
	}
	return fleetApplicationProfileFromValues(values, defaultBetaAlerts)
}

func parseFleetDeploymentEnvironment(contents []byte) (fleetApplicationProfile, error) {
	values, err := parseFleetEnvironment(strings.NewReader(string(contents)))
	if err != nil {
		return nil, fmt.Errorf("Fleet environment %w", err)
	}
	return fleetApplicationProfileFromValues(values, true)
}

func fleetApplicationProfileFromValues(values map[string]string, defaultBetaAlerts bool) (fleetApplicationProfile, error) {
	profile := make(fleetApplicationProfile, len(fleetDeploymentEnvironmentKeys))
	for _, key := range fleetDeploymentEnvironmentKeys {
		if value, ok := values[key]; ok {
			profile[key] = value
		}
	}
	for _, key := range []string{"MARKET_DATA_ENABLED", "TIMESCALEDB_TRACK_TELEMETRY_FRESHNESS", "FLEET_RUNTIME_METRICS_ENABLED", "SV2_TRANSLATOR_ENABLED"} {
		if _, ok := profile[key]; ok {
			enabled, err := fleetFeatureFlagOrDefault(profile, key, false)
			if err != nil {
				return nil, err
			}
			profile[key] = strconv.FormatBool(enabled)
		}
	}
	if cidrs := profile["SV2_TRANSLATOR_AUTO_ADVERTISE_SUBNETS"]; cidrs != "" {
		for _, value := range strings.Split(cidrs, ",") {
			if _, err := netip.ParsePrefix(strings.TrimSpace(value)); err != nil {
				return nil, fmt.Errorf("SV2_TRANSLATOR_AUTO_ADVERTISE_SUBNETS: %w", err)
			}
		}
	}
	if cidrs := profile["SV2_TRANSLATOR_MINING_SUBNETS"]; cidrs != "" {
		var normalized []string
		for _, value := range strings.Split(cidrs, ",") {
			prefix, err := netip.ParsePrefix(strings.TrimSpace(value))
			if err != nil || !prefix.Addr().Is4() {
				return nil, errors.New("SV2_TRANSLATOR_MINING_SUBNETS must contain comma-separated IPv4 CIDR prefixes")
			}
			normalized = append(normalized, prefix.Masked().String())
		}
		profile["SV2_TRANSLATOR_MINING_SUBNETS"] = strings.Join(normalized, ",")
	}
	for _, key := range []string{"SV2_TRANSLATOR_PORT_MIN", "SV2_TRANSLATOR_PORT_MAX"} {
		if raw, ok := profile[key]; ok {
			port, err := strconv.Atoi(raw)
			if err != nil || port < 24000 || port > 28999 {
				return nil, fmt.Errorf("%s must be an integer from 24000 to 28999", key)
			}
		}
	}
	if minRaw, hasMin := profile["SV2_TRANSLATOR_PORT_MIN"]; hasMin {
		if maxRaw, hasMax := profile["SV2_TRANSLATOR_PORT_MAX"]; hasMax {
			minPort, _ := strconv.Atoi(minRaw)
			maxPort, _ := strconv.Atoi(maxRaw)
			if minPort > maxPort {
				return nil, errors.New("SV2_TRANSLATOR_PORT_MIN must not exceed SV2_TRANSLATOR_PORT_MAX")
			}
		}
	}
	if cidrs := profile["HTTP_TRUSTED_PROXY_CIDRS"]; cidrs != "" {
		for _, value := range strings.Split(cidrs, ",") {
			if _, err := netip.ParsePrefix(strings.TrimSpace(value)); err != nil {
				return nil, fmt.Errorf("HTTP_TRUSTED_PROXY_CIDRS: %w", err)
			}
		}
	}
	if value, ok := profile["TELEMETRY_METRIC_TIMEOUT"]; ok {
		timeout, err := time.ParseDuration(value)
		if err != nil || timeout <= 0 {
			return nil, errors.New("TELEMETRY_METRIC_TIMEOUT must be a positive duration")
		}
	}
	betaAlerts, err := fleetFeatureFlagOrDefault(profile, "ENABLE_BETA_ALERTS", defaultBetaAlerts)
	if err != nil {
		return nil, err
	}
	systemMonitoring, err := fleetFeatureFlagOrDefault(profile, "ENABLE_SYSTEM_MONITORING", false)
	if err != nil {
		return nil, err
	}
	tracing, err := fleetFeatureFlagOrDefault(profile, "ENABLE_TRACING", false)
	if err != nil {
		return nil, err
	}
	if !tracing {
		delete(profile, "DD_API_KEY")
	}
	if systemMonitoring && !betaAlerts {
		return nil, errors.New("ENABLE_SYSTEM_MONITORING=true requires ENABLE_BETA_ALERTS=true")
	}
	if site := profile["DD_SITE"]; site != "" && !validDatadogSite(site) {
		return nil, errors.New("DD_SITE must be an official Datadog site")
	}
	if tracing && profile["DD_API_KEY"] == "" {
		return nil, errors.New("ENABLE_TRACING=true requires DD_API_KEY")
	}
	if tracing {
		if value, ok := profile["FLEET_TELEMETRY_SAMPLE_RATE"]; ok {
			sampleRate, parseErr := strconv.ParseFloat(value, 64)
			if parseErr != nil || math.IsNaN(sampleRate) || sampleRate < 0 || sampleRate > 1 {
				return nil, errors.New("FLEET_TELEMETRY_SAMPLE_RATE must be a number from 0.0 to 1.0")
			}
		}
		if _, ok := profile["FLEET_TELEMETRY_TRUST_INCOMING_TRACES"]; ok {
			trustIncoming, parseErr := fleetFeatureFlagOrDefault(profile, "FLEET_TELEMETRY_TRUST_INCOMING_TRACES", false)
			if parseErr != nil {
				return nil, parseErr
			}
			profile["FLEET_TELEMETRY_TRUST_INCOMING_TRACES"] = strconv.FormatBool(trustIncoming)
		}
	}
	profile["ENABLE_BETA_ALERTS"] = strconv.FormatBool(betaAlerts)
	profile["ENABLE_SYSTEM_MONITORING"] = strconv.FormatBool(systemMonitoring)
	profile["ENABLE_TRACING"] = strconv.FormatBool(tracing)
	return profile, nil
}

func validDatadogSite(site string) bool {
	switch site {
	case "datadoghq.com",
		"us3.datadoghq.com",
		"us5.datadoghq.com",
		"datadoghq.eu",
		"ap1.datadoghq.com",
		"ap2.datadoghq.com",
		"uk1.datadoghq.com",
		"ddog-gov.com",
		"us2.ddog-gov.com":
		return true
	default:
		return false
	}
}

func fleetFeatureFlagOrDefault(values map[string]string, name string, fallback bool) (bool, error) {
	value, ok := values[name]
	if !ok {
		return fallback, nil
	}
	switch strings.ToLower(value) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, fmt.Errorf("%s must be true or false", name)
	}
}

func renderFleetDeploymentEnvironment(profile fleetApplicationProfile) []byte {
	var environment strings.Builder
	for _, key := range fleetDeploymentEnvironmentKeys {
		value, ok := profile[key]
		if ok {
			fmt.Fprintf(&environment, "%s=%s\n", key, value)
		}
	}
	return []byte(environment.String())
}

func (profile fleetApplicationProfile) sidecars() []string {
	var services []string
	if profile.enabled("ENABLE_BETA_ALERTS") {
		services = append(services, "grafana")
	}
	if profile.enabled("ENABLE_TRACING") {
		services = append(services, "otel-collector")
	}
	return services
}

func (profile fleetApplicationProfile) enabled(key string) bool {
	return profile[key] == "true"
}
