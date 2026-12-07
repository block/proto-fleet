package command

import (
	"encoding/json"

	"buf.build/go/protovalidate"

	gatewaypb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/miner/dto"
	"github.com/block/proto-fleet/server/internal/infrastructure/encrypt"
)

// passwordQueuePayload is the queue payload of a password command. It has
// exactly one member: the ciphertext for a direct device, or the envelope
// for a Fleet Node.
type passwordQueuePayload struct {
	LocalPasswordCiphertext string                    `json:"local_password_ciphertext,omitempty"`
	EncryptedPasswordUpdate *dto.NodeEncryptedPayload `json:"encrypted_password_update,omitempty"`
}

const localPasswordUpdatePurpose = "proto-fleet/local-password-update/v1" //nolint:gosec // This identifies the payload format, not a credential.

type localPasswordUpdateSecret struct {
	Purpose         string `json:"purpose"`
	DeviceID        int64  `json:"device_id"`
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

func encryptLocalPasswordUpdate(secrets *encrypt.Service, deviceID int64, payload dto.UpdateMinerPasswordPayload) (passwordQueuePayload, error) {
	if secrets == nil {
		return passwordQueuePayload{}, fleeterror.NewInternalError("local password update encryption is not configured")
	}
	if deviceID <= 0 || payload.EncryptedPasswordUpdate != nil || payload.CurrentPassword == "" || payload.NewPassword == "" {
		return passwordQueuePayload{}, fleeterror.NewFailedPreconditionError("invalid local password update")
	}
	plaintext, err := json.Marshal(localPasswordUpdateSecret{
		Purpose: localPasswordUpdatePurpose, DeviceID: deviceID,
		CurrentPassword: payload.CurrentPassword, NewPassword: payload.NewPassword,
	})
	if err != nil {
		return passwordQueuePayload{}, fleeterror.NewInternalError("cannot encode local password update")
	}
	defer clear(plaintext)
	ciphertext, err := secrets.Encrypt(plaintext)
	if err != nil {
		return passwordQueuePayload{}, fleeterror.NewInternalError("cannot encrypt local password update")
	}
	return passwordQueuePayload{LocalPasswordCiphertext: ciphertext}, nil
}

func openPasswordUpdate(secrets *encrypt.Service, deviceID int64, raw []byte) (dto.UpdateMinerPasswordPayload, bool) {
	var queued passwordQueuePayload
	if deviceID <= 0 || json.Unmarshal(raw, &queued) != nil ||
		(queued.LocalPasswordCiphertext == "") == (queued.EncryptedPasswordUpdate == nil) {
		return dto.UpdateMinerPasswordPayload{}, false
	}
	if node := queued.EncryptedPasswordUpdate; node != nil {
		// Only the recipient can authenticate the ciphertext. Check its wire format here.
		if protovalidate.Validate(&gatewaypb.NodeEncryptedPayload{
			Algorithm: node.Algorithm, EphemeralPubkey: node.EphemeralPubkey, Nonce: node.Nonce, Ciphertext: node.Ciphertext,
		}) != nil {
			return dto.UpdateMinerPasswordPayload{}, false
		}
		return dto.UpdateMinerPasswordPayload{EncryptedPasswordUpdate: node}, true
	}
	if secrets == nil {
		return dto.UpdateMinerPasswordPayload{}, false
	}
	plaintext, err := secrets.Decrypt(queued.LocalPasswordCiphertext)
	if err != nil {
		return dto.UpdateMinerPasswordPayload{}, false
	}
	defer clear(plaintext)
	var secret localPasswordUpdateSecret
	if json.Unmarshal(plaintext, &secret) != nil {
		return dto.UpdateMinerPasswordPayload{}, false
	}
	if secret.Purpose != localPasswordUpdatePurpose || secret.DeviceID != deviceID || secret.CurrentPassword == "" || secret.NewPassword == "" {
		return dto.UpdateMinerPasswordPayload{}, false
	}
	return dto.UpdateMinerPasswordPayload{CurrentPassword: secret.CurrentPassword, NewPassword: secret.NewPassword}, true
}
