package poolconfigurations

import (
	"net/url"
	"strings"

	"github.com/block/proto-fleet/server/internal/domain/sv2"
)

// PublicPoolURL removes credentials and opaque URL components from device data.
// Configuration comparisons must use the original value before this projection.
func PublicPoolURL(raw string) string {
	endpoint := raw
	shorthand := !strings.Contains(raw, "://")
	if shorthand {
		endpoint = "stratum+tcp://" + raw
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.Opaque != "" {
		return ""
	}
	if u.User == nil && (u.Path == "" || u.Path == "/") && u.RawQuery == "" && !u.ForceQuery && !strings.Contains(raw, "#") {
		return raw
	}
	if sv2.IsSV2URL(endpoint) {
		public := u.Scheme + "://" + u.Host + u.EscapedPath()
		if sv2.ValidatePoolURL(public) == nil {
			return public
		}
	}
	if shorthand {
		return u.Host
	}
	return u.Scheme + "://" + u.Host
}

func PublicPoolReadings(pools []PoolReading) []PoolReading {
	result := make([]PoolReading, len(pools))
	for i, pool := range pools {
		pool.URL = PublicPoolURL(pool.URL)
		result[i] = pool
	}
	return result
}
