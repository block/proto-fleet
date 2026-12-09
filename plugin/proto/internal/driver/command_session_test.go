package driver

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
)

const (
	identityPath = "/api/v1/pairing/info"
	loginPath    = "/api/v1/auth/login"
	poolsPath    = "/api/v1/pools"
	startPath    = "/api/v1/mining/start"
	rebootPath   = "/api/v1/system/reboot"
	firmwarePath = "/api/v1/system/update"
)

type rigCommandFixture struct {
	mu                sync.Mutex
	paths             []string
	serial            string
	token             int
	dropStart         bool
	rejectLogin       bool
	replaceAfterLogin bool
	interleavedLogin  bool
	loginStarted      chan struct{}
	continueLogin     chan struct{}
}

func (f *rigCommandFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.paths = append(f.paths, r.URL.Path)
	serial := f.serial
	drop := f.dropStart
	switch r.URL.Path {
	case identityPath:
		if f.replaceAfterLogin && f.token > 0 {
			serial = "replacement-rig"
		}
	case loginPath:
		if !f.rejectLogin {
			f.token++
		}
	case poolsPath:
		if f.interleavedLogin {
			f.token++
		}
	}
	token := fmt.Sprintf("token-%d", f.token)
	f.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case identityPath:
		_, _ = fmt.Fprintf(w, `{"cb_sn":%q,"mac":"00:11:22:33:44:55"}`, serial)
		return
	case loginPath:
		if f.rejectLogin {
			http.Error(w, "invalid password", http.StatusUnauthorized)
			return
		}
		if f.loginStarted != nil {
			close(f.loginStarted)
			<-f.continueLogin
		}
		_, _ = fmt.Fprintf(w, `{"access_token":%q}`, token)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+token {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch r.URL.Path {
	case startPath:
		if drop {
			hijacker, ok := w.(http.Hijacker)
			if !ok {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			conn, _, err := hijacker.Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
	case poolsPath:
		_, _ = fmt.Fprint(w, `{"pools":[{"id":0,"url":"stratum+tcp://pool.example:3333","user":"worker"}]}`)
	case "/api/v1/mining":
		_, _ = fmt.Fprint(w, `{"mining-status":{"status":"Mining"}}`)
	case "/api/v1/telemetry":
		_, _ = fmt.Fprint(w, "{}")
	case "/api/v1/system/status":
		_, _ = fmt.Fprint(w, `{"default_password_active":false}`)
	case "/api/v1/system":
		_, _ = fmt.Fprint(w, `{"system-info":{"os":{"name":"ProtoOS","version":"2.0.0"}}}`)
	case rebootPath:
	case firmwarePath:
		_, _ = io.Copy(io.Discard, r.Body)
	default:
		http.NotFound(w, r)
	}
}

func (f *rigCommandFixture) takePaths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	paths := f.paths
	f.paths = nil
	return paths
}

func newRigCommandDriver(t *testing.T, fixture *rigCommandFixture) (*Driver, sdk.DeviceInfo, sdk.SecretBundle) {
	t.Helper()
	server := httptest.NewServer(fixture)
	t.Cleanup(server.Close)
	host, portText, err := net.SplitHostPort(server.Listener.Addr().String())
	require.NoError(t, err)
	port, err := sdk.ParsePort(portText)
	require.NoError(t, err)
	driver, err := New(0)
	require.NoError(t, err)
	return driver, sdk.DeviceInfo{
		DeviceClass: sdk.DeviceClassRig, Host: host, Port: port, URLScheme: "http",
		SerialNumber: fixture.serial, MacAddress: "00:11:22:33:44:55",
	}, sdk.SecretBundle{Kind: sdk.UsernamePassword{Username: "admin", Password: "secret"}}
}

func TestOpenRigCommandsReuseSessionUntilBindingOrDeviceChanges(t *testing.T) {
	fixture := &rigCommandFixture{serial: "rig-1"}
	driver, info, secret := newRigCommandDriver(t, fixture)
	binding := make([]byte, 32)
	read := func(id string, info sdk.DeviceInfo, secret sdk.SecretBundle, scope []byte) {
		t.Helper()
		result, err := driver.OpenDevice(t.Context(), id, info, secret, sdk.DeviceOpenOptions{SessionScope: scope})
		require.NoError(t, err)
		pools, err := result.Device.GetMiningPools(t.Context())
		require.NoError(t, err)
		require.Len(t, pools, 1)
		require.NoError(t, result.Device.Close(t.Context()))
	}
	cold := []string{identityPath, loginPath, identityPath, poolsPath}
	read("cold", info, secret, binding)
	require.Equal(t, cold, fixture.takePaths())
	read("warm", info, secret, binding)
	require.Equal(t, []string{identityPath, poolsPath}, fixture.takePaths())

	// A rejected token is refreshed once after another live identity check.
	fixture.mu.Lock()
	fixture.token++
	fixture.mu.Unlock()
	read("expired", info, secret, binding)
	require.Equal(t, append([]string{identityPath, poolsPath}, cold...), fixture.takePaths())

	firmware, err := driver.OpenDevice(t.Context(), "upload", info, secret, sdk.DeviceOpenOptions{SessionScope: binding})
	require.NoError(t, err)
	const image = "firmware fixture"
	require.NoError(t, firmware.Device.FirmwareUpdate(t.Context(), sdk.FirmwareFile{
		Filename: "fixture.bin", Size: int64(len(image)), Reader: strings.NewReader(image),
	}))
	require.NoError(t, firmware.Device.Close(t.Context()))
	require.Equal(t, []string{identityPath, loginPath, identityPath, firmwarePath}, fixture.takePaths())
	read("after-upload", info, secret, binding)
	require.Equal(t, cold, fixture.takePaths())

	reboot, err := driver.OpenDevice(t.Context(), "reboot", info, secret, sdk.DeviceOpenOptions{SessionScope: binding})
	require.NoError(t, err)
	require.NoError(t, reboot.Device.Reboot(t.Context()))
	require.NoError(t, reboot.Device.Close(t.Context()))
	require.Equal(t, []string{identityPath, rebootPath}, fixture.takePaths())
	read("after-reboot", info, secret, binding)
	require.Equal(t, cold, fixture.takePaths())

	changedBinding := make([]byte, 32)
	changedBinding[0] = 1
	read("ownership", info, secret, changedBinding)
	require.Equal(t, cold, fixture.takePaths())
	rotated := sdk.SecretBundle{Kind: sdk.UsernamePassword{Username: "admin", Password: "new-password"}}
	read("credentials", info, rotated, changedBinding)
	require.Equal(t, cold, fixture.takePaths())
	info.RPCPort++
	read("route", info, rotated, changedBinding)
	require.Equal(t, cold, fixture.takePaths())

	mutation, err := driver.OpenDevice(t.Context(), "start", info, rotated, sdk.DeviceOpenOptions{SessionScope: changedBinding})
	require.NoError(t, err)
	defer mutation.Device.Close(t.Context())
	fixture.mu.Lock()
	fixture.dropStart = true
	fixture.mu.Unlock()
	err = mutation.Device.StartMining(t.Context())
	require.Error(t, err)
	require.Contains(t, []string{"", sdk.WriteUnknown}, sdk.WriteEvidence(err).GetReason())
	require.Equal(t, []string{identityPath, startPath}, fixture.takePaths(), "a lost response must not replay the write")

	fixture.mu.Lock()
	fixture.serial = "different-rig"
	fixture.mu.Unlock()
	err = mutation.Device.Reboot(t.Context())
	require.Error(t, err)
	require.Equal(t, sdk.WriteNotDispatched, sdk.WriteEvidence(err).GetReason())
	require.Equal(t, []string{identityPath}, fixture.takePaths(), "replacement must not receive credentials or a token")
}

func TestOpenRigWriteWithRejectedLoginIsNotDispatched(t *testing.T) {
	fixture := &rigCommandFixture{serial: "rig-1", rejectLogin: true}
	driver, info, secret := newRigCommandDriver(t, fixture)
	result, err := driver.OpenDevice(t.Context(), "reboot", info, secret, sdk.DeviceOpenOptions{SessionScope: make([]byte, 32)})
	require.NoError(t, err)
	defer result.Device.Close(t.Context())

	err = result.Device.Reboot(t.Context())
	require.Equal(t, codes.Unauthenticated, grpcstatus.Code(err))
	require.Equal(t, sdk.WriteNotDispatched, sdk.WriteEvidence(err).GetReason())
	require.Equal(t, []string{identityPath, loginPath}, fixture.takePaths())
}

func TestOpenRigTelemetrySharesCommandLogin(t *testing.T) {
	fixture := &rigCommandFixture{serial: "rig-1", loginStarted: make(chan struct{}), continueLogin: make(chan struct{})}
	var unblock sync.Once
	defer unblock.Do(func() { close(fixture.continueLogin) })
	driver, info, secret := newRigCommandDriver(t, fixture)
	options := sdk.DeviceOpenOptions{SessionScope: make([]byte, 32)}
	read, err := driver.OpenDevice(t.Context(), "read", info, secret, options)
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() {
		_, err := read.Device.GetMiningPools(t.Context())
		done <- err
	}()
	select {
	case <-fixture.loginStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("read did not reach login")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	other, err := driver.OpenDevice(t.Context(), "cancel", info, secret, options)
	require.NoError(t, err)
	_, err = other.Device.GetMiningPools(ctx)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NoError(t, other.Device.Close(t.Context()))

	unblock.Do(func() { close(fixture.continueLogin) })
	require.NoError(t, <-done)
	require.NoError(t, read.Device.Close(t.Context()))

	telemetry, err := driver.OpenDevice(t.Context(), "telemetry", info, secret, sdk.DeviceOpenOptions{
		SessionScope: options.SessionScope, Observe: true,
	})
	require.NoError(t, err)
	_, err = telemetry.Device.Status(t.Context())
	require.NoError(t, err)
	require.NoError(t, telemetry.Device.Close(t.Context()))
	require.Equal(t, 1, fixture.token)
}
