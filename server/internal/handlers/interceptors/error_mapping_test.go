package interceptors

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/emptypb"
)

func TestMapErrorPreservesConnectErrors(t *testing.T) {
	validationErr := connect.NewError(connect.CodeInvalidArgument, errors.New("invalid priority"))

	err := mapError(validationErr)

	require.Error(t, err)
	var connectErr *connect.Error
	require.ErrorAs(t, err, &connectErr)
	assert.Equal(t, connect.CodeInvalidArgument, connectErr.Code())
	assert.Same(t, validationErr, connectErr)
}

func TestMapErrorConvertsFleetErrors(t *testing.T) {
	err := mapError(fleeterror.NewUnimplementedError("not ready"))

	require.Error(t, err)
	var connectErr *connect.Error
	require.ErrorAs(t, err, &connectErr)
	assert.Equal(t, connect.CodeUnimplemented, connectErr.Code())
}

func TestMapErrorConvertsGenericErrorsToInternal(t *testing.T) {
	err := mapError(errors.New("plain failure"))

	require.Error(t, err)
	var connectErr *connect.Error
	require.ErrorAs(t, err, &connectErr)
	assert.Equal(t, connect.CodeInternal, connectErr.Code())
}

func TestUnaryErrorMappingHTTPStatus(t *testing.T) {
	const procedure = "/fleet.test.Service/Read"
	for _, tc := range []struct {
		name   string
		err    error
		status int
	}{
		{"canceled context", context.Canceled, 499},
		{"cancellation wrapped as internal", fleeterror.NewInternalErrorf("database read: %w", context.Canceled), 499},
		{"server deadline", connect.NewError(connect.CodeDeadlineExceeded, context.DeadlineExceeded), http.StatusGatewayTimeout},
		{"database failure", fleeterror.NewInternalError("database read failed"), http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := connect.NewUnaryHandler(procedure,
				func(context.Context, *connect.Request[emptypb.Empty]) (*connect.Response[emptypb.Empty], error) {
					return nil, tc.err
				},
				connect.WithInterceptors(NewErrorMappingInterceptor()),
			)
			request := httptest.NewRequest(http.MethodPost, procedure, strings.NewReader("{}"))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Connect-Protocol-Version", "1")
			response := httptest.NewRecorder()

			handler.ServeHTTP(response, request)

			require.Equal(t, tc.status, response.Code, response.Body.String())
		})
	}
}
