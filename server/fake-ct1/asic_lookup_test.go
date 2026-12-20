package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"connectrpc.com/connect"
	mdk "github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2"
	"github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2/mdkv2connect"
)

func TestASICSnapshotAcceptsMACCase(t *testing.T) {
	srv, state := newConnectTestServer(t)
	board := state.eachBoard()[0]
	client := mdkv2connect.NewHashboardServiceClient(http.DefaultClient, srv.URL)
	for _, identifier := range []string{board.MAC, strings.ToLower(board.MAC), board.Serial} {
		t.Run(identifier, func(t *testing.T) {
			response, err := http.Get(srv.URL + "/api/v2/hashboards/" + identifier + "/asics")
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			if response.StatusCode != http.StatusOK {
				t.Fatalf("REST status = %d", response.StatusCode)
			}
			var snapshot struct {
				ASICs []json.RawMessage `json:"asics"`
			}
			if err := json.NewDecoder(response.Body).Decode(&snapshot); err != nil {
				t.Fatal(err)
			}
			if len(snapshot.ASICs) != state.Config.AsicsPerBoard {
				t.Fatalf("REST returned %d ASICs", len(snapshot.ASICs))
			}
			result, err := client.GetHashboardASICs(t.Context(), connect.NewRequest(&mdk.GetHashboardASICsRequest{Identifier: identifier}))
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Msg.Asics) != state.Config.AsicsPerBoard {
				t.Fatalf("Connect returned %d ASICs", len(result.Msg.Asics))
			}
		})
	}
}
