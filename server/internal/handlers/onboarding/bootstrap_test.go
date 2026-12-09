package onboarding

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/block/proto-fleet/server/generated/grpc/onboarding/v1/onboardingv1connect"
)

func TestRequireLocalAdminBootstrap(t *testing.T) {
	handler := RequireLocalAdminBootstrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	for _, tc := range []struct {
		name   string
		path   string
		peer   string
		header string
		value  string
		want   int
	}{
		{"local IPv4", onboardingv1connect.OnboardingServiceCreateAdminLoginProcedure, "127.0.0.1:12345", "", "", 204},
		{"local IPv6", onboardingv1connect.OnboardingServiceCreateAdminLoginProcedure, "[::1]:12345", "", "", 204},
		{"remote", onboardingv1connect.OnboardingServiceCreateAdminLoginProcedure, "192.0.2.1:12345", "", "", 404},
		{"invalid peer", onboardingv1connect.OnboardingServiceCreateAdminLoginProcedure, "", "", "", 404},
		{"proxy", onboardingv1connect.OnboardingServiceCreateAdminLoginProcedure, "127.0.0.1:12345", "X-Forwarded-For", "192.0.2.1", 404},
		{"empty forwarding header", onboardingv1connect.OnboardingServiceCreateAdminLoginProcedure, "127.0.0.1:12345", "X-Forwarded-For", "", 404},
		{"standard forwarding header", onboardingv1connect.OnboardingServiceCreateAdminLoginProcedure, "127.0.0.1:12345", "Forwarded", "for=192.0.2.1", 404},
		{"status through proxy", onboardingv1connect.OnboardingServiceGetFleetInitStatusProcedure, "127.0.0.1:12345", "X-Forwarded-For", "192.0.2.1", 204},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tc.path, nil)
			req.RemoteAddr = tc.peer
			if tc.header != "" {
				req.Header.Set(tc.header, tc.value)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, req)
			if response.Code != tc.want {
				t.Errorf("got HTTP %d, want %d", response.Code, tc.want)
			}
		})
	}
}
