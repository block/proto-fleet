package interceptors

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
)

// captureSlogWarn redirects slog to a buffer and returns it.
func captureSlogWarn(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &buf
}

// captureStderr redirects os.Stderr to a file and returns a reader for it.
func captureStderr(t *testing.T) func() string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stderr.log")
	file, err := os.Create(path)
	require.NoError(t, err)
	previous := os.Stderr
	os.Stderr = file
	t.Cleanup(func() {
		os.Stderr = previous
		assert.NoError(t, file.Close())
	})
	return func() string {
		contents, err := os.ReadFile(path)
		require.NoError(t, err)
		return string(contents)
	}
}

func TestLogError_DoesNotWarnOnExpectedConnectError(t *testing.T) {
	// Arrange -- protovalidate emits *connect.Error with InvalidArgument; that
	// is in fleeterror.isExpectedCode and should be classified as expected.
	out := captureSlogWarn(t)
	interceptor := NewErrorStackTraceLoggingInterceptor(slog.LevelInfo, NewRequestLoggingInterceptor(slog.LevelInfo, nil, nil))
	err := connect.NewError(connect.CodeInvalidArgument, errors.New("validation error: url: does not match regex pattern"))

	// Act
	interceptor.logError("/test.v1.Service/Call", err)

	// Assert
	assert.NotContains(t, out.String(), "non-FleetError encountered",
		"InvalidArgument from a non-FleetError source should not trigger the missing-wrapping warning")
}

func TestLogError_StillWarnsOnUnexpectedConnectError(t *testing.T) {
	// Arrange -- Internal-class connect.Error is genuinely unexpected and should
	// still be flagged so a developer wraps it as FleetError.
	out := captureSlogWarn(t)
	interceptor := NewErrorStackTraceLoggingInterceptor(slog.LevelInfo, NewRequestLoggingInterceptor(slog.LevelInfo, nil, nil))
	err := connect.NewError(connect.CodeInternal, errors.New("oops"))

	// Act
	interceptor.logError("/test.v1.Service/Call", err)

	// Assert
	assert.Contains(t, out.String(), "non-FleetError encountered",
		"Internal-class non-FleetError should still WARN")
}

func TestLogError_StillWarnsOnPlainError(t *testing.T) {
	// Arrange
	out := captureSlogWarn(t)
	interceptor := NewErrorStackTraceLoggingInterceptor(slog.LevelInfo, NewRequestLoggingInterceptor(slog.LevelInfo, nil, nil))
	err := errors.New("bare error from somewhere")

	// Act
	interceptor.logError("/test.v1.Service/Call", err)

	// Assert
	assert.Contains(t, out.String(), "non-FleetError encountered",
		"a non-connect, non-FleetError must still surface the warning")
	assert.True(t, strings.Contains(out.String(), "bare error from somewhere"),
		"underlying error message must appear in the WARN output")
}

func TestLogError_RedactedProcedureKeepsStackTraceWithoutMessage(t *testing.T) {
	const (
		redactedProcedure = "/test.v1.Service/Redacted"
		openProcedure     = "/test.v1.Service/Open"
		secret            = "test-secret-password"
	)
	fleetErr := fleeterror.NewInternalError(secret)
	tests := []struct {
		name       string
		procedure  string
		err        error
		wantSecret bool
	}{
		{"redacted fleet error", redactedProcedure, fleetErr, false},
		{"redacted wrapped fleet error", redactedProcedure, fmt.Errorf("wrapped %s: %w", secret, fleetErr), false},
		{"regular fleet error", openProcedure, fleetErr, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			slogOut := captureSlogWarn(t)
			readStderr := captureStderr(t)
			interceptor := NewErrorStackTraceLoggingInterceptor(slog.LevelInfo,
				NewRequestLoggingInterceptor(slog.LevelInfo, []string{redactedProcedure}, nil))

			interceptor.logError(tt.procedure, tt.err)

			stderr := readStderr()
			assert.Contains(t, stderr, "FleetError: internal")
			assert.Contains(t, stderr, "\tat ")
			assert.Equal(t, tt.wantSecret, strings.Contains(stderr, secret))
			assert.NotContains(t, slogOut.String(), secret)
		})
	}
}

func TestLogError_RedactedProcedureWarnsWithTypeAndCode(t *testing.T) {
	const (
		procedure = "/test.v1.Service/Redacted"
		secret    = "test-secret-password"
	)
	tests := []struct {
		name     string
		err      error
		wantType string
		wantCode string
	}{
		{"plain error", errors.New(secret), "*errors.errorString", "error_code=internal"},
		{"connect error", connect.NewError(connect.CodeUnavailable, errors.New(secret)), "*connect.Error", "error_code=unavailable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			slogOut := captureSlogWarn(t)
			interceptor := NewErrorStackTraceLoggingInterceptor(slog.LevelInfo,
				NewRequestLoggingInterceptor(slog.LevelInfo, nil, []string{procedure}))

			interceptor.logError(procedure, tt.err)

			logged := slogOut.String()
			assert.Contains(t, logged, "non-FleetError encountered")
			assert.Contains(t, logged, "error_type="+tt.wantType)
			assert.Contains(t, logged, tt.wantCode)
			assert.NotContains(t, logged, secret)
		})
	}
}
