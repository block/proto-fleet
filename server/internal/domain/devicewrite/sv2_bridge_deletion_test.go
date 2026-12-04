package devicewrite_test

import (
	"testing"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/devicewrite"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	"github.com/block/proto-fleet/server/internal/infrastructure/id"
	"github.com/block/proto-fleet/server/internal/testutil"
	"github.com/stretchr/testify/require"
)

func TestPrepareDeletionRejectsSV2BridgedDeviceUntilReplacedOrCleared(t *testing.T) {
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	ctx := t.Context()
	user := database.CreateSuperAdminUser()
	orgID := user.OrganizationID

	setupBridgedDevice := func(t *testing.T, state string) (int64, string, string, string) {
		t.Helper()
		dev := database.CreateDevice(orgID, "antminer")
		configID := id.GenerateID()
		revID := id.GenerateID()
		opID := id.GenerateID()
		_, err := database.DB.ExecContext(ctx, `INSERT INTO pool_configuration(configuration_id,organization_id,name) VALUES($1,$2,$3)`, configID, orgID, "SV2 "+configID)
		require.NoError(t, err)
		_, err = database.DB.ExecContext(ctx, `INSERT INTO pool_configuration_revision(revision_id,organization_id,configuration_id,number,slots) VALUES($1,$2,$3,1,'[{"id":"slot","url":"stratum2+tcp://pool.example:3333/9auqWEzQDVyd2oe1JVGFLMLHZtCo2FFqZwtKA5gd9xbuEu7PH72","username":"worker","worker_template":"","has_password":false,"password_ciphertext":"encrypted"}]')`, revID, orgID, configID)
		require.NoError(t, err)
		_, err = database.DB.ExecContext(ctx, `INSERT INTO pool_configuration_operation(operation_id,organization_id,configuration_id,revision_id,actor_id,kind) VALUES($1,$2,$3,$4,$5,'apply')`, opID, orgID, configID, revID, user.DatabaseID)
		require.NoError(t, err)
		_, err = database.DB.ExecContext(ctx, `INSERT INTO pool_configuration_assignment(organization_id,target_kind,target_id,device_id,configuration_id,revision_id,version,operation_id) VALUES($1,'device',$2,$2,$3,$4,1,$5)`, orgID, dev.DatabaseID, configID, revID, opID)
		require.NoError(t, err)
		_, err = database.DB.ExecContext(ctx, `INSERT INTO pool_configuration_operation_target(organization_id,operation_id,target_kind,target_id,assignment_version,state,reviewed_binding) VALUES($1,$2,'device',$3,1,$4,'{"sv2_bridge":true}')`, orgID, opID, dev.DatabaseID, state)
		require.NoError(t, err)
		return dev.DatabaseID, dev.ID, configID, revID
	}

	tryPrepare := func(identifier string) error {
		return db.WithTransactionNoResult(ctx, database.DB, func(q sqlc.Querier) error {
			return devicewrite.PrepareDeletion(ctx, q, orgID, []string{identifier})
		})
	}

	t.Run("pending bridged apply blocks unpair", func(t *testing.T) {
		_, identifier, _, _ := setupBridgedDevice(t, "pending")
		err := tryPrepare(identifier)
		require.True(t, fleeterror.IsFailedPreconditionError(err))
		require.ErrorContains(t, err, "Stratum V2 translation bridge")
	})

	t.Run("verified bridged apply blocks unpair until replaced by confirmed non-bridged apply", func(t *testing.T) {
		deviceID, identifier, configID, revID := setupBridgedDevice(t, "verified")
		err := tryPrepare(identifier)
		require.True(t, fleeterror.IsFailedPreconditionError(err))
		require.ErrorContains(t, err, "Stratum V2 translation bridge")

		// A strictly newer confirmed non-bridged apply releases the bridge dependency.
		op2 := id.GenerateID()
		_, err = database.DB.ExecContext(ctx, `INSERT INTO pool_configuration_operation(operation_id,organization_id,configuration_id,revision_id,actor_id,kind) VALUES($1,$2,$3,$4,$5,'apply')`, op2, orgID, configID, revID, user.DatabaseID)
		require.NoError(t, err)
		_, err = database.DB.ExecContext(ctx, `INSERT INTO pool_configuration_operation_target(organization_id,operation_id,target_kind,target_id,assignment_version,state,reviewed_binding) VALUES($1,$2,'device',$3,2,'verified','{"sv2_bridge":false}')`, orgID, op2, deviceID)
		require.NoError(t, err)

		require.NoError(t, tryPrepare(identifier))
	})

	t.Run("verified bridged apply allows unpair after completed clear", func(t *testing.T) {
		deviceID, identifier, configID, revID := setupBridgedDevice(t, "verified")
		err := tryPrepare(identifier)
		require.True(t, fleeterror.IsFailedPreconditionError(err))

		clearOp := id.GenerateID()
		_, err = database.DB.ExecContext(ctx, `INSERT INTO pool_configuration_operation(operation_id,organization_id,configuration_id,revision_id,actor_id,kind) VALUES($1,$2,$3,$4,$5,'clear')`, clearOp, orgID, configID, revID, user.DatabaseID)
		require.NoError(t, err)
		_, err = database.DB.ExecContext(ctx, `INSERT INTO pool_configuration_operation_target(organization_id,operation_id,target_kind,target_id,assignment_version,state,reviewed_binding) VALUES($1,$2,'device',$3,2,'completed','{"sv2_bridge":true}')`, orgID, clearOp, deviceID)
		require.NoError(t, err)

		require.NoError(t, tryPrepare(identifier))
	})
}
