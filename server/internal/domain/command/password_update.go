package command

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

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
	LocalPasswordCiphertext *string                   `json:"local_password_ciphertext,omitempty"`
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
	return passwordQueuePayload{LocalPasswordCiphertext: &ciphertext}, nil
}

func openPasswordUpdate(secrets *encrypt.Service, deviceID int64, raw []byte) (dto.UpdateMinerPasswordPayload, bool) {
	var queued passwordQueuePayload
	if deviceID <= 0 || !decodeStrictJSON(raw, &queued) ||
		(queued.LocalPasswordCiphertext == nil) == (queued.EncryptedPasswordUpdate == nil) {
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
	if secrets == nil || *queued.LocalPasswordCiphertext == "" {
		return dto.UpdateMinerPasswordPayload{}, false
	}
	plaintext, err := secrets.Decrypt(*queued.LocalPasswordCiphertext)
	if err != nil {
		return dto.UpdateMinerPasswordPayload{}, false
	}
	defer clear(plaintext)
	var secret localPasswordUpdateSecret
	if !decodeStrictJSON(plaintext, &secret) {
		return dto.UpdateMinerPasswordPayload{}, false
	}
	if secret.Purpose != localPasswordUpdatePurpose || secret.DeviceID != deviceID || secret.CurrentPassword == "" || secret.NewPassword == "" {
		return dto.UpdateMinerPasswordPayload{}, false
	}
	return dto.UpdateMinerPasswordPayload{CurrentPassword: secret.CurrentPassword, NewPassword: secret.NewPassword}, true
}

// decodeStrictJSON reads one JSON object into v. It rejects trailing data,
// unknown members, null members, and repeated keys, so that no member is
// ignored or replaced. A member that v does not get is thus absent from raw.
func decodeStrictJSON(raw []byte, v any) bool {
	if !json.Valid(raw) || !hasDistinctJSONMembers(raw) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(v) == nil
}

// hasDistinctJSONMembers checks an object and the objects in it. The key
// comparison ignores case because encoding/json ignores case when it matches
// a key to a struct field.
func hasDistinctJSONMembers(object []byte) bool {
	d := json.NewDecoder(bytes.NewReader(object))
	if start, _ := d.Token(); start != json.Delim('{') {
		return false
	}
	var keys []string
	for d.More() {
		token, _ := d.Token()
		key, _ := token.(string)
		var value json.RawMessage
		if slices.ContainsFunc(keys, func(seen string) bool { return strings.EqualFold(seen, key) }) ||
			d.Decode(&value) != nil || string(value) == "null" ||
			(value[0] == '{' && !hasDistinctJSONMembers(value)) {
			return false
		}
		keys = append(keys, key)
	}
	return true
}
