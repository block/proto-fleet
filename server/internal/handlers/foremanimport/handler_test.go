package foremanimport

import (
	"testing"

	"github.com/stretchr/testify/assert"

	pb "github.com/block/proto-fleet/server/generated/grpc/foremanimport/v1"
)

func TestValidateCredentials(t *testing.T) {
	tests := map[string]struct {
		credentials *pb.ForemanCredentials
		valid       bool
	}{
		"API key and client ID":       {&pb.ForemanCredentials{ApiKey: "key", ClientId: "47082"}, true},
		"API key only: all clients":   {&pb.ForemanCredentials{ApiKey: "key"}, true},
		"no credentials":              {nil, false},
		"no API key":                  {&pb.ForemanCredentials{ClientId: "47082"}, false},
		"client ID is not a number":   {&pb.ForemanCredentials{ApiKey: "key", ClientId: "abc"}, false},
		"client ID is a request path": {&pb.ForemanCredentials{ApiKey: "key", ClientId: "1/../2"}, false},
		"client ID has a sign":        {&pb.ForemanCredentials{ApiKey: "key", ClientId: "+5"}, false},
		"client ID is zero":           {&pb.ForemanCredentials{ApiKey: "key", ClientId: "0"}, false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			// Act
			err := validateCredentials(tt.credentials)

			// Assert
			if tt.valid {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}
