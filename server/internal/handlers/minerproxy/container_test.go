package minerproxy

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/curtailment/models"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestDirectContainerProxyPreservesViewsAndMenuActions(t *testing.T) {
	database, orgID, _, h, original := proxyFenceFixture(t)
	require.NoError(t, sqlc.New(database.DB).UpdateDeviceInfo(t.Context(), sqlc.UpdateDeviceInfoParams{DeviceIdentifier: original.deviceIdentifier, OrgID: orgID, SerialNumber: "controller-b"}))
	_, err := sqlc.New(database.DB).UpsertDiscoveredDevice(t.Context(), sqlc.UpsertDiscoveredDeviceParams{
		OrgID: orgID, DeviceIdentifier: original.deviceIdentifier, DriverName: "proto", DeviceClass: 2,
		IpAddress: original.binding.IpAddress, Port: original.binding.Port, UrlScheme: "http", IsActive: true,
		SerialNumber: original.binding.SerialNumber.String, MacAddress: original.binding.MacAddress,
	})
	require.NoError(t, err)
	transport := &countingProxyTransport{}
	h.httpClient = &http.Client{Transport: proxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/v2/system/info" {
			return controllerInfoResponse(), nil
		}
		return transport.RoundTrip(r)
	})}
	for _, action := range []struct{ method, path string }{
		{http.MethodGet, "system/info"},
		{http.MethodGet, "mining/status"},
		{http.MethodGet, "mining/target-power"},
		{http.MethodPut, "mining/target-power"},
		{http.MethodPost, "mining/start"},
		{http.MethodPost, "mining/stop"},
	} {
		t.Run(action.method+" "+action.path, func(t *testing.T) {
			source := authenticatedProxyRequest(t, database, h, original)
			source.Method = action.method
			source.SetPathValue("rest", action.path)
			source.Header.Set("Origin", "http://fleet.test")
			if action.method != http.MethodGet {
				source.Body = io.NopCloser(strings.NewReader(`{"watts":100000}`))
			}
			before := transport.calls.Load()
			response := &nodeProxyRecorder{newDeadlineProxyRecorder()}
			h.ServeHTTP(response, source)
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			if action.path == "system/info" {
				require.Contains(t, response.Body.String(), "controller-b")
			} else {
				require.JSONEq(t, `{}`, response.Body.String())
				require.Equal(t, before+1, transport.calls.Load(), "direct CT1 actions must reach the controller")
			}
		})
	}
}

// The lock that refuses operator commands also covers the embedded ProtoOS view.
// Without it, one request could start a container that an event stopped. Here, the
// event starts while Fleet reads the body of the first request.
func TestContainerProxyRefusesMiningChangesDuringCurtailment(t *testing.T) {
	database, orgID, _, h, original := proxyFenceFixture(t)
	require.NoError(t, sqlc.New(database.DB).UpdateDeviceInfo(t.Context(), sqlc.UpdateDeviceInfoParams{DeviceIdentifier: original.deviceIdentifier, OrgID: orgID, SerialNumber: "controller-b"}))
	_, err := sqlc.New(database.DB).UpsertDiscoveredDevice(t.Context(), sqlc.UpsertDiscoveredDeviceParams{
		OrgID: orgID, DeviceIdentifier: original.deviceIdentifier, DriverName: "proto", DeviceClass: 2,
		IpAddress: original.binding.IpAddress, Port: original.binding.Port, UrlScheme: "http", IsActive: true,
		SerialNumber: original.binding.SerialNumber.String, MacAddress: original.binding.MacAddress,
	})
	require.NoError(t, err)
	transport := &countingProxyTransport{}
	h.httpClient = &http.Client{Transport: proxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/v2/system/info" {
			return controllerInfoResponse(), nil
		}
		return transport.RoundTrip(r)
	})}
	var userID, eventID int64
	require.NoError(t, database.DB.QueryRowContext(t.Context(), `SELECT user_id FROM user_organization WHERE organization_id=$1 LIMIT 1`, orgID).Scan(&userID))
	actor := "proxy-test"
	startEvent := sync.OnceFunc(func() {
		event, err := sqlstores.NewSQLCurtailmentStore(database.DB).InsertEventWithTargets(t.Context(), models.InsertEventParams{
			EventUUID: uuid.New(), OrgID: orgID, State: models.EventStateActive, Mode: models.ModeFullFleet, Strategy: models.StrategyLeastEfficientFirst,
			Level: models.LevelFull, Priority: models.PriorityNormal, LoopType: models.LoopTypeOpen, ScopeType: models.ScopeTypeWholeOrg, ScopeJSON: []byte(`{}`), ModeParamsJSON: []byte(`{}`),
			DecisionSnapshotJSON: []byte(`{}`), RestoreBatchSize: 10, EffectiveBatchSize: 10, SourceActorType: models.SourceActorUser, SourceActorID: &actor, Reason: actor, CreatedByUserID: userID,
		}, []models.InsertTargetParams{{DeviceIdentifier: original.deviceIdentifier, TargetType: "miner", State: models.TargetStateConfirmed, DesiredState: models.DesiredStateCurtailed}})
		require.NoError(t, err)
		eventID = event.ID
	})
	send := func(method, path string) *nodeProxyRecorder {
		request := authenticatedProxyRequest(t, database, h, original)
		request.Method = method
		request.SetPathValue("rest", path)
		request.Header.Set("Origin", "http://fleet.test")
		if method != http.MethodGet {
			late := proxyReaderFunc(func([]byte) (int, error) { startEvent(); return 0, io.EOF })
			request.Body = io.NopCloser(io.MultiReader(late, strings.NewReader(`{"watts":100000}`)))
		}
		response := &nodeProxyRecorder{newDeadlineProxyRecorder()}
		h.ServeHTTP(response, request)
		return response
	}

	refused := 0
	for _, endpoint := range v2AllowlistedEndpoints {
		if endpoint.capability != capMining && endpoint.capability != capRunIn {
			continue
		}
		refused++
		response := send(endpoint.method, strings.ReplaceAll(endpoint.rest, "*", "T1-M01"))
		require.Equal(t, http.StatusPreconditionFailed, response.Code, "%s: %s", endpoint.rest, response.Body)
		require.Contains(t, response.Body.String(), "active curtailment")
	}
	require.Equal(t, 6, refused, "start, stop, scoped start and stop, isolation and run-in")
	require.Zero(t, transport.calls.Load())
	require.Equal(t, http.StatusOK, send(http.MethodGet, "mining/status").Code)
	require.Equal(t, http.StatusOK, send(http.MethodPut, "mining/target-power").Code)

	// Fleet can give up on a stop that worked. The restore still follows.
	for _, target := range []struct {
		state string
		sent  bool
		want  int
	}{
		{"restore_failed", true, http.StatusPreconditionFailed},
		{"restore_failed", false, http.StatusOK},
		{"resolved", true, http.StatusOK},
	} {
		_, err = database.DB.ExecContext(t.Context(), `UPDATE curtailment_target SET state=$2,curtail_dispatched_at=CASE WHEN $3::boolean THEN now() END WHERE curtailment_event_id=$1`, eventID, target.state, target.sent)
		require.NoError(t, err)
		require.Equal(t, target.want, send(http.MethodPost, "mining/start").Code, "%+v", target)
	}
}

// Routes that the embedded ProtoOS view sends through the proxy reach the controller.
func TestDirectContainerProxyForwardsEmbeddedRoutes(t *testing.T) {
	database, orgID, _, h, original := proxyFenceFixture(t)
	require.NoError(t, sqlc.New(database.DB).UpdateDeviceInfo(t.Context(), sqlc.UpdateDeviceInfoParams{DeviceIdentifier: original.deviceIdentifier, OrgID: orgID, SerialNumber: "controller-b"}))
	_, err := sqlc.New(database.DB).UpsertDiscoveredDevice(t.Context(), sqlc.UpsertDiscoveredDeviceParams{
		OrgID: orgID, DeviceIdentifier: original.deviceIdentifier, DriverName: "proto", DeviceClass: 2,
		IpAddress: original.binding.IpAddress, Port: original.binding.Port, UrlScheme: "http", IsActive: true,
		SerialNumber: original.binding.SerialNumber.String, MacAddress: original.binding.MacAddress,
	})
	require.NoError(t, err)
	for _, action := range []struct{ method, path, body string }{
		{http.MethodPost, "power/container/alarm/mute", `{}`},
		{http.MethodPost, "power/container/alarm/reset", `{}`},
		{http.MethodPost, "power/feeds/pdu-1-outlet-3/state", `{"disabled":true}`},
		{http.MethodPost, "power/container/main-circuit-breaker", `{"closed":false}`},
		{http.MethodGet, "power/feeds", ""},
		{http.MethodGet, "power/recovery/active", ""},
		{http.MethodGet, "mining/modules/voltage", ""},
		{http.MethodPut, "mining/modules/T1-M01/voltage/fixed", `{"millivolts":"14000"}`},
		{http.MethodDelete, "mining/modules/T1-M01/voltage/fixed", ""},
		{http.MethodGet, "system/ha", ""},
	} {
		t.Run(action.method+" "+action.path, func(t *testing.T) {
			var forwarded string
			h.httpClient = &http.Client{Transport: proxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/api/v2/system/info" {
					return controllerInfoResponse(), nil
				}
				forwarded = r.Method + " " + r.URL.Path
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{}`)),
				}, nil
			})}
			source := authenticatedProxyRequest(t, database, h, original)
			source.Method = action.method
			source.SetPathValue("rest", action.path)
			source.Header.Set("Origin", "http://fleet.test")
			source.Body = io.NopCloser(strings.NewReader(action.body))
			response := &nodeProxyRecorder{newDeadlineProxyRecorder()}
			h.ServeHTTP(response, source)
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			require.Equal(t, action.method+" /api/v2/"+action.path, forwarded)
		})
	}
}

func TestDirectContainerProxyForwardsPlantHistory(t *testing.T) {
	database, _, deviceID, h, target := proxyFenceFixture(t)
	for _, endpoint := range []struct {
		name, path, query, body, contentType string
		status                               int
	}{
		{
			name: "alarms", path: "alarms", status: http.StatusOK, contentType: "application/json",
			query: "limit=50&pageToken=eyJzdGFydGVkX2F0IjoiMjAyNi0xMS0yNVQxODowMDowMFoiLCJldmVudF9pZCI6MTF9",
			body:  `{"episodes":[{"openingEventId":"10","alarmId":"pump_overload","active":true}],"nextPageToken":"older"}`,
		},
		{
			name: "events", path: "events", status: http.StatusOK, contentType: "application/json",
			query: "limit=51&category=fault&range.start=0001-01-01T00%3A00%3A00Z&range.end=2026-11-25T18%3A00%3A00.123456789Z",
			body:  `{"events":[{"id":"2","category":"fault","name":"fault_code","numberValue":0}]}`,
		},
		{
			name: "missing history route", path: "alarms", status: http.StatusNotFound,
			contentType: "text/plain; charset=utf-8", body: "404 page not found\n",
		},
	} {
		t.Run(endpoint.name, func(t *testing.T) {
			rest := "telemetry/container/" + endpoint.path
			h.httpClient = &http.Client{Transport: proxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				require.Equal(t, http.MethodGet, r.Method)
				require.Equal(t, "/api/v2/"+rest, r.URL.Path)
				require.Equal(t, endpoint.query, r.URL.RawQuery)
				require.Empty(t, r.Header.Get("Cookie"))
				require.Empty(t, r.Header.Get("Authorization"))
				return &http.Response{
					StatusCode: endpoint.status,
					Header:     http.Header{"Content-Type": {endpoint.contentType}},
					Body:       io.NopCloser(strings.NewReader(endpoint.body)),
				}, nil
			})}
			source := authenticatedProxyRequest(t, database, h, target)
			source.SetPathValue("rest", rest)
			source.URL.RawQuery = endpoint.query
			source.Header.Set("Authorization", "Bearer fleet-token")
			response := newDeadlineProxyRecorder()
			h.ServeHTTP(response, source)
			require.Equal(t, endpoint.status, response.Code, response.Body.String())
			require.Equal(t, endpoint.contentType, response.Header().Get("Content-Type"))
			require.Equal(t, endpoint.body, response.Body.String())
			assertNoProxyAttempt(t, database, deviceID)
		})
	}
}

func TestContainerProxyUsesPairedControllerEndpoint(t *testing.T) {
	database, orgID, _, h, original := proxyFenceFixture(t)
	h.httpsClient.Transport = proxyRoundTripFunc(func(*http.Request) (*http.Response, error) { return controllerInfoResponse(), nil })
	require.NoError(t, sqlc.New(database.DB).UpdateDeviceInfo(t.Context(), sqlc.UpdateDeviceInfoParams{
		DeviceIdentifier: original.deviceIdentifier, OrgID: orgID, SerialNumber: "controller-b",
	}))
	var previous *proxyTarget
	for _, address := range []string{"10.0.0.21", "10.0.0.22"} {
		t.Run(address, func(t *testing.T) {
			endpoints, err := json.Marshal(map[string]any{
				"controller-b": map[string]any{"ID": "controller-b", "DeviceKey": "ha-pair", "Host": address, "Port": 8443, "URLScheme": "https"},
				"peer":         map[string]any{"ID": "peer", "DeviceKey": "ha-pair", "Host": "10.0.0.20", "Port": 80, "URLScheme": "http"},
			})
			require.NoError(t, err)
			_, err = sqlc.New(database.DB).UpsertDiscoveredDevice(t.Context(), sqlc.UpsertDiscoveredDeviceParams{
				OrgID: orgID, DeviceIdentifier: original.deviceIdentifier, DriverName: "proto", DeviceClass: 2,
				IpAddress: "10.0.0.20", Port: "80", UrlScheme: "http", IsActive: true,
				SerialNumber: "controller-b", MacAddress: original.binding.MacAddress,
				Endpoints: endpoints, EndpointKey: "ha-pair", TrustedIdentity: true, DirectDiscovery: true,
			})
			require.NoError(t, err)
			if previous != nil {
				require.ErrorContains(t, h.dispatchTarget(t.Context(), *previous, false, func(context.Context) error {
					t.Fatal("stale endpoint reached dispatch")
					return nil
				}), "connection changed")
			}
			target, err := h.resolveTarget(t.Context(), original.deviceIdentifier, orgID)
			require.NoError(t, err)
			require.Equal(t, fmt.Sprintf("https://%s:8443", address), target.baseURL)
			require.Equal(t, "10.0.0.20", target.binding.IpAddress, "retain the database binding for dispatch checks")
			require.NoError(t, h.dispatchTarget(t.Context(), target, false, func(context.Context) error { return nil }))
			var forwarded []string
			h.httpClient.Transport = proxyRoundTripFunc(func(*http.Request) (*http.Response, error) {
				t.Fatal("request reached the discovery address")
				return nil, nil
			})
			h.httpsClient.Transport = proxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				require.Equal(t, "https", r.URL.Scheme)
				require.Equal(t, address, r.URL.Hostname())
				require.Equal(t, "8443", r.URL.Port())
				forwarded = append(forwarded, r.Method+" "+r.URL.Path)
				return controllerInfoResponse(), nil
			})
			for _, action := range []struct{ method, path string }{{http.MethodGet, "system/info"}, {http.MethodPost, "mining/stop"}} {
				request := authenticatedProxyRequest(t, database, h, original)
				request.Method = action.method
				request.SetPathValue("rest", action.path)
				request.Header.Set("Origin", "http://fleet.test")
				response := &nodeProxyRecorder{newDeadlineProxyRecorder()}
				h.ServeHTTP(response, request)
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			}
			require.Equal(t, []string{"GET /api/v2/system/info", "GET /api/v2/system/info", "POST /api/v2/mining/stop"}, forwarded)
			previous = &target
		})
	}
}

func TestDirectContainerProxyRefusesChangedIdentity(t *testing.T) {
	database, orgID, deviceID, h, original := proxyFenceFixture(t)
	q := sqlc.New(database.DB)
	require.NoError(t, q.UpdateDeviceInfo(t.Context(), sqlc.UpdateDeviceInfoParams{DeviceIdentifier: original.deviceIdentifier, OrgID: orgID, SerialNumber: "paired-controller"}))
	_, err := q.UpsertDiscoveredDevice(t.Context(), sqlc.UpsertDiscoveredDeviceParams{
		OrgID: orgID, DeviceIdentifier: original.deviceIdentifier, DriverName: "proto", DeviceClass: 2,
		IpAddress: original.binding.IpAddress, Port: original.binding.Port, UrlScheme: "http", IsActive: true,
	})
	require.NoError(t, err)
	var writes int
	h.httpClient.Transport = proxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet {
			writes++
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"info":{"id":"other-controller","product":"CT1"}}`))}, nil
	})
	source := authenticatedProxyRequest(t, database, h, original)
	source.Method = http.MethodPost
	source.SetPathValue("rest", "mining/stop")
	source.Header.Set("Origin", "http://fleet.test")
	response := &nodeProxyRecorder{newDeadlineProxyRecorder()}
	h.ServeHTTP(response, source)
	require.Equal(t, http.StatusBadGateway, response.Code, response.Body.String())
	require.Equal(t, "identity-refused", response.Header().Get("X-Fleet-Proxy-Error"))
	require.Zero(t, writes)
	assertNoProxyAttempt(t, database, deviceID)
}

func controllerInfoResponse() *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"info":{"id":"controller-b","product":"CT1"}}`))}
}

func TestDirectContainerIdentityDiagnostics(t *testing.T) {
	for _, failure := range []string{"dial failure", "unavailable", "mismatch", "missing endpoint"} {
		t.Run(failure, func(t *testing.T) {
			database, orgID, deviceID, h, original := proxyFenceFixture(t)
			q := sqlc.New(database.DB)
			require.NoError(t, q.UpdateDeviceInfo(t.Context(), sqlc.UpdateDeviceInfoParams{DeviceIdentifier: original.deviceIdentifier, OrgID: orgID, SerialNumber: "controller-b"}))
			endpoints := []byte(`{}`)
			if failure == "missing endpoint" {
				endpoints = []byte(`{"controller-a":{"ID":"controller-a","DeviceKey":"pair","Host":"10.0.0.21","Port":80,"URLScheme":"http"}}`)
			}
			_, err := q.UpsertDiscoveredDevice(t.Context(), sqlc.UpsertDiscoveredDeviceParams{OrgID: orgID, DeviceIdentifier: original.deviceIdentifier, DriverName: "proto", DeviceClass: 2, IpAddress: original.binding.IpAddress, Port: original.binding.Port, UrlScheme: "http", IsActive: true, Endpoints: endpoints})
			require.NoError(t, err)
			var sends int
			h.httpClient.Transport = proxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				sends++
				require.Equal(t, http.MethodGet, r.Method)
				require.Equal(t, "/api/v2/system/info", r.URL.Path)
				if failure == "dial failure" {
					return nil, fmt.Errorf("connection refused")
				}
				response := controllerInfoResponse()
				if failure == "unavailable" {
					response.StatusCode = http.StatusServiceUnavailable
				}
				if failure == "mismatch" {
					response.Body = io.NopCloser(strings.NewReader(`{"info":{"id":"controller-a","product":"CT1"}}`))
				}
				return response, nil
			})
			request := authenticatedProxyRequest(t, database, h, original)
			request.Method = http.MethodPost
			request.SetPathValue("rest", "mining/stop")
			request.Header.Set("Origin", "http://fleet.test")
			response := &nodeProxyRecorder{newDeadlineProxyRecorder()}
			h.ServeHTTP(response, request)
			wantStatus, wantHeader := http.StatusBadGateway, ""
			if failure == "mismatch" {
				wantHeader = "identity-refused"
			}
			if failure == "missing endpoint" {
				wantStatus = http.StatusPreconditionFailed
				wantHeader = "pairing-required"
				require.Zero(t, sends)
			} else {
				require.Equal(t, 1, sends)
			}
			require.Equal(t, wantStatus, response.Code, response.Body.String())
			require.Equal(t, wantHeader, response.Header().Get("X-Fleet-Proxy-Error"))
			assertNoProxyAttempt(t, database, deviceID)
		})
	}
}

func TestDirectContainerSystemInfoReusesVerifiedResponse(t *testing.T) {
	database, orgID, _, h, original := proxyFenceFixture(t)
	q := sqlc.New(database.DB)
	require.NoError(t, q.UpdateDeviceInfo(t.Context(), sqlc.UpdateDeviceInfoParams{OrgID: orgID, DeviceIdentifier: original.deviceIdentifier, SerialNumber: "controller-b"}))
	_, err := q.UpsertDiscoveredDevice(t.Context(), sqlc.UpsertDiscoveredDeviceParams{OrgID: orgID, DeviceIdentifier: original.deviceIdentifier, DriverName: "proto", DeviceClass: 2, IpAddress: original.binding.IpAddress, Port: original.binding.Port, UrlScheme: "http", IsActive: true})
	require.NoError(t, err)
	calls := 0
	h.httpClient.Transport = proxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		require.Equal(t, "/api/v2/system/info", r.URL.Path)
		response := controllerInfoResponse()
		response.Header.Set("Content-Type", "application/json")
		return response, nil
	})
	request := authenticatedProxyRequest(t, database, h, original)
	request.SetPathValue("rest", "system/info")
	response := &nodeProxyRecorder{newDeadlineProxyRecorder()}
	h.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Equal(t, 1, calls)
	require.JSONEq(t, `{"info":{"id":"controller-b","product":"CT1"}}`, response.Body.String())
	require.Equal(t, "application/json", response.Header().Get("Content-Type"))
}
