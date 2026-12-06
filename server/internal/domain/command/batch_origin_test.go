package command

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/block/proto-fleet/server/internal/domain/session"
)

func TestBatchOrigin(t *testing.T) {
	cases := []struct {
		name           string
		info           session.Info
		wantKind       string
		wantIdentifier string
	}{
		{"session with a database ID", session.Info{AuthMethod: session.AuthMethodSession, SessionDatabaseID: 7}, "session", "7"},
		{"session without a database ID", session.Info{AuthMethod: session.AuthMethodSession}, "session", ""},
		{"API key", session.Info{AuthMethod: session.AuthMethodAPIKey, APIKeyID: "key-77"}, "api_key", "key-77"},
		{"scheduler with a schedule ID", session.Info{Actor: session.ActorScheduler, Source: session.Source{ScheduleID: 12}}, "internal", "scheduler:12"},
		{"scheduler without a schedule ID", session.Info{Actor: session.ActorScheduler}, "internal", "scheduler"},
		{"curtailment actor", session.Info{Actor: session.ActorCurtailment}, "internal", "curtailment"},
		{"rollout enforcement actor", session.Info{Actor: session.ActorRolloutEnforcement}, "internal", "rollout_enforcement"},
		{"internal actor wins over the auth method", session.Info{Actor: session.ActorCurtailment, AuthMethod: session.AuthMethodAPIKey, APIKeyID: "key-77"}, "internal", "curtailment"},
		{"unknown auth method", session.Info{}, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// SessionID holds the cookie token. No caller may record it.
			tc.info.SessionID = "cookie-token"
			kind, identifier := batchOrigin(&tc.info)
			assert.Equal(t, tc.wantKind, kind)
			assert.Equal(t, tc.wantIdentifier, identifier)
		})
	}
}
