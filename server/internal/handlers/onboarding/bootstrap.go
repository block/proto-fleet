package onboarding

import (
	"net/http"
	"net/netip"

	"github.com/block/proto-fleet/server/generated/grpc/onboarding/v1/onboardingv1connect"
)

// RequireLocalAdminBootstrap limits first admin creation to direct loopback calls.
// Nginx adds X-Forwarded-For when it proxies a request to fleetd.
func RequireLocalAdminBootstrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == onboardingv1connect.OnboardingServiceCreateAdminLoginProcedure {
			peer, err := netip.ParseAddrPort(r.RemoteAddr)
			if err != nil || !peer.Addr().Unmap().IsLoopback() ||
				len(r.Header.Values("X-Forwarded-For")) != 0 || len(r.Header.Values("Forwarded")) != 0 {
				http.NotFound(w, r)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
