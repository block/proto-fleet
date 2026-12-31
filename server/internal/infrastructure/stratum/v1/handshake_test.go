package stratum

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"testing"
	"time"

	"github.com/block/proto-fleet/server/internal/infrastructure/pooldial"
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

func newTestTLSConfigs(t *testing.T) (*tls.Config, *tls.Config) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1"), net.IPv6loopback},
		DNSNames:              []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	serverTLS := &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
	}
	clientTLS := &tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    roots,
	}
	return serverTLS, clientTLS
}

func TestPoolHandshakeTLS(t *testing.T) {
	serverTLS, clientTLS := newTestTLSConfigs(t)
	const subscription = `{"id":1,"result":[[["mining.notify","session"]],"abcd",4],"error":null}`

	for _, tc := range []struct {
		name      string
		scheme    string
		authorize string
		connected bool
	}{
		{"stratum+ssl authorized", "stratum+ssl://", `{"id":2,"result":true}`, true},
		{"ssl authorized", "ssl://", `{"id":2,"result":true}`, true},
		{"stratum+ssl rejected", "stratum+ssl://", `{"id":2,"result":false}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listener, err := tls.Listen("tcp", "127.0.0.1:0", serverTLS)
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
				_, _ = fmt.Fprintln(conn, subscription)
				if !assert.NoError(t, decoder.Decode(&req)) || !assert.Equal(t, "mining.authorize", req.Method) {
					return
				}
				_, _ = fmt.Fprintln(conn, tc.authorize)
			}()
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			connected, err := authenticate(ctx, tc.scheme+listener.Addr().String(), "worker", NewSecret(""), clientTLS)
			<-done
			require.NoError(t, err)
			require.Equal(t, tc.connected, connected)
		})
	}

	t.Run("untrusted certificate fails TLS verification", func(t *testing.T) {
		listener, err := tls.Listen("tcp", "127.0.0.1:0", serverTLS)
		require.NoError(t, err)
		defer listener.Close()
		done := make(chan struct{})
		go func() {
			defer close(done)
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
			_, _ = io.ReadAll(conn)
		}()
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		connected, err := Authenticate(ctx, "stratum+ssl://"+listener.Addr().String(), "worker", NewSecret(""))
		<-done
		require.False(t, connected)
		var unknownAuth x509.UnknownAuthorityError
		require.ErrorAs(t, err, &unknownAuth)
	})

	t.Run("plain tcp peer fails TLS handshake", func(t *testing.T) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		defer listener.Close()
		done := make(chan struct{})
		go func() {
			defer close(done)
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = fmt.Fprintln(conn, "not-tls")
		}()
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		connected, err := authenticate(ctx, "stratum+ssl://"+listener.Addr().String(), "worker", NewSecret(""), clientTLS)
		<-done
		require.False(t, connected)
		require.ErrorContains(t, err, "tls handshake")
	})

	t.Run("public only blocks loopback before tls handshake", func(t *testing.T) {
		connected, err := Authenticate(pooldial.PublicOnly(t.Context()), "stratum+ssl://127.0.0.1:3333", "worker", nil)
		require.False(t, connected)
		require.ErrorIs(t, err, pooldial.ErrPrivateDestination)
	})
}

func TestParseStratumURL(t *testing.T) {
	for _, tc := range []struct {
		raw     string
		network string
		host    string
		address string
		useTLS  bool
	}{
		{"stratum+tcp://pool.example", "tcp", "pool.example", "pool.example:3333", false},
		{"stratum+tcp://pool.example:4444", "tcp", "pool.example", "pool.example:4444", false},
		{"tcp://localhost:3333", "tcp", "localhost", "localhost:3333", false},
		{"stratum+ssl://pool.example", "tcp", "pool.example", "pool.example:3333", true},
		{"stratum+ssl://[::1]:3334", "tcp", "::1", "[::1]:3334", true},
		{"ssl://127.0.0.1:3334", "tcp", "127.0.0.1", "127.0.0.1:3334", true},
		{"", "", "", ":3333", false},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			got, err := parseStratumURL(tc.raw)
			require.NoError(t, err)
			require.Equal(t, stratumEndpoint{
				network: tc.network,
				host:    tc.host,
				address: tc.address,
				useTLS:  tc.useTLS,
			}, got)
		})
	}
}
