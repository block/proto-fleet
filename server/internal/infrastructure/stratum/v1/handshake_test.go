package stratum

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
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
		connected                  bool
		wantErr                    error
	}{
		{"notifications before authorization", subscription, `{"id":2,"result":true}`, true, nil},
		{"extra subscription field", `{"id":1,"result":[[],"abcd",4,"extra"]}`, `{"id":2,"result":true}`, true, nil},
		{"rejection after unrelated success", subscription, `{"id":2,"result":false}`, false, nil},
		{"authorization error", subscription, `{"id":2,"result":false,"error":[24,"private-data",null]}`, false, ErrAuthorization},
		{"invalid authorization result", subscription, `{"id":2,"result":"true"}`, false, ErrProtocol},
		{"subscription error", `{"id":1,"error":[20,"private-data",null]}`, "", false, ErrProtocol},
		{"invalid subscription", `{"id":1,"result":true}`, "", false, ErrProtocol},
		{"missing size", `{"id":1,"result":[[],"abcd"]}`, "", false, ErrProtocol},
		{"null subscription fields", `{"id":1,"result":[null,null,null]}`, "", false, ErrProtocol},
		{"invalid subscriptions", `{"id":1,"result":[42,"abcd",4]}`, "", false, ErrProtocol},
		{"invalid extranonce1", `{"id":1,"result":[[],123,4]}`, "", false, ErrProtocol},
		{"string size", `{"id":1,"result":[[],"abcd","4"]}`, "", false, ErrProtocol},
		{"negative size", `{"id":1,"result":[[],"abcd",-1]}`, "", false, ErrProtocol},
		{"fractional size", `{"id":1,"result":[[],"abcd",1.5]}`, "", false, ErrProtocol},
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
					assert.ErrorIs(t, decoder.Decode(&req), io.EOF, "Close without sending credentials after a failed subscription")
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
			require.ErrorIs(t, err, tc.wantErr)
			if err != nil {
				require.NotContains(t, err.Error(), "private-data")
			}
		})
	}
}
