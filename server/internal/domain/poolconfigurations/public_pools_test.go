package poolconfigurations

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPublicPoolURL(t *testing.T) {
	for _, test := range []struct{ input, want string }{
		{"stratum+tcp://pool.example:3333", "stratum+tcp://pool.example:3333"},
		{"stratum+tcp://login:secret@pool.example:3333/path?token=secret#secret", "stratum+tcp://pool.example:3333"},
		{"login:secret@pool.example:3333", "pool.example:3333"},
		{"pool.example:3333", "pool.example:3333"},
		{"stratum+tcp://bad%secret", ""},
	} {
		t.Run(test.input, func(t *testing.T) { require.Equal(t, test.want, PublicPoolURL(test.input)) })
	}
}
