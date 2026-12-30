package stratum

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPoolHandshake(t *testing.T) {
	const subscription = `{"id":1,"result":[[["mining.notify","session"]],"abcd",4],"error":null}`
	for _, tc := range []struct {
		name, subscribe, authorize string
		connected, wantErr         bool
	}{
		{"notifications before authorization", subscription, `{"id":2,"result":true}`, true, false},
		{"rejection after unrelated success", subscription, `{"id":2,"result":false}`, false, false},
		{"authorization error", subscription, `{"id":2,"result":false,"error":[24,"private-data",null]}`, false, true},
		{"invalid authorization result", subscription, `{"id":2,"result":"true"}`, false, true},
		{"subscription error", `{"id":1,"error":[20,"private-data",null]}`, "", false, true},
		{"invalid subscription", `{"id":1,"result":true}`, "", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			defer listener.Close()
			done := make(chan struct{})
			go func() {
				defer close(done)
				conn, err := listener.Accept()
				if !assert.NoError(t, err) {
					return
				}
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
				decoder := json.NewDecoder(conn)
				var req rpcRequest
				if !assert.NoError(t, decoder.Decode(&req)) || !assert.Equal(t, "mining.subscribe", req.Method) {
					return
				}
				assert.Equal(t, 1, req.ID)
				assert.Equal(t, []any{}, req.Params)
				_, _ = fmt.Fprintln(conn, `{"id":null,"method":"mining.set_difficulty","params":[1]}`)
				_, _ = fmt.Fprintln(conn, tc.subscribe)
				if tc.authorize == "" {
					assert.Error(t, decoder.Decode(&req), "Do not send credentials after a failed subscription")
					return
				}
				if !assert.NoError(t, decoder.Decode(&req)) {
					return
				}
				assert.Equal(t, rpcRequest{ID: 2, Method: "mining.authorize", Params: []any{"worker", ""}}, req)
				_, _ = fmt.Fprintln(conn, `{"id":null,"method":"mining.notify","params":[]}`)
				_, _ = fmt.Fprintln(conn, `{"id":99,"result":true}`)
				_, _ = fmt.Fprintln(conn, tc.authorize)
			}()
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			connected, err := Authenticate(ctx, "stratum+tcp://"+listener.Addr().String(), "worker", NewSecret(""))
			<-done
			require.Equal(t, tc.connected, connected)
			if tc.wantErr {
				require.Error(t, err)
				require.NotContains(t, err.Error(), "private-data")
			} else {
				require.NoError(t, err)
			}
		})
	}
}
