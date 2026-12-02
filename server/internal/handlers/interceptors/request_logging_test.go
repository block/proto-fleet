package interceptors

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/block/proto-fleet/server/generated/grpc/hosted/v1/hostedv1connect"
	pairingpb "github.com/block/proto-fleet/server/generated/grpc/pairing/v1"
	"github.com/block/proto-fleet/server/generated/grpc/pairing/v1/pairingv1connect"
	poolpb "github.com/block/proto-fleet/server/generated/grpc/poolconfigurations/v1"
	"github.com/block/proto-fleet/server/generated/grpc/poolconfigurations/v1/poolconfigurationsv1connect"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
)

func TestCredentialRPCLogs(t *testing.T) {
	password := "test-rpc-password"
	pairProcedure := pairingv1connect.PairingServicePairProcedure
	reviewProcedure := poolconfigurationsv1connect.PoolConfigurationServiceAuthorizeWorkerNameReviewsProcedure
	accountReviewProcedure := poolconfigurationsv1connect.PoolConfigurationServiceAuthorizeReviewsProcedure

	for _, level := range []slog.Level{slog.LevelInfo, slog.LevelDebug} {
		t.Run(level.String(), func(t *testing.T) {
			var out bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: level})))
			t.Cleanup(func() { slog.SetDefault(previous) })
			readStderr := captureStderr(t)

			logging := NewRequestLoggingInterceptor(level, RedactedRequestProcedures, RedactedResponseProcedures)
			options := connect.WithInterceptors(
				NewErrorMappingInterceptor(),
				NewErrorStackTraceLoggingInterceptor(level, logging),
				logging,
			)
			mux := http.NewServeMux()
			mux.Handle(pairProcedure, connect.NewUnaryHandler(pairProcedure,
				func(_ context.Context, req *connect.Request[pairingpb.PairRequest]) (*connect.Response[pairingpb.PairResponse], error) {
					if req.Msg.GetCredentials().GetUsername() == "fail" {
						return nil, fleeterror.NewInternalError(req.Msg.GetCredentials().GetPassword())
					}
					return connect.NewResponse(&pairingpb.PairResponse{}), nil
				}, options))
			mux.Handle(reviewProcedure, connect.NewUnaryHandler(reviewProcedure,
				func(_ context.Context, req *connect.Request[poolpb.AuthorizeWorkerNameReviewsRequest]) (*connect.Response[poolpb.AuthorizeWorkerNameReviewsResponse], error) {
					if len(req.Msg.GetReviewIds()) == 0 {
						return nil, connect.NewError(connect.CodeInternal, errors.New(req.Msg.GetPassword()))
					}
					return connect.NewResponse(&poolpb.AuthorizeWorkerNameReviewsResponse{}), nil
				}, options))
			mux.Handle(accountReviewProcedure, connect.NewUnaryHandler(accountReviewProcedure,
				func(_ context.Context, req *connect.Request[poolpb.AuthorizeReviewsRequest]) (*connect.Response[poolpb.AuthorizeReviewsResponse], error) {
					if len(req.Msg.GetReviewIds()) == 0 {
						return nil, errors.New(req.Msg.GetPassword())
					}
					return connect.NewResponse(&poolpb.AuthorizeReviewsResponse{}), nil
				}, options))
			server := httptest.NewServer(mux)
			defer server.Close()
			pair := connect.NewClient[pairingpb.PairRequest, pairingpb.PairResponse](server.Client(), server.URL+pairProcedure)
			review := connect.NewClient[poolpb.AuthorizeWorkerNameReviewsRequest, poolpb.AuthorizeWorkerNameReviewsResponse](server.Client(), server.URL+reviewProcedure)
			accountReview := connect.NewClient[poolpb.AuthorizeReviewsRequest, poolpb.AuthorizeReviewsResponse](server.Client(), server.URL+accountReviewProcedure)

			for _, fail := range []bool{false, true} {
				pairReq := &pairingpb.PairRequest{Credentials: &pairingpb.Credentials{Username: "test-user", Password: &password}}
				reviewReq := &poolpb.AuthorizeWorkerNameReviewsRequest{ReviewIds: []string{"test-review"}, Password: password}
				if fail {
					pairReq.Credentials.Username = "fail"
					reviewReq.ReviewIds = nil
				}
				_, pairErr := pair.CallUnary(t.Context(), connect.NewRequest(pairReq))
				_, reviewErr := review.CallUnary(t.Context(), connect.NewRequest(reviewReq))
				_, accountReviewErr := accountReview.CallUnary(t.Context(), connect.NewRequest(&poolpb.AuthorizeReviewsRequest{
					ReviewIds: reviewReq.ReviewIds, Password: password,
				}))

				if fail {
					require.Error(t, pairErr)
					require.Error(t, reviewErr)
					require.Error(t, accountReviewErr)
					assert.Equal(t, connect.CodeInternal, connect.CodeOf(pairErr))
					assert.Equal(t, connect.CodeInternal, connect.CodeOf(reviewErr))
					assert.Equal(t, connect.CodeInternal, connect.CodeOf(accountReviewErr))
					assert.ErrorContains(t, pairErr, password)
					assert.ErrorContains(t, reviewErr, password)
					assert.ErrorContains(t, accountReviewErr, password)
				} else {
					require.NoError(t, pairErr)
					require.NoError(t, reviewErr)
					require.NoError(t, accountReviewErr)
				}
			}
			server.Close()

			logged := out.String()
			assert.NotContains(t, logged, password)
			assert.Equal(t, 3, strings.Count(logged, "incoming unary request failed"))
			assert.Equal(t, 5, strings.Count(logged, "error_code=internal"))
			assert.Equal(t, 2, strings.Count(logged, "non-FleetError encountered"))
			assert.Contains(t, logged, "error_type=*errors.errorString")
			assert.Contains(t, logged, "error_type=*connect.Error")
			if level == slog.LevelDebug {
				assert.Equal(t, 2, strings.Count(logged, "procedure="+pairProcedure+" "))
				assert.Equal(t, 2, strings.Count(logged, "procedure="+reviewProcedure+" "))
				assert.Equal(t, 2, strings.Count(logged, "procedure="+accountReviewProcedure+" "))
				assert.Contains(t, logged, "request=[REDACTED]")
			} else {
				assert.Equal(t, 1, strings.Count(logged, "procedure="+pairProcedure+" "))
				assert.Equal(t, 1, strings.Count(logged, "procedure="+reviewProcedure+" "))
				assert.Equal(t, 1, strings.Count(logged, "procedure="+accountReviewProcedure+" "))
			}

			stderrLogs := readStderr()
			assert.Contains(t, stderrLogs, "\tat ")
			assert.NotContains(t, stderrLogs, password)
		})
	}
}

func TestStreamErrorsRespectRedaction(t *testing.T) {
	const procedure = "/test.v1.Service/Stream"
	for _, redact := range []bool{false, true} {
		name := "regular"
		var redactedProcedures []string
		if redact {
			name = "redacted"
			redactedProcedures = []string{procedure}
		}
		t.Run(name, func(t *testing.T) {
			out := captureSlogWarn(t)
			logging := NewRequestLoggingInterceptor(slog.LevelDebug, redactedProcedures, nil)
			rawErr := connect.NewError(connect.CodeInternal, errors.New("test-stream-error"))
			conn := &failingStreamingConn{procedure: procedure, err: rawErr}
			handler := logging.WrapStreamingHandler(func(_ context.Context, conn connect.StreamingHandlerConn) error {
				assert.ErrorIs(t, conn.Receive(new(pairingpb.PairRequest)), rawErr)
				assert.ErrorIs(t, conn.Send(&pairingpb.PairResponse{}), rawErr)
				return rawErr
			})

			require.ErrorIs(t, handler(t.Context(), conn), rawErr)
			logged := out.String()
			if redact {
				assert.NotContains(t, logged, "test-stream-error")
				assert.Equal(t, 3, strings.Count(logged, "error_code=internal"))
			} else {
				assert.Contains(t, logged, "test-stream-error")
			}
		})
	}
}

type failingStreamingConn struct {
	connect.StreamingHandlerConn
	procedure string
	err       error
}

func (c *failingStreamingConn) Spec() connect.Spec { return connect.Spec{Procedure: c.procedure} }
func (c *failingStreamingConn) Receive(any) error  { return c.err }
func (c *failingStreamingConn) Send(any) error     { return c.err }

func TestStreamBodiesRespectRedactionDirection(t *testing.T) {
	const (
		requestProcedure   = "/test.v1.Service/RequestRedacted"
		responseProcedure  = "/test.v1.Service/ResponseRedacted"
		openProcedure      = "/test.v1.Service/Open"
		requestBody        = "test-request-body"
		responseBody       = "test-response-body"
		sensitiveProcedure = hostedv1connect.HostedAccountServiceListAccountReportsProcedure
	)
	require.True(t, SensitiveBodyProcedures[sensitiveProcedure])
	tests := []struct {
		name         string
		procedure    string
		wantRequest  bool
		wantResponse bool
	}{
		{"request redacted", requestProcedure, false, true},
		{"response redacted", responseProcedure, true, false},
		{"sensitive body", sensitiveProcedure, false, false},
		{"not redacted", openProcedure, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := captureSlogWarn(t)
			logging := NewRequestLoggingInterceptor(slog.LevelDebug, []string{requestProcedure}, []string{responseProcedure})
			handler := logging.WrapStreamingHandler(func(_ context.Context, conn connect.StreamingHandlerConn) error {
				require.NoError(t, conn.Receive(wrapperspb.String(requestBody)))
				require.NoError(t, conn.Send(wrapperspb.String(responseBody)))
				return nil
			})

			require.NoError(t, handler(t.Context(), &okStreamingConn{procedure: tt.procedure}))

			logged := out.String()
			assert.Contains(t, logged, "incoming streaming request received a message")
			assert.Contains(t, logged, "incoming streaming request sent a message")
			assert.Equal(t, tt.wantRequest, strings.Contains(logged, requestBody))
			assert.Equal(t, tt.wantResponse, strings.Contains(logged, responseBody))
		})
	}
}

func TestUnaryErrorsRedactOnlyForRequestRedactedProcedures(t *testing.T) {
	const (
		procedure = "/test.v1.Service/Unary"
		errorText = "test-unary-error-text"
	)
	sensitiveProcedure := hostedv1connect.HostedAccountServiceListAccountReportsProcedure
	require.True(t, SensitiveBodyProcedures[sensitiveProcedure])
	tests := []struct {
		name      string
		procedure string
		requests  []string
		responses []string
		redact    bool
	}{
		{"regular", procedure, nil, nil, false},
		{"request redacted", procedure, []string{procedure}, nil, true},
		{"response redacted", procedure, nil, []string{procedure}, false},
		{"sensitive body", sensitiveProcedure, nil, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := captureSlogWarn(t)
			logging := NewRequestLoggingInterceptor(slog.LevelDebug, tt.requests, tt.responses)
			mux := http.NewServeMux()
			mux.Handle(tt.procedure, connect.NewUnaryHandler(tt.procedure,
				func(context.Context, *connect.Request[wrapperspb.StringValue]) (*connect.Response[wrapperspb.StringValue], error) {
					return nil, fleeterror.NewInternalError(errorText)
				}, connect.WithInterceptors(logging)))
			server := httptest.NewServer(mux)
			defer server.Close()
			client := connect.NewClient[wrapperspb.StringValue, wrapperspb.StringValue](server.Client(), server.URL+tt.procedure)

			_, err := client.CallUnary(t.Context(), connect.NewRequest(wrapperspb.String("test-request")))
			require.Error(t, err)
			server.Close()

			logged := out.String()
			assert.Contains(t, logged, "incoming unary request failed")
			if tt.redact {
				assert.Contains(t, logged, "error_code=internal")
				assert.NotContains(t, logged, errorText)
			} else {
				assert.Contains(t, logged, errorText)
			}
		})
	}
}

type okStreamingConn struct {
	connect.StreamingHandlerConn
	procedure string
}

func (c *okStreamingConn) Spec() connect.Spec { return connect.Spec{Procedure: c.procedure} }
func (c *okStreamingConn) Receive(any) error  { return nil }
func (c *okStreamingConn) Send(any) error     { return nil }
