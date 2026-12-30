package poolconfigurations

import (
	"context"
	"errors"
	"net"
	"os"
	"syscall"
	"testing"

	pb "github.com/block/proto-fleet/server/generated/grpc/poolconfigurations/v1"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	stratumv1 "github.com/block/proto-fleet/server/internal/infrastructure/stratum/v1"
	"github.com/stretchr/testify/require"
)

func TestConnectionFailure(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want pb.PoolConnectionFailure
	}{
		{"dns", &net.DNSError{IsNotFound: true}, pb.PoolConnectionFailure_POOL_CONNECTION_FAILURE_DNS},
		{"dns timeout", &net.DNSError{IsTimeout: true}, pb.PoolConnectionFailure_POOL_CONNECTION_FAILURE_TIMEOUT},
		{"dial timeout", context.DeadlineExceeded, pb.PoolConnectionFailure_POOL_CONNECTION_FAILURE_TIMEOUT},
		{"read timeout", os.ErrDeadlineExceeded, pb.PoolConnectionFailure_POOL_CONNECTION_FAILURE_TIMEOUT},
		{"refused", &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}, pb.PoolConnectionFailure_POOL_CONNECTION_FAILURE_REFUSED},
		{"subscription", stratumv1.ErrProtocol, pb.PoolConnectionFailure_POOL_CONNECTION_FAILURE_PROTOCOL},
		{"authorization error", stratumv1.ErrAuthorization, pb.PoolConnectionFailure_POOL_CONNECTION_FAILURE_AUTHORIZATION},
		{"authorization false", nil, pb.PoolConnectionFailure_POOL_CONNECTION_FAILURE_AUTHORIZATION},
		{"unknown", errors.New("secret: connection refused"), pb.PoolConnectionFailure_POOL_CONNECTION_FAILURE_UNSPECIFIED},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.err
			if err != nil {
				err = fleeterror.NewFailedPreconditionErrorf("pool check: %w", err)
			}
			require.Equal(t, tc.want, connectionFailure(err))
		})
	}
}
