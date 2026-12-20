package poolconfigurations

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPublicPoolURL(t *testing.T) {
	const key = "79be667ef9dcbbac55a06295ce870b07029bfcdb2dce28d959f2815b16f81798"
	for _, test := range []struct{ input, want string }{
		{"stratum+tcp://pool.example:3333", "stratum+tcp://pool.example:3333"},
		{"stratum+tcp://login:secret@pool.example:3333/path?token=secret#secret", "stratum+tcp://pool.example:3333"},
		{"login:secret@pool.example:3333", "pool.example:3333"},
		{"pool.example:3333", "pool.example:3333"},
		{"stratum+tcp://bad%secret", ""},
		{"stratum2+tcp://pool.example:3336/" + key, "stratum2+tcp://pool.example:3336/" + key},
		{"stratum2+tcp://login:secret@pool.example:3336/" + key + "?secret=x#secret", "stratum2+tcp://pool.example:3336/" + key},
		{"stratum2+tcp://pool.example:3336/private-path", "stratum2+tcp://pool.example:3336"},
	} {
		t.Run(test.input, func(t *testing.T) { require.Equal(t, test.want, PublicPoolURL(test.input)) })
	}
}
