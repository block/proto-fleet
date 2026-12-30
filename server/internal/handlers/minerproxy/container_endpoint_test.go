package minerproxy

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

const savedControllerEndpoints = `{
 "a":{"ID":"a","DeviceKey":"pair","Host":"10.0.0.21","Port":8080,"URLScheme":"http"},
 "b":{"ID":"b","DeviceKey":"pair","Host":"10.0.0.22","Port":8443,"URLScheme":"https"}
}`

func TestContainerProxyEndpointSelection(t *testing.T) {
	for _, tc := range []struct{ name, serial, endpoints, want, wantError string }{
		{name: "controller A", serial: "a", endpoints: savedControllerEndpoints, want: "http://10.0.0.21:8080"},
		{name: "controller B", serial: "b", endpoints: savedControllerEndpoints, want: "https://10.0.0.22:8443"},
		{name: "no matching controller", serial: "c", endpoints: savedControllerEndpoints, wantError: "no saved endpoint"},
		{name: "no serial", endpoints: savedControllerEndpoints, wantError: "no saved endpoint"},
		{name: "invalid endpoints", serial: "a", endpoints: `{"a":{}}`, wantError: "endpoints are invalid"},
		{name: "single controller without endpoints", serial: "a", endpoints: `{}`, want: "http://10.0.0.20:80"},
		{name: "loopback endpoint", serial: "a", endpoints: `{"a":{"ID":"a","DeviceKey":"pair","Host":"127.0.0.1","Port":80,"URLScheme":"http"}}`, wantError: "not a routable miner address"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := sqlc.GetProtoMinerProxyTargetRow{DeviceClass: 2, IpAddress: "10.0.0.20", Port: "80", UrlScheme: "http", SerialNumber: sql.NullString{String: tc.serial, Valid: true}, Endpoints: tc.endpoints}
			base, err := proxyBaseURL(row)
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, base)
		})
	}
}

// The fixture keeps controller identity stable when the HA role changes.
func TestContainerRelayAcrossHARoleChanges(t *testing.T) {
	for _, paired := range []string{"a", "b"} {
		t.Run(paired, func(t *testing.T) {
			row := sqlc.GetProtoMinerProxyTargetRow{DeviceClass: 2, DriverName: "proto", DeviceIdentifier: "container", IpAddress: "10.0.0.20", Port: "80", UrlScheme: "http", SerialNumber: sql.NullString{String: paired, Valid: true}, Endpoints: savedControllerEndpoints, FleetNodeID: sql.NullInt64{Int64: 7, Valid: true}}
			base, err := proxyBaseURL(row)
			require.NoError(t, err)
			target := proxyTarget{binding: row, baseURL: base}
			var mutation bool
			target.dispatch = func(ctx context.Context, mutates bool, call func(context.Context) error) error {
				mutation = mutates
				return call(ctx)
			}
			node := NewNodeClient(nil)
			primary := "a"
			transport := proxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				id := "a"
				if r.URL.Hostname() == "10.0.0.22" {
					id = "b"
				}
				require.Equal(t, paired, id)
				require.Equal(t, base, r.URL.Scheme+"://"+r.URL.Host)
				status, body := http.StatusOK, `{}`
				switch r.URL.Path {
				case "/api/v2/system/info":
					body = fmt.Sprintf(`{"info":{"id":%q,"product":"CT1"}}`, id)
				case "/api/v2/system/ha":
					body = fmt.Sprintf(`{"primary":%t}`, id == primary)
				case "/api/v2/mining/stop":
					if id != primary {
						status, body = http.StatusConflict, `{"error":"controller is not primary"}`
					}
				default:
					t.Errorf("unexpected route %s", r.URL.Path)
				}
				return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			node.transport.httpClient.Transport = transport
			node.transport.httpsClient.Transport = transport
			h := &Handler{nodeSender: containerRelaySender{node}}
			for _, primary = range []string{"a", "b", "a"} {
				for _, path := range []string{"/api/v2/system/info", "/api/v2/system/ha", "/api/v2/mining/stop"} {
					method := http.MethodGet
					if strings.HasSuffix(path, "/stop") {
						method = http.MethodPost
					}
					source, err := http.NewRequestWithContext(t.Context(), method, "http://fleet.test/", nil)
					require.NoError(t, err)
					response, err := h.forwardViaNode(t.Context(), source, target, path, nil)
					require.NoError(t, err)
					body, err := io.ReadAll(response.Body)
					require.NoError(t, err)
					require.NoError(t, response.Body.Close())
					require.Equal(t, method == http.MethodPost, mutation)
					if method == http.MethodPost && paired != primary {
						require.Equal(t, http.StatusConflict, response.StatusCode)
						require.Contains(t, string(body), "not primary")
					} else {
						require.Equal(t, http.StatusOK, response.StatusCode)
					}
				}
			}
		})
	}
}

type containerRelaySender struct{ client *NodeClient }

func (containerRelaySender) SupportsWebViewForDispatch(_ int64, _ commonpb.DeviceClass) bool {
	return true
}
func (s containerRelaySender) SendMinerWeb(ctx context.Context, _ int64, command *pb.ControlCommand) (*http.Response, error) {
	envelope := &pb.AgentCommand{}
	if err := proto.Unmarshal(command.Payload, envelope); err != nil {
		return nil, fmt.Errorf("decode relay command: %w", err)
	}
	return s.client.Forward(ctx, envelope.GetMinerWeb(), nil)
}
