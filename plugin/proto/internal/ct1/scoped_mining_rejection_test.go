package ct1

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"testing"

	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
)

func TestScopedMiningRejectionRequiresZeroAppliedCount(t *testing.T) {
	for _, scope := range []string{"tank", "module"} {
		for _, mining := range []bool{false, true} {
			for _, count := range []int{0, 1, -1} {
				t.Run(fmt.Sprintf("%s/mining=%t/count=%d", scope, mining, count), func(t *testing.T) {
					writes := 0
					srv := newTankGRPCFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						switch r.URL.Path {
						case "/api/v2/system/info":
							_, _ = w.Write([]byte(`{"info":{"id":"ct1","model":"CT1"}}`))
						case "/api/v2/container/map":
							_, _ = w.Write([]byte(`{"containerMap":{"tanks":[{"id":1,"modules":[{"id":1,"slots":[{"occupied":true,"hashboard":{"macAddress":"a","moduleId":"module-a"}},{},{}]}]}]}}`))
						default:
							writes++
							action, field := "stop", "boardsStopped"
							if mining {
								action, field = "start", "boardsStarted"
							}
							require.Equal(t, "/api/v2/mining/scoped/"+action, r.URL.Path)
							require.NoError(t, json.NewEncoder(w).Encode(map[string]any{field: count, "results": []any{map[string]any{"macAddress": "a", "applied": false, "message": "policy rejection"}}}))
						}
					}))
					defer srv.Close()
					u, err := url.Parse(srv.URL)
					require.NoError(t, err)
					port, err := strconv.ParseInt(u.Port(), 10, 32)
					require.NoError(t, err)
					dev, err := newTankTestDevice(t, "ct1", sdk.DeviceInfo{SerialNumber: "ct1", Host: u.Hostname(), Port: 8080, RPCPort: int32(port), URLScheme: u.Scheme})
					require.NoError(t, err)
					if scope == "tank" {
						err = dev.SetTankMining(t.Context(), sdk.TankMiningRequest{Positions: []int32{1}, Mining: &mining})
					} else {
						err = dev.SetModuleMining(t.Context(), sdk.ModuleMiningRequest{Mining: &mining, Modules: []sdk.ModuleMiningTarget{{Tank: 1, Module: 1, ReportedID: "module-a"}}})
					}
					require.Equal(t, 1, writes)
					if count == 0 {
						require.ErrorContains(t, err, "a: policy rejection")
						require.Equal(t, sdk.WriteRejected, sdk.WriteEvidence(err).GetReason())
					} else {
						require.ErrorContains(t, err, "controller returned inconsistent board count; outcome unconfirmed")
						require.Nil(t, sdk.WriteEvidence(err), "contradictory counts must not retire the invocation")
					}
				})
			}
		}
	}
}
