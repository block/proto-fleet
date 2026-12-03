package gateway_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	"github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1/fleetnodegatewayv1connect"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/apikey"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/auth"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/control"
	"github.com/block/proto-fleet/server/internal/domain/fleetnode/enrollment"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	"github.com/block/proto-fleet/server/internal/handlers/fleetnode/gateway"
	"github.com/block/proto-fleet/server/internal/handlers/interceptors"
	dbinfra "github.com/block/proto-fleet/server/internal/infrastructure/db"
	"github.com/block/proto-fleet/server/internal/testutil"
)

func TestNodeRevocationRejectsExistingCredentials(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	for _, mode := range []string{"key only", "already revoked key", "full node", "concurrent key revocation", "concurrent challenge", "concurrent issuance"} {
		t.Run(mode, func(t *testing.T) {
			db := testutil.GetTestDB(t)
			_, err := db.ExecContext(t.Context(), `INSERT INTO organization (id, org_id, name) VALUES (1, 'test-org', 'Test Org')`)
			require.NoError(t, err)
			_, err = db.ExecContext(t.Context(), `INSERT INTO "user" (id, user_id, username, password_hash) VALUES (1, 'test-user', 'op', 'dummy')`)
			require.NoError(t, err)

			registry := control.NewRegistry()
			keys := apikey.NewService(sqlstores.NewSQLApiKeyStore(db), nil)
			keys.WithControlStreamInvalidator(registry.RevokeSession)
			store := sqlstores.NewSQLFleetNodeEnrollmentStore(db)
			enroll := enrollment.NewService(store, keys, sqlstores.NewSQLTransactor(db), nil)
			enroll.WithControlStreamInvalidator(registry.RevokeSession)
			authStore := sqlstores.NewSQLFleetNodeAuthStore(db)
			nodeAuth := auth.NewService(authStore, store, keys)

			pub, priv, err := ed25519.GenerateKey(rand.Reader)
			require.NoError(t, err)
			code, pending, _, err := enroll.CreateCodeWithEnrollmentID(t.Context(), 1, 1, time.Hour)
			require.NoError(t, err)
			node, _, err := enroll.RegisterFleetNode(t.Context(), code, "node", pub, []byte("01234567890123456789012345678901"))
			require.NoError(t, err)
			key, _, err := enroll.ConfirmExpected(t.Context(), node.ID, 1, pending, 1)
			require.NoError(t, err)
			keyInfo, err := keys.Validate(t.Context(), key)
			require.NoError(t, err)

			mux := http.NewServeMux()
			mux.Handle(fleetnodegatewayv1connect.NewFleetNodeGatewayServiceHandler(
				gateway.NewHandler(enroll, nodeAuth, nil, registry, nil),
				connect.WithInterceptors(interceptors.NewErrorMappingInterceptor(),
					interceptors.NewFleetNodeAuthInterceptor(nodeAuth, interceptors.FleetNodeAuthenticatedProcedures))))
			srv := testutil.NewH2CServer(t, mux)
			client := fleetnodegatewayv1connect.NewFleetNodeGatewayServiceClient(testutil.NewH2CClient(), srv.URL, connect.WithGRPC())

			begin := func() (*connect.Response[pb.BeginAuthHandshakeResponse], error) {
				return client.BeginAuthHandshake(t.Context(), connect.NewRequest(&pb.BeginAuthHandshakeRequest{
					ApiKey: key, IdentityPubkey: pub,
				}))
			}
			complete := func(challenge []byte) (*connect.Response[pb.CompleteAuthHandshakeResponse], error) {
				return client.CompleteAuthHandshake(t.Context(), connect.NewRequest(&pb.CompleteAuthHandshakeRequest{
					Challenge: challenge, Signature: ed25519.Sign(priv, challenge),
				}))
			}
			challenge, err := begin()
			require.NoError(t, err)
			if mode == "concurrent key revocation" || mode == "concurrent challenge" {
				tx, err := db.BeginTx(t.Context(), nil)
				require.NoError(t, err)
				defer func() { _ = tx.Rollback() }()
				var revokerPID int
				require.NoError(t, tx.QueryRowContext(t.Context(), "SELECT pg_backend_pid()").Scan(&revokerPID))
				_, err = tx.ExecContext(t.Context(), "UPDATE api_key SET revoked_at = now() WHERE id = $1", keyInfo.ID)
				require.NoError(t, err)

				result := make(chan error, 1)
				go func() {
					var err error
					if mode == "concurrent challenge" {
						_, err = begin()
					} else {
						_, err = complete(challenge.Msg.GetChallenge())
					}
					result <- err
				}()
				waitForCredentialWriteLock(t, db, revokerPID)
				require.NoError(t, tx.Commit())
				select {
				case err := <-result:
					require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
				case <-time.After(5 * time.Second):
					t.Fatal("handshake must finish after key revocation commits")
				}
				return
			}
			if mode == "concurrent issuance" {
				tx, err := db.BeginTx(t.Context(), nil)
				require.NoError(t, err)
				defer func() { _ = tx.Rollback() }()
				var issuerPID int
				require.NoError(t, tx.QueryRowContext(t.Context(), "SELECT pg_backend_pid()").Scan(&issuerPID))
				txCtx := dbinfra.WithTxQueries(t.Context(), sqlc.New(tx))
				require.NoError(t, authStore.UpsertSession(txCtx, auth.SessionFingerprint("concurrent-token"), node.ID, time.Now().Add(time.Hour)))

				result := make(chan error, 1)
				go func() {
					result <- keys.Revoke(t.Context(), keyInfo.KeyID, 1, "operator", "op")
				}()
				waitForCredentialWriteLock(t, db, issuerPID)
				require.NoError(t, tx.Commit())
				select {
				case err := <-result:
					require.NoError(t, err)
				case <-time.After(5 * time.Second):
					t.Fatal("revocation must finish after session issuance commits")
				}
				requireNoStoredCredentials(t, db, node.ID)
				return
			}
			session, err := complete(challenge.Msg.GetChallenge())
			require.NoError(t, err)
			token := session.Msg.GetSessionToken()
			openStream := func(ctx context.Context) (*connect.BidiStreamForClient[pb.ControlStreamRequest, pb.ControlStreamResponse], *pb.ControlStreamResponse, error) {
				stream := client.ControlStream(ctx)
				stream.RequestHeader().Set("Authorization", "Bearer "+token)
				err := stream.Send(controlHello(pb.CommandProtocolVersion_COMMAND_PROTOCOL_VERSION_V6))
				if err != nil && !errors.Is(err, io.EOF) {
					return stream, nil, fmt.Errorf("send control hello: %w", err)
				}
				msg, err := stream.Receive()
				if err != nil {
					return stream, nil, fmt.Errorf("receive control response: %w", err)
				}
				return stream, msg, nil
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			stream, accepted, err := openStream(ctx)
			require.NoError(t, err)
			require.NotNil(t, accepted.GetAccepted())
			if mode == "already revoked key" {
				// An earlier server could revoke the key without deleting the session.
				_, err := db.ExecContext(t.Context(), "UPDATE api_key SET revoked_at = now() WHERE id = $1", keyInfo.ID)
				require.NoError(t, err)
				_, _, err = openStream(ctx)
				require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err), "stored token for a revoked key")
				err = keys.Revoke(t.Context(), keyInfo.KeyID, 1, "operator", "op")
				require.True(t, fleeterror.IsNotFoundError(err), "repeat revocation: %v", err)
				requireNoStoredCredentials(t, db, node.ID)
				_, err = stream.Receive()
				require.ErrorIs(t, err, io.EOF, "repeat revocation must close the established control stream")
				require.NoError(t, ctx.Err(), "the server must close the stream before the client deadline")
				return
			}
			pendingChallenge, err := begin()
			require.NoError(t, err)

			if mode != "full node" {
				require.NoError(t, keys.Revoke(t.Context(), keyInfo.KeyID, 1, "operator", "op"))
				requireNoStoredCredentials(t, db, node.ID)
			} else {
				require.NoError(t, enroll.RevokeFleetNode(t.Context(), node.ID, 1))
			}

			_, connected := registry.ConnectedSince(node.ID)
			require.False(t, connected, "revocation must remove the established control stream")

			_, err = begin()
			require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err), "old key")
			_, err = nodeAuth.ResolveSession(t.Context(), token)
			var authErr fleeterror.FleetError
			require.ErrorAs(t, err, &authErr)
			require.Equal(t, connect.CodeUnauthenticated, authErr.GRPCCode)
			_, _, err = openStream(ctx)
			require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err), "old token")
			_, err = complete(pendingChallenge.Msg.GetChallenge())
			require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err), "pending challenge")
			_, err = stream.Receive()
			require.ErrorIs(t, err, io.EOF, "established control stream")
			require.NoError(t, ctx.Err(), "the server must close the stream before the client deadline")
		})
	}
}

func waitForCredentialWriteLock(t *testing.T, db *sql.DB, blockerPID int) {
	t.Helper()
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		var waiting bool
		err := db.QueryRowContext(t.Context(), `
			SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid)))
		`, blockerPID).Scan(&waiting)
		require.NoError(c, err)
		require.True(c, waiting, "the credential write must wait for the other transaction")
	}, 5*time.Second, 10*time.Millisecond)
}

func requireNoStoredCredentials(t *testing.T, db *sql.DB, nodeID int64) {
	t.Helper()
	var session, challenge bool
	err := db.QueryRowContext(t.Context(), `
		SELECT EXISTS (SELECT 1 FROM fleet_node_session WHERE fleet_node_id = $1),
		       EXISTS (SELECT 1 FROM fleet_node_auth_challenge WHERE fleet_node_id = $1)
	`, nodeID).Scan(&session, &challenge)
	require.NoError(t, err)
	require.False(t, session, "the session must be removed")
	require.False(t, challenge, "the challenge must be removed")
}
