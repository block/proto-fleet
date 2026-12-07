package command

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/protobuf/encoding/protojson"

	gatewaypb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	commandMocks "github.com/block/proto-fleet/server/internal/domain/command/mocks"
	"github.com/block/proto-fleet/server/internal/domain/commandtype"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/passwordupdate"
	"github.com/block/proto-fleet/server/internal/domain/miner/dto"
	minerIfaceMocks "github.com/block/proto-fleet/server/internal/domain/miner/interfaces/mocks"
	"github.com/block/proto-fleet/server/internal/domain/miner/models"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	"github.com/block/proto-fleet/server/internal/infrastructure/encrypt"
	"github.com/block/proto-fleet/server/internal/infrastructure/id"
	"github.com/block/proto-fleet/server/internal/infrastructure/queue"
)

func TestUpdateMinerPasswordQueuesMixedRoutes(t *testing.T) {
	svc, conn, localID, localName := newRigConfigCommandFixture(t)
	const nodeMiner = "node-rig"
	nodeID := seedRigConfigDevice(t, conn, 1, nodeMiner, "Proto", sqlc.PairingStatusEnumPAIRED)
	privateKey := bindCommandTestFleetNodeDevice(t, conn, nodeID)
	svc.credentialsVerifier = &mockCredentialsVerifier{}
	svc.userStore = sqlstores.NewSQLUserStore(conn)
	input := dto.UpdateMinerPasswordPayload{NewPassword: "next-test-password", CurrentPassword: "current-test-password"}
	dispatch := func() (*CommandResult, error) {
		return svc.UpdateMinerPassword(manualSessionCtx(1), includeSelector(nodeMiner, localName),
			input.NewPassword, input.CurrentPassword, "rig-config-user", "test-user-password")
	}

	secrets := svc.encryptService
	svc.encryptService = nil
	result, err := dispatch()
	require.Error(t, err)
	require.Nil(t, result)
	assertCommandDispatchRows(t, conn, 0)
	svc.encryptService = secrets

	result, err = dispatch()
	require.NoError(t, err)
	require.Equal(t, 2, result.DispatchedCount)
	rows, err := sqlc.New(conn).GetQueueMessagesByBatch(t.Context(), result.BatchIdentifier)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	byDevice := make(map[int64]json.RawMessage)
	for _, row := range rows {
		require.True(t, row.Payload.Valid)
		require.NotContains(t, string(row.Payload.RawMessage), input.NewPassword)
		require.NotContains(t, string(row.Payload.RawMessage), input.CurrentPassword)
		byDevice[row.DeviceID] = row.Payload.RawMessage
	}

	got, ok := openPasswordUpdate(secrets, localID, byDevice[localID])
	require.True(t, ok)
	require.Equal(t, input, got)
	// The worker must accept the Node payload that dispatch queues.
	nodePayload, ok := openPasswordUpdate(nil, nodeID, byDevice[nodeID])
	require.True(t, ok)
	require.NotNil(t, nodePayload.EncryptedPasswordUpdate)
	var nodeAction gatewaypb.UpdateMinerPasswordAction
	require.NoError(t, protojson.Unmarshal(byDevice[nodeID], &nodeAction))
	nodeSecret, err := passwordupdate.Decrypt(privateKey, nodeAction.GetEncryptedPasswordUpdate(), nodeMiner)
	require.NoError(t, err)
	require.Equal(t, passwordupdate.Secret{
		DeviceIdentifier: nodeMiner, CurrentPassword: input.CurrentPassword, NewPassword: input.NewPassword,
	}, nodeSecret)
}

func TestLocalPasswordUpdateRoundTrip(t *testing.T) {
	const id int64 = 9_007_199_254_740_993
	secrets := newPasswordTestSecrets(t)
	input := dto.UpdateMinerPasswordPayload{CurrentPassword: "旧 password", NewPassword: " \"password\"\n"}
	envelope, err := encryptLocalPasswordUpdate(secrets, id, input)
	require.NoError(t, err)
	require.NotEmpty(t, envelope.LocalPasswordCiphertext)
	raw, err := json.Marshal(envelope)
	require.NoError(t, err)
	require.JSONEq(t, fmt.Sprintf(`{"local_password_ciphertext":%q}`, envelope.LocalPasswordCiphertext), string(raw))
	got, ok := openPasswordUpdate(secrets, id, raw)
	require.True(t, ok)
	require.Equal(t, input, got)
	_, ok = openPasswordUpdate(secrets, id-1, raw)
	require.False(t, ok)
}

func TestEncryptLocalPasswordUpdateRequiresCompleteInput(t *testing.T) {
	secrets := newPasswordTestSecrets(t)
	input := dto.UpdateMinerPasswordPayload{CurrentPassword: "current", NewPassword: "next"}
	for _, tc := range []struct {
		name    string
		secrets *encrypt.Service
		id      int64
		input   dto.UpdateMinerPasswordPayload
	}{
		{"missing key", nil, 1, input},
		{"invalid key", &encrypt.Service{}, 1, input},
		{"missing device", secrets, 0, input},
		{"missing current", secrets, 1, dto.UpdateMinerPasswordPayload{NewPassword: input.NewPassword}},
		{"missing new", secrets, 1, dto.UpdateMinerPasswordPayload{CurrentPassword: input.CurrentPassword}},
		{"node representation", secrets, 1, dto.UpdateMinerPasswordPayload{
			CurrentPassword: input.CurrentPassword, NewPassword: input.NewPassword, EncryptedPasswordUpdate: &dto.NodeEncryptedPayload{},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := encryptLocalPasswordUpdate(tc.secrets, tc.id, tc.input)
			require.Error(t, err)
			require.Zero(t, got)
		})
	}
}

func TestExecuteCommand_UpdateMinerPassword_RejectsInvalidEnvelopeBeforeLookup(t *testing.T) {
	const id int64 = 41
	secrets := newPasswordTestSecrets(t)
	input := dto.UpdateMinerPasswordPayload{CurrentPassword: "example-current", NewPassword: "example-next"}
	envelope, err := encryptLocalPasswordUpdate(secrets, id, input)
	require.NoError(t, err)
	valid := envelope.LocalPasswordCiphertext
	local := func(ciphertext string) string { return fmt.Sprintf(`{"local_password_ciphertext":%q}`, ciphertext) }
	seal := func(plaintext string) string {
		ciphertext, err := secrets.Encrypt([]byte(plaintext))
		require.NoError(t, err)
		return local(ciphertext)
	}
	wrongKey, err := encrypt.NewService(&encrypt.Config{ServiceMasterKey: "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBA="})
	require.NoError(t, err)
	rawNode := string(encryptedPasswordUpdateMessage(t, id).Payload)
	for _, tc := range []struct {
		name    string
		raw     string
		id      int64
		secrets *encrypt.Service
	}{
		{"malformed", `{`, id, secrets},
		{"empty", `{}`, id, secrets},
		{"trailing data", local(valid) + ` {}`, id, secrets},
		{"plaintext", `{"current_password":"example-current","new_password":"example-next"}`, id, secrets},
		{"two routes", rawNode[:len(rawNode)-1] + fmt.Sprintf(`,"local_password_ciphertext":%q}`, valid), id, secrets},
		{"empty local", local(""), id, secrets},
		{"invalid ciphertext", local(input.CurrentPassword), id, secrets},
		{"missing key", local(valid), id, nil},
		{"wrong key", local(valid), id, wrongKey},
		{"wrong device", local(valid), id + 1, secrets},
		{"invalid decrypted data", seal(input.NewPassword), id, secrets},
		{"wrong purpose", seal(`{"purpose":"other","device_id":41,"current_password":"a","new_password":"b"}`), id, secrets},
		{"incomplete secret", seal(fmt.Sprintf(`{"purpose":%q,"device_id":41,"new_password":"b"}`, localPasswordUpdatePurpose)), id, secrets},
		{"empty node", `{"encrypted_password_update":{}}`, id, nil},
		{"invalid node format", `{"encrypted_password_update":{"algorithm":"example-current","ephemeral_pubkey":"YQ==","nonce":"YQ==","ciphertext":"YQ=="}}`, id, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// No miner lookup or device call is permitted.
			getter := commandMocks.NewMockCachedMinerGetter(gomock.NewController(t))
			svc := &ExecutionService{encryptService: tc.secrets, minerService: getter}
			orgID, _, err := svc.executeCommandOnDevice(t.Context(), commandtype.UpdateMinerPassword, queue.Message{
				OrgID: 8, DeviceID: tc.id, Payload: []byte(tc.raw),
			})
			require.EqualValues(t, 8, orgID)
			require.True(t, fleeterror.IsFailedPreconditionError(err))
			require.NotContains(t, err.Error(), input.CurrentPassword)
			require.NotContains(t, err.Error(), input.NewPassword)
		})
	}
}

func TestWorkerClearsPasswordCommandInputsAtFinalStatus(t *testing.T) {
	for _, tc := range []struct {
		name       string
		plaintext  bool
		wantStatus sqlc.QueueStatusEnum
		wantError  string
	}{
		{"encrypted command", false, sqlc.QueueStatusEnumSUCCESS, ""},
		// An earlier release queued plaintext inputs. This release does not run them.
		{"plaintext command from an earlier release", true, sqlc.QueueStatusEnumFAILED, "invalid encrypted password update"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			es, conn, keys, deviceID, identifier := setupPasswordCommandDevice(t, "antminer", true)
			ctx := t.Context()
			ctrl := gomock.NewController(t)
			input := dto.UpdateMinerPasswordPayload{CurrentPassword: "old-password", NewPassword: "new-password"}
			var payload any = input
			if tc.plaintext {
				// No miner lookup or device call is permitted.
				es.minerService = commandMocks.NewMockCachedMinerGetter(ctrl)
			} else {
				encrypted, err := encryptLocalPasswordUpdate(keys, deviceID, input)
				require.NoError(t, err)
				payload = encrypted
				wirePasswordCommandMocks(t, ctrl, es, deviceID, identifier, "antminer")
			}

			batch := id.GenerateID()
			kind := commandtype.UpdateMinerPassword
			q := sqlc.New(conn)
			user, err := q.CreateUser(ctx, sqlc.CreateUserParams{UserID: id.GenerateID(), Username: "command-owner", PasswordHash: "unused", CreatedAt: time.Now()})
			require.NoError(t, err)
			_, err = q.CreateCommandBatchLog(ctx, sqlc.CreateCommandBatchLogParams{
				Uuid: batch, Type: kind.String(), CreatedBy: user, CreatedAt: time.Now(), Status: sqlc.BatchStatusEnumPENDING,
				DevicesCount: 1, OrganizationID: sql.NullInt64{Int64: 1, Valid: true},
			})
			require.NoError(t, err)
			messages := queue.NewDatabaseMessageQueue(&queue.Config{MaxFailureRetries: 3}, conn)
			require.NoError(t, messages.Enqueue(ctx, batch, kind, []int64{deviceID}, payload))
			es.messageQueue = messages
			claimed, err := messages.Dequeue(ctx, 1)
			require.NoError(t, err)
			require.Len(t, claimed, 1)

			es.workerProcessCommand(ctx, claimed[0])

			rows, err := q.GetQueueMessagesByBatch(ctx, batch)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Equal(t, tc.wantStatus, rows[0].Status)
			require.Contains(t, rows[0].ErrorInfo.String, tc.wantError)
			require.Empty(t, rows[0].Payload.RawMessage)
		})
	}
}

type passwordUpdateTestNode struct {
	*minerIfaceMocks.MockMiner
	*minerIfaceMocks.MockMinerPasswordCredentialUpdater
}

func TestExecuteCommand_UpdateMinerPassword_OldNodeEnvelopeNeedsNoLocalKey(t *testing.T) {
	const id int64 = 19
	// This fixture uses the DTO that produced Node queue messages before local encryption.
	message := encryptedPasswordUpdateMessage(t, id)
	var oldPayload dto.UpdateMinerPasswordPayload
	require.NoError(t, json.Unmarshal(message.Payload, &oldPayload))

	ctrl := gomock.NewController(t)
	getter := commandMocks.NewMockCachedMinerGetter(ctrl)
	miner := minerIfaceMocks.NewMockMiner(ctrl)
	updater := minerIfaceMocks.NewMockMinerPasswordCredentialUpdater(ctrl)
	getter.EXPECT().GetMinerForCommand(gomock.Any(), id).Return(passwordUpdateTestNode{miner, updater}, nil)
	miner.EXPECT().GetOrgID().Return(int64(1))
	miner.EXPECT().GetSiteID().Return(int64(2))
	miner.EXPECT().GetID().Return(models.DeviceIdentifier("node-miner")).AnyTimes()
	updater.EXPECT().UpdateMinerPasswordWithCredentials(gomock.Any(), oldPayload).Return(nil, nil)
	getter.EXPECT().InvalidateMiner(models.DeviceIdentifier("node-miner"))

	// Missing Node credentials must never select the direct-device persistence path.
	svc := &ExecutionService{minerService: getter}
	_, _, err := svc.executeCommandOnDevice(t.Context(), commandtype.UpdateMinerPassword, message)
	require.True(t, fleeterror.IsFailedPreconditionError(err))
	require.ErrorContains(t, err, "empty encrypted credentials")
}

func TestExecuteCommand_UpdateMinerPassword_RejectsChangedRoute(t *testing.T) {
	const id int64 = 19
	secrets := newPasswordTestSecrets(t)
	for _, nodeEnvelope := range []bool{false, true} {
		t.Run(fmt.Sprintf("node envelope %t", nodeEnvelope), func(t *testing.T) {
			ctrl := gomock.NewController(t)
			getter := commandMocks.NewMockCachedMinerGetter(ctrl)
			miner := minerIfaceMocks.NewMockMiner(ctrl)
			miner.EXPECT().GetOrgID().Return(int64(1))
			miner.EXPECT().GetSiteID().Return(int64(2))
			var message queue.Message
			if nodeEnvelope {
				message = encryptedPasswordUpdateMessage(t, id)
				getter.EXPECT().GetMinerForCommand(gomock.Any(), id).Return(miner, nil)
			} else {
				message = passwordUpdateMessage(t, secrets, id)
				node := passwordUpdateTestNode{miner, minerIfaceMocks.NewMockMinerPasswordCredentialUpdater(ctrl)}
				getter.EXPECT().GetMinerForPasswordUpdate(gomock.Any(), id, "old-password").Return(node, nil)
			}
			svc := &ExecutionService{encryptService: secrets, minerService: getter}
			_, _, err := svc.executeCommandOnDevice(t.Context(), commandtype.UpdateMinerPassword, message)
			require.True(t, fleeterror.IsFailedPreconditionError(err))
			require.ErrorContains(t, err, "does not match the device route")
		})
	}
}
