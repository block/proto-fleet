package stratum

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	netUrl "net/url"
	"os"
	"strings"

	"github.com/block/proto-fleet/server/internal/infrastructure/pooldial"
	"github.com/block/proto-fleet/server/internal/infrastructure/secrets"
)

const (
	stratumPrefix = "stratum+"
	stratumPort   = "3333"
)

type rpcRequest struct {
	ID     int    `json:"id"`
	Method string `json:"method"`
	Params []any  `json:"params"`
}

type rpcResponse struct {
	ID     any    `json:"id"`
	Method string `json:"method"`
	Result any    `json:"result"`
	Error  any    `json:"error"`
}

var (
	ErrProtocol      = errors.New("invalid Stratum V1 handshake")
	ErrAuthorization = errors.New("pool rejected authorization")
)

// Authenticate subscribes and authorizes one worker under a single deadline.
func Authenticate(ctx context.Context, url string, username string, password *secrets.Text) (bool, error) {
	protocol, address, err := parseStratumURL(url)
	if err != nil {
		return false, err
	}
	conn, err := pooldial.DialContext(ctx, protocol, address)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return false, fmt.Errorf("set pool deadline: %w", err)
		}
	}

	// Limit the entire exchange, including notifications and incomplete JSON.
	decoder := json.NewDecoder(io.LimitReader(conn, 1<<20))
	encoder := json.NewEncoder(conn)
	sub, err := call(encoder, decoder, rpcRequest{ID: 1, Method: "mining.subscribe", Params: []any{}})
	if err != nil {
		return false, err
	}
	if sub.Error != nil || !validSubscription(sub.Result) {
		return false, ErrProtocol
	}

	auth := AuthRequest{Username: username, Password: password}
	reply, err := call(encoder, decoder, rpcRequest{ID: 2, Method: auth.Method(), Params: auth.MarshalParams()})
	if err != nil {
		return false, err
	}
	if reply.Error != nil {
		// A pool can echo credentials in its error.
		return false, ErrAuthorization
	}
	authorized, ok := reply.Result.(bool)
	if !ok {
		return false, ErrProtocol
	}
	return authorized, nil
}

func validSubscription(result any) bool {
	fields, ok := result.([]any)
	if !ok || len(fields) < 3 {
		return false
	}
	_, subscriptionsOK := fields[0].([]any)
	_, extranonce1OK := fields[1].(string)
	extranonce2Size, sizeOK := fields[2].(float64)
	return subscriptionsOK && extranonce1OK && sizeOK &&
		extranonce2Size >= 0 && math.Trunc(extranonce2Size) == extranonce2Size
}

func call(encoder *json.Encoder, decoder *json.Decoder, request rpcRequest) (rpcResponse, error) {
	if err := encoder.Encode(request); err != nil {
		return rpcResponse{}, fmt.Errorf("send %s: %w", request.Method, err)
	}
	for {
		// Ignore notifications, server requests and replies to other calls.
		// Decode into a fresh value so missing fields cannot reuse a prior result.
		var reply rpcResponse
		if err := decoder.Decode(&reply); err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) {
				return rpcResponse{}, os.ErrDeadlineExceeded
			}
			return rpcResponse{}, ErrProtocol
		}
		if reply.Method == "" && reply.ID == float64(request.ID) {
			return reply, nil
		}
	}
}

// Returns protocol, address and error
// protocol is minus "stratum+" for the net package.
func parseStratumURL(url string) (string, string, error) {
	parsedURL, err := netUrl.Parse(url)
	if err != nil {
		return "", "", fmt.Errorf("unable to parse provided url: %v", err)
	}

	protocol, _ := strings.CutPrefix(parsedURL.Scheme, stratumPrefix)
	port := parsedURL.Port()
	if port == "" {
		port = stratumPort
	}
	return protocol, net.JoinHostPort(parsedURL.Hostname(), port), nil
}
