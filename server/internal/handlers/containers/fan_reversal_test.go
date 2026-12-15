package containers

import (
	"testing"

	pb "github.com/block/proto-fleet/server/generated/grpc/containers/v1"
	"github.com/block/proto-fleet/server/internal/domain/command"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
)

func TestFanReversalResponseDistinguishesRecoveryFromControllerTimeout(t *testing.T) {
	timeout, err := fanReversalResponse(sdk.FanReversalUnknown, nil)
	require.NoError(t, err)
	require.Equal(t, pb.FanReversalResult_FAN_REVERSAL_RESULT_UNKNOWN, timeout.Msg.Result)

	missing, err := fanReversalResponse(sdk.FanReversalUnknown, command.ErrFanReversalRecoveryRequired)
	require.NoError(t, err)
	require.Equal(t, pb.FanReversalResult_FAN_REVERSAL_RESULT_RECOVERY_REQUIRED, missing.Msg.Result)

	refusal := fleeterror.NewFailedPreconditionError("Fleet could not send the request.")
	response, err := fanReversalResponse(sdk.FanReversalUnknown, refusal)
	require.ErrorIs(t, err, refusal)
	require.Nil(t, response)
}
