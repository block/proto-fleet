package command

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/commandtype"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
)

func TestQueuedScopedMiningRejection(t *testing.T) {
	for _, scope := range []struct {
		noun string
		kind commandtype.Type
	}{{"tank", commandtype.SetTankMining}, {"module", commandtype.SetModuleMining}} {
		for _, uncertain := range []bool{false, true} {
			t.Run(scope.noun+"/"+map[bool]string{false: "rejected", true: "uncertain"}[uncertain], func(t *testing.T) {
				svc, conn, deviceID, _, payload := setupTankMiningExecution(t)
				message, _ := enqueueFenceTestCommand(t, conn, deviceID, scope.kind, payload)
				attempt, err := devicewrite.NewService(conn).BeginQueuedHost(t.Context(), message)
				require.NoError(t, err)
				failure := sdk.WithWriteOutcome(errors.New("a: private controller diagnostic"), sdk.WriteRejected, sdk.WriteStageDispatch, sdk.WriteReasonRejected)
				if uncertain {
					failure = devicewrite.UncertainDelivery(failure)
				}
				outcome := svc.executeContainerWrite(attempt.Context(t.Context()), containerWriteScope{
					deviceID: deviceID, orgID: payload.OrgID, noun: scope.noun,
				}, nil, func(context.Context) error { return failure })
				require.True(t, fleeterror.IsFailedPreconditionError(outcome), "the queue must fail permanently")
				if uncertain {
					require.ErrorContains(t, outcome, "outcome unconfirmed")
					require.NotEqual(t, sdk.WriteRejected, sdk.WriteEvidence(outcome).GetReason())
				} else {
					require.Equal(t, sdk.WriteRejected, sdk.WriteEvidence(outcome).GetReason())
					require.Equal(t, "failed_precondition: "+scope.noun+" mining failed: all targeted boards rejected the request", sanitizedErrorInfo(outcome).String)
				}
				require.NotContains(t, sanitizedErrorInfo(outcome).String, "private")
				require.NoError(t, attempt.Finish(t.Context(), outcome))
				attempts, err := sqlc.New(conn).ListDeviceWriteAttemptsForQueueMessage(t.Context(), sql.NullInt64{Int64: message.ID, Valid: true})
				require.NoError(t, err)
				require.Len(t, attempts, 1)
				if uncertain {
					require.Equal(t, "unknown", attempts[0].Status)
				} else {
					require.Equal(t, "complete", attempts[0].Status)
					require.Contains(t, string(attempts[0].WriteOutcome), sdk.WriteRejected)
				}
			})
		}
	}
}
