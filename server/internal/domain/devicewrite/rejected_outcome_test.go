package devicewrite_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	gatewaypb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/commandtype"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/block/proto-fleet/server/internal/domain/miner/remotenode"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
	"github.com/stretchr/testify/require"
)

type rejectedMiningSender struct{ outcome, stage string }

func (s rejectedMiningSender) SendCommand(context.Context, int64, gatewaypb.CommandProtocolVersion, *gatewaypb.ControlCommand) (*gatewaypb.ControlAck, error) {
	return &gatewaypb.ControlAck{Code: gatewaypb.AckCode_ACK_CODE_INTERNAL, ErrorMessage: "module mining failed: a: policy rejection", WriteOutcome: &gatewaypb.DeviceWriteOutcome{Outcome: s.outcome, Stage: s.stage, Reason: "rejected"}}, nil
}

func TestRemoteMiningRejectionRetiresAttemptAndAdmitsPoolWrite(t *testing.T) {
	for _, tc := range []struct {
		name, outcome, stage string
		admitted             bool
	}{
		{"rejected", sdk.WriteRejected, "dispatch", true},
		{"missing evidence", "", "", false},
		{"invalid evidence", sdk.WriteRejected, "invalid", false},
		{"unknown", sdk.WriteUnknown, "dispatch", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database, org, device, message, _ := queuedFenceFixture(t, commandtype.SetModuleMining)
			service := devicewrite.NewService(database.DB)
			attempt, err := service.BeginQueuedHost(t.Context(), message)
			require.NoError(t, err)
			miner, err := remotenode.New(remotenode.Config{Sender: rejectedMiningSender{outcome: tc.outcome, stage: tc.stage}, FleetNodeID: 7, OrgID: org, DeviceIdentifier: "ct1", DriverName: "proto", IPAddress: "192.0.2.1", Port: "8080", URLScheme: "http"})
			require.NoError(t, err)
			outcome := devicewrite.Dispatch(attempt.Context(t.Context()), func(ctx context.Context) error {
				return miner.SetModuleMining(ctx, sdk.ModuleMiningRequest{Mining: new(true), Modules: []sdk.ModuleMiningTarget{{Tank: 1, Module: 1, ReportedID: "a"}}})
			})
			require.ErrorContains(t, outcome, "a: policy rejection")
			require.NoError(t, attempt.Finish(t.Context(), outcome))
			attempts, err := sqlc.New(database.DB).ListDeviceWriteAttemptsForQueueMessage(t.Context(), sql.NullInt64{Int64: message.ID, Valid: true})
			require.NoError(t, err)
			require.Len(t, attempts, 1)
			state := attempts[0].Status
			var evidence map[string]string
			require.NoError(t, json.Unmarshal(attempts[0].WriteOutcome, &evidence))
			if tc.admitted {
				require.Equal(t, "complete", state)
				require.Equal(t, sdk.WriteRejected, evidence["outcome"])
			} else {
				require.Equal(t, "unknown", state)
				require.Equal(t, sdk.WriteUnknown, evidence["outcome"])
			}
			// The command stays failed independently of physical-attempt retirement.
			_, err = sqlc.New(database.DB).UpdateMessageStatus(t.Context(), sqlc.UpdateMessageStatusParams{ID: message.ID, Status: sqlc.QueueStatusEnumFAILED})
			require.NoError(t, err)
			err = checkPoolWriteAdmission(t, database.DB, org, device)
			require.Equal(t, tc.admitted, err == nil)
			if !tc.admitted {
				require.ErrorContains(t, err, "unresolved configuration operation")
			}

		})
	}
}

func TestLaterRejectionDoesNotClearEarlierUnknownAttempt(t *testing.T) {
	database, org, device, message, _ := queuedFenceFixture(t, commandtype.SetModuleMining)
	service := devicewrite.NewService(database.DB)
	earlier, err := service.BeginQueuedHost(t.Context(), message)
	require.NoError(t, err)
	later, err := service.BeginHost(t.Context(), org, device, 0)
	require.NoError(t, err)
	unknown := devicewrite.Dispatch(earlier.Context(t.Context()), func(context.Context) error { return devicewrite.UncertainDelivery(context.DeadlineExceeded) })
	rejected := devicewrite.Dispatch(later.Context(t.Context()), func(context.Context) error {
		return sdk.WithWriteOutcome(context.Canceled, sdk.WriteRejected, sdk.WriteStageDispatch, sdk.WriteReasonRejected)
	})
	require.Equal(t, sdk.WriteRejected, sdk.WriteEvidence(rejected).GetReason())
	require.NoError(t, earlier.Finish(t.Context(), unknown))
	require.NoError(t, later.Finish(t.Context(), rejected))
	_, err = sqlc.New(database.DB).UpdateMessageStatus(t.Context(), sqlc.UpdateMessageStatusParams{ID: message.ID, Status: sqlc.QueueStatusEnumFAILED})
	require.NoError(t, err)
	require.ErrorContains(t, checkPoolWriteAdmission(t, database.DB, org, device), "unresolved configuration operation")

	attempts, err := sqlc.New(database.DB).ListDeviceWriteAttemptsForQueueMessage(t.Context(), sql.NullInt64{Int64: message.ID, Valid: true})
	require.NoError(t, err)
	require.Len(t, attempts, 1)
	require.Equal(t, "unknown", attempts[0].Status)
}

func checkPoolWriteAdmission(t *testing.T, conn *sql.DB, org, device int64) error {
	t.Helper()
	return db.WithTransactionNoResult(t.Context(), conn, func(q sqlc.Querier) error {
		if _, err := q.LockDeviceWriteFenceRecord(t.Context(), sqlc.LockDeviceWriteFenceRecordParams{OrganizationID: org, DeviceID: device}); err != nil {
			return err
		}
		return devicewrite.RequireNoConflictingPoolWrites(t.Context(), q, org, device)
	})
}
