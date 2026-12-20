package minerproxy

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	pb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

func nodeWebRequest(method, path string) *pb.MinerWebRequest {
	return &pb.MinerWebRequest{
		Target: &pb.MinerConnectionDescriptor{DeviceClass: 1, DeviceIdentifier: "rig", DriverName: "proto", IpAddress: "10.0.0.10", Port: "80", UrlScheme: "http", SerialNumber: "rig-serial", CredentialPassword: []byte("sealed-password")},
		Method: method, Path: path, Timeout: durationpb.New(25 * time.Second),
	}
}

func nodeWebTestClient(t *testing.T, handler http.HandlerFunc) *NodeClient {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return NewNodeClient(func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	})
}

func TestNodeClientExecutionBudgetStartsOnArrival(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		request := nodeWebRequest(http.MethodGet, "/api/v1/system")
		// Delivery takes longer than the execution budget. It must not consume it.
		time.Sleep(40 * time.Second)
		budgets := make(chan time.Duration, 1)
		client := NewNodeClient(nil)
		client.transport.httpClient.Transport = proxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			deadline, _ := r.Context().Deadline()
			budgets <- time.Until(deadline)
			<-r.Context().Done()
			return nil, r.Context().Err()
		})
		response, err := client.Forward(t.Context(), request, func(context.Context) (string, error) { return "password", nil })
		if response != nil {
			_ = response.Body.Close()
		}
		require.Error(t, err, "the unresponsive miner must still time out")
		require.Len(t, budgets, 1, "a delayed request must reach the miner")
		require.Equal(t, 25*time.Second, <-budgets)
	})
}

func TestNodeClientPreservesControlsAndKeepsCredentialsLocal(t *testing.T) {
	var loginCount atomic.Int32
	var seenBody string
	client := nodeWebTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		require.Empty(t, r.Header.Get("Cookie"))
		require.NotEqual(t, "Bearer fleet-token", r.Header.Get("Authorization"))
		switch r.URL.Path {
		case "/api/v1/pairing/info":
			require.Empty(t, r.Header.Get("Authorization"))
			_, _ = io.WriteString(w, `{"cb_sn":"rig-serial","mac":"aa:bb:cc:dd:ee:ff"}`)
		case minerLoginPath:
			loginCount.Add(1)
			var login loginRequest
			require.NoError(t, json.NewDecoder(r.Body).Decode(&login))
			require.Equal(t, "miner-password", login.Password)
			_, _ = io.WriteString(w, `{"access_token":"miner-token"}`)
		default:
			require.Equal(t, "Bearer miner-token", r.Header.Get("Authorization"))
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			seenBody = string(body)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"error":"test device rejection"}`)
		}
	})
	request := nodeWebRequest(http.MethodPut, "/api/v1/mining/target")
	request.Body = []byte(`{"power_target_watts":3000,"balance_bays":true}`)
	request.Headers = []*pb.MinerWebHeader{{Name: "Cookie", Value: "session=fleet"}, {Name: "Authorization", Value: "Bearer fleet-token"}, {Name: "Content-Type", Value: "application/json"}}
	password := func(context.Context) (string, error) { return "miner-password", nil }
	for range 2 {
		response, err := client.Forward(t.Context(), request, password)
		require.NoError(t, err)
		require.Equal(t, http.StatusConflict, response.StatusCode)
		got, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		require.NoError(t, response.Body.Close())
		require.JSONEq(t, `{"error":"test device rejection"}`, string(got))
		require.JSONEq(t, string(request.Body), seenBody)
	}
	require.EqualValues(t, 1, loginCount.Load(), "cache auth across polling")
	request.Target.CredentialPassword = []byte("rotated-sealed-password")
	response, err := client.Forward(t.Context(), request, password)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	require.EqualValues(t, 2, loginCount.Load(), "credential changes invalidate auth")
}

func TestNodeClientRejectsUnsafeRequestsBeforeAnyIO(t *testing.T) {
	client := nodeWebTestClient(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected miner I/O") })
	mutations := []func(*pb.MinerWebRequest){
		func(r *pb.MinerWebRequest) { r.Target.IpAddress = "127.0.0.1" },
		func(r *pb.MinerWebRequest) { r.Target.DriverName = "antminer" },
		func(r *pb.MinerWebRequest) { r.Path = "http://10.0.0.1/api/v1/system" },
		func(r *pb.MinerWebRequest) { r.Path = "/api/v1/../system" },
		func(r *pb.MinerWebRequest) { r.Path = "/api/v1/auth/password" },
		func(r *pb.MinerWebRequest) { r.Path = "/api/v1/pools/1"; r.Method = http.MethodPut },
		func(r *pb.MinerWebRequest) { r.Timeout = durationpb.New(-time.Second) },
		func(r *pb.MinerWebRequest) { r.Timeout = nil },
		func(r *pb.MinerWebRequest) { r.Timeout = durationpb.New(0) },
		func(r *pb.MinerWebRequest) { r.Timeout = durationpb.New(time.Minute) },
	}
	for _, mutate := range mutations {
		request := nodeWebRequest(http.MethodGet, "/api/v1/system")
		mutate(request)
		response, err := client.Forward(t.Context(), request, func(context.Context) (string, error) { t.Error("unexpected secret access"); return "", nil })
		if response != nil {
			require.NoError(t, response.Body.Close())
		}
		require.Error(t, err)
	}
}

func TestNodeClientChecksIdentityBeforeCredentials(t *testing.T) {
	client := nodeWebTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/v1/pairing/info", r.URL.Path)
		_, _ = io.WriteString(w, `{"cb_sn":"different-rig"}`)
	})
	request := nodeWebRequest(http.MethodPost, "/api/v1/mining/start")
	response, err := client.Forward(t.Context(), request, func(context.Context) (string, error) { t.Error("unexpected secret access"); return "", nil })
	if response != nil {
		require.NoError(t, response.Body.Close())
	}
	require.ErrorContains(t, err, "identity")
	require.True(t, IsIdentityRefused(err), "the node acks the refusal as not sent")
}

func TestNodeClientIncludesReadPostAndRejectsEncodedPaths(t *testing.T) {
	request := nodeWebRequest(http.MethodPost, "/api/v1/timeseries")
	require.NoError(t, ValidateNodeWebRequest(request))
	for _, path := range []string{"/api/v1/%2e%2e/system", "/api/v1/system?other=1", "/api/v1/system#fragment", "/api/v1/system%2flogs"} {
		invalid := proto.CloneOf(request)
		invalid.Path = path
		require.Error(t, ValidateNodeWebRequest(invalid), path)
	}
	request.Query = strings.Repeat("x", 8193)
	require.Error(t, ValidateNodeWebRequest(request))
}

func nodeContainerRequest(method, path string) *pb.MinerWebRequest {
	return &pb.MinerWebRequest{
		Target: &pb.MinerConnectionDescriptor{DeviceClass: 2, DeviceIdentifier: "ct1", DriverName: "proto", IpAddress: "10.0.0.20", Port: "80", UrlScheme: "http", SerialNumber: "ct1-controller"},
		Method: method, Path: path, Timeout: durationpb.New(25 * time.Second),
	}
}

func TestNodeClientRelaysContainerRoutesAfterTheControllerIdentity(t *testing.T) {
	var forwarded []string
	client := nodeWebTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		require.Empty(t, r.Header.Get("Authorization"), "MDK v2 routes need no miner login")
		forwarded = append(forwarded, r.Method+" "+r.URL.Path)
		if r.URL.Path == "/api/v2/system/info" {
			_, _ = io.WriteString(w, `{"info":{"id":"ct1-controller","product":"CT1","model":"CT1-Immersion"}}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{}`)
	})
	request := nodeContainerRequest(http.MethodPost, "/api/v2/power/container/alarm/mute")
	request.Body = []byte(`{}`)
	response, err := client.Forward(t.Context(), request, nil)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	require.Equal(t, http.StatusOK, response.StatusCode)
	require.Equal(t, []string{
		"GET /api/v2/system/info", // before the credentials would open
		"GET /api/v2/system/info", // again before the physical send
		"POST /api/v2/power/container/alarm/mute",
	}, forwarded)
}

func TestNodeClientRefusesAContainerWithAnotherIdentity(t *testing.T) {
	for name, info := range map[string]string{
		"another controller": `{"info":{"id":"peer-controller","product":"CT1"}}`,
		"not a CT1":          `{"info":{"id":"ct1-controller","product":"ProtoOS","model":"Rig"}}`,
		"no identity":        `{}`,
	} {
		t.Run(name, func(t *testing.T) {
			client := nodeWebTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "/api/v2/system/info", r.URL.Path, "no route before the identity matches")
				_, _ = io.WriteString(w, info)
			})
			response, err := client.Forward(t.Context(), nodeContainerRequest(http.MethodPost, "/api/v2/mining/stop"), nil)
			if response != nil {
				require.NoError(t, response.Body.Close())
			}
			require.ErrorContains(t, err, "identity")
			require.True(t, IsIdentityRefused(err), "the node acks the refusal as not sent")
		})
	}
}

func TestNodeClientRejectsUnsupportedContainerRequests(t *testing.T) {
	require.NoError(t, ValidateNodeWebRequest(nodeContainerRequest(http.MethodGet, "/api/v2/telemetry/container")))
	for name, mutate := range map[string]func(*pb.MinerWebRequest){
		"v1 route":         func(r *pb.MinerWebRequest) { r.Path = "/api/v1/system" },
		"miner login":      func(r *pb.MinerWebRequest) { r.Method, r.Path = http.MethodPost, minerLoginPath },
		"pool write":       func(r *pb.MinerWebRequest) { r.Method, r.Path = http.MethodPut, "/api/v2/pools/1" },
		"credentials":      func(r *pb.MinerWebRequest) { r.Target.CredentialPassword = []byte("sealed-token") },
		"unknown route":    func(r *pb.MinerWebRequest) { r.Method, r.Path = http.MethodPost, "/api/v2/system/reboot" },
		"no stable serial": func(r *pb.MinerWebRequest) { r.Target.SerialNumber = "" },
	} {
		request := nodeContainerRequest(http.MethodGet, "/api/v2/telemetry/container")
		mutate(request)
		require.Error(t, ValidateNodeWebRequest(request), name)
	}
}

func TestNodeContainerConnectionFailureIsUnsentWithoutIdentityRefusal(t *testing.T) {
	for _, attempt := range []int{1, 2} {
		for _, failure := range []string{"dial failure", "unavailable"} {
			t.Run(fmt.Sprintf("%s/check-%d", failure, attempt), func(t *testing.T) {
				client := NewNodeClient(nil)
				calls := 0
				client.transport.httpClient.Transport = proxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
					calls++
					require.Equal(t, http.MethodGet, r.Method)
					require.Equal(t, "/api/v2/system/info", r.URL.Path)
					if calls == attempt {
						if failure == "dial failure" {
							return nil, fmt.Errorf("connection refused")
						}
						return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("restarting"))}, nil
					}
					return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"info":{"id":"ct1-controller","product":"CT1"}}`))}, nil
				})
				response, err := client.Forward(t.Context(), nodeContainerRequest(http.MethodPost, "/api/v2/mining/stop"), nil)
				if response != nil {
					require.NoError(t, response.Body.Close())
				}
				require.Error(t, err)
				require.False(t, IsIdentityRefused(err))
				require.True(t, devicewrite.IsNotDispatched(err))
				require.Equal(t, attempt, calls)
			})
		}
	}
}
