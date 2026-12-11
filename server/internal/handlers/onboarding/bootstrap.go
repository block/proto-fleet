package onboarding

import (
	"errors"
	"net/http"
	"net/netip"

	"connectrpc.com/connect"

	"github.com/block/proto-fleet/server/generated/grpc/onboarding/v1/onboardingv1connect"
)

// localAdminBootstrapMessage tells an operator where to create the first administrator.
const localAdminBootstrapMessage = "Create the first administrator on the active Fleet host."

// RequireLocalAdminBootstrap limits first admin creation to direct loopback calls.
// Nginx adds X-Forwarded-For when it proxies a request to fleetd.
func RequireLocalAdminBootstrap(next http.Handler) http.Handler {
	errorWriter := connect.NewErrorWriter()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == onboardingv1connect.OnboardingServiceCreateAdminLoginProcedure {
			peer, err := netip.ParseAddrPort(r.RemoteAddr)
			if err != nil || !peer.Addr().Unmap().IsLoopback() ||
				len(r.Header.Values("X-Forwarded-For")) != 0 || len(r.Header.Values("Forwarded")) != 0 {
				_ = errorWriter.Write(w, r, connect.NewError(connect.CodePermissionDenied, errors.New(localAdminBootstrapMessage)))
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
