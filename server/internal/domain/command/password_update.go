package command

import (
	"bytes"
	"encoding/json"

	"buf.build/go/protovalidate"

	gatewaypb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/miner/dto"
	"github.com/block/proto-fleet/server/internal/infrastructure/encrypt"
)

type localPasswordUpdateEnvelope struct {
	LocalPasswordCiphertext string `json:"local_password_ciphertext"`
}

const localPasswordUpdatePurpose = "proto-fleet/local-password-update/v1" //nolint:gosec // This identifies the payload format, not a credential.

type localPasswordUpdateSecret struct {
	Purpose         string `json:"purpose"`
	DeviceID        int64  `json:"device_id"`
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

func encryptLocalPasswordUpdate(secrets *encrypt.Service, deviceID int64, payload dto.UpdateMinerPasswordPayload) (localPasswordUpdateEnvelope, error) {
	if secrets == nil {
		return localPasswordUpdateEnvelope{}, fleeterror.NewInternalError("local password update encryption is not configured")
	}
	if deviceID <= 0 || payload.EncryptedPasswordUpdate != nil || payload.CurrentPassword == "" || payload.NewPassword == "" {
		return localPasswordUpdateEnvelope{}, fleeterror.NewFailedPreconditionError("invalid local password update")
	}
	plaintext, err := json.Marshal(localPasswordUpdateSecret{
		Purpose: localPasswordUpdatePurpose, DeviceID: deviceID,
		CurrentPassword: payload.CurrentPassword, NewPassword: payload.NewPassword,
	})
	if err != nil {
		return localPasswordUpdateEnvelope{}, fleeterror.NewInternalError("cannot encode local password update")
	}
	defer clear(plaintext)
	ciphertext, err := secrets.Encrypt(plaintext)
	if err != nil {
		return localPasswordUpdateEnvelope{}, fleeterror.NewInternalError("cannot encrypt local password update")
	}
	return localPasswordUpdateEnvelope{LocalPasswordCiphertext: ciphertext}, nil
}

func openPasswordUpdate(secrets *encrypt.Service, deviceID int64, raw []byte) (dto.UpdateMinerPasswordPayload, bool) {
	var local string
	var node json.RawMessage
	if deviceID <= 0 || !readPasswordFields(raw, 1, map[string]any{
		"local_password_ciphertext": &local,
		"encrypted_password_update": &node,
	}) {
		return dto.UpdateMinerPasswordPayload{}, false
	}
	if node != nil {
		// Only the recipient can authenticate the ciphertext. Check its wire format here.
		var envelope gatewaypb.NodeEncryptedPayload
		if !readPasswordFields(node, 4, map[string]any{
			"algorithm":        &envelope.Algorithm,
			"ephemeral_pubkey": &envelope.EphemeralPubkey,
			"nonce":            &envelope.Nonce,
			"ciphertext":       &envelope.Ciphertext,
		}) || protovalidate.Validate(&envelope) != nil {
			return dto.UpdateMinerPasswordPayload{}, false
		}
		return dto.UpdateMinerPasswordPayload{EncryptedPasswordUpdate: protoNodeEncryptedPayloadToDTO(&envelope)}, true
	}
	if secrets == nil || local == "" {
		return dto.UpdateMinerPasswordPayload{}, false
	}
	plaintext, err := secrets.Decrypt(local)
	if err != nil {
		return dto.UpdateMinerPasswordPayload{}, false
	}
	defer clear(plaintext)
	var secret localPasswordUpdateSecret
	if !readPasswordFields(plaintext, 4, map[string]any{
		"purpose":          &secret.Purpose,
		"device_id":        &secret.DeviceID,
		"current_password": &secret.CurrentPassword,
		"new_password":     &secret.NewPassword,
	}) {
		return dto.UpdateMinerPasswordPayload{}, false
	}
	if secret.Purpose != localPasswordUpdatePurpose || secret.DeviceID != deviceID || secret.CurrentPassword == "" || secret.NewPassword == "" {
		return dto.UpdateMinerPasswordPayload{}, false
	}
	return dto.UpdateMinerPasswordPayload{CurrentPassword: secret.CurrentPassword, NewPassword: secret.NewPassword}, true
}

// Require exactly count known fields. Do not ignore extra fields or let duplicate keys replace a value.
func readPasswordFields(raw []byte, count int, fields map[string]any) bool {
	if !json.Valid(raw) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	start, _ := d.Token()
	if start != json.Delim('{') {
		return false
	}
	for d.More() {
		key, _ := d.Token()
		name, ok := key.(string)
		if count == 0 || !ok || fields[name] == nil || d.Decode(fields[name]) != nil {
			return false
		}
		delete(fields, name)
		count--
	}
	return count == 0
}
