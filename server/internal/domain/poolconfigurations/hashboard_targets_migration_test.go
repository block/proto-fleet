package poolconfigurations

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/infrastructure/db"
	"github.com/block/proto-fleet/server/migrations"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// A module ID change used to close a board's installation and retire the
// installation's assignment. The upgrade merges that history into one board
// target and keeps the active assignment, its work and its observation.
func TestHashboardTargetMigrationMergesInstallationHistory(t *testing.T) {
	conn, scope, repo, device := assignmentFixture(t)
	ctx := t.Context()
	_, err := conn.ExecContext(ctx, `UPDATE discovered_device SET device_class=2 WHERE id=(SELECT discovered_device_id FROM device WHERE id=$1)`, device.DeviceID)
	require.NoError(t, err)
	var identifier string
	require.NoError(t, conn.QueryRowContext(ctx, `SELECT device_identifier FROM device WHERE id=$1`, device.DeviceID).Scan(&identifier))
	_, err = sqlc.New(conn).AdvanceContainerInventory(ctx, sqlc.AdvanceContainerInventoryParams{DeviceIdentifier: identifier, ObservedAt: time.Now()})
	require.NoError(t, err)
	var tank, earlierModule, currentModule, board, earlier, current int64
	require.NoError(t, conn.QueryRowContext(ctx, `INSERT INTO container_tank(device_id,position,first_seen_at,last_seen_at) VALUES($1,1,now(),now()) RETURNING id`, device.DeviceID).Scan(&tank))
	require.NoError(t, conn.QueryRowContext(ctx, `INSERT INTO container_module(tank_id,position,reported_id,first_seen_at,last_seen_at,retired_at) VALUES($1,1,'psu-a',now()-interval '2 hours',now()-interval '1 hour',now()-interval '1 hour') RETURNING id`, tank).Scan(&earlierModule))
	require.NoError(t, conn.QueryRowContext(ctx, `INSERT INTO container_module(tank_id,position,reported_id,first_seen_at,last_seen_at) VALUES($1,1,'psu-b',now(),now()) RETURNING id`, tank).Scan(&currentModule))
	require.NoError(t, conn.QueryRowContext(ctx, `INSERT INTO hashboard(org_id,first_seen_at,last_seen_at) VALUES($1,now(),now()) RETURNING id`, scope.OrganizationID).Scan(&board))
	require.NoError(t, conn.QueryRowContext(ctx, `INSERT INTO hashboard_installation(hashboard_id,module_id,position,installed_at,last_seen_at,removed_at) VALUES($1,$2,1,now()-interval '2 hours',now()-interval '1 hour',now()-interval '1 hour') RETURNING id`, board, earlierModule).Scan(&earlier))
	require.NoError(t, conn.QueryRowContext(ctx, `INSERT INTO hashboard_installation(hashboard_id,module_id,position,installed_at,last_seen_at) VALUES($1,$2,1,now(),now()) RETURNING id`, board, currentModule).Scan(&current))
	operation, err := db.WithTransaction(ctx, conn, func(q sqlc.Querier) (Operation, error) {
		config, err := repo.Create(ctx, q, scope, RevisionOptions{Name: "Board pools", Slots: []SlotOptions{{URL: "stratum+tcp://pool.example", Username: "payout"}}})
		if err != nil {
			return Operation{}, err
		}
		return repo.Assign(ctx, q, scope, 1, config.ID, config.RevisionID, []AssignmentChange{{Target: AssignmentTarget{Kind: TargetHashboard, ID: board, DeviceID: device.DeviceID}}})
	})
	require.NoError(t, err)
	_, err = sqlc.New(conn).SavePoolConfigurationObservation(ctx, sqlc.SavePoolConfigurationObservationParams{OrganizationID: scope.OrganizationID, TargetKind: TargetHashboard, TargetID: board, AssignmentVersion: 1, State: "verified"})
	require.NoError(t, err)

	down, err := migrations.Current.ReadFile("current/001126_shared_pool_hashboard_targets.down.sql")
	require.NoError(t, err)
	up, err := migrations.Current.ReadFile("current/001126_shared_pool_hashboard_targets.up.sql")
	require.NoError(t, err)
	_, err = conn.ExecContext(ctx, string(down))
	require.NoError(t, err)
	var kind string
	var target int64
	require.NoError(t, conn.QueryRowContext(ctx, `SELECT target_kind,target_id FROM pool_configuration_operation_target WHERE operation_id=$1`, operation.ID).Scan(&kind, &target))
	require.Equal(t, "hashboard_installation", kind)
	require.Equal(t, current, target, "rollback assigns board history to the board's open installation")

	// Recreate the retired assignment that the module ID change left on the
	// earlier installation, as the previous schema stored it.
	tx, err := conn.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, `ALTER TABLE pool_configuration_assignment DISABLE TRIGGER USER`)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `INSERT INTO pool_configuration_assignment(organization_id,target_kind,target_id,device_id,configuration_id,revision_id,version,adopted_at,retired_at,updated_at)
 SELECT organization_id,target_kind,$1,device_id,configuration_id,revision_id,9,now(),now()+interval '1 hour',now()+interval '1 hour' FROM pool_configuration_assignment WHERE target_id=$2`, earlier, current)
	require.NoError(t, err)
	// A second board has only retired rows. The newest generation survives,
	// even with a lower version.
	var retiredBoard, retiredOld, retiredNew int64
	require.NoError(t, tx.QueryRowContext(ctx, `INSERT INTO hashboard(org_id,first_seen_at,last_seen_at) VALUES($1,now(),now()) RETURNING id`, scope.OrganizationID).Scan(&retiredBoard))
	require.NoError(t, tx.QueryRowContext(ctx, `INSERT INTO hashboard_installation(hashboard_id,module_id,position,installed_at,last_seen_at,removed_at) VALUES($1,$2,2,now()-interval '2 hours',now()-interval '1 hour',now()-interval '1 hour') RETURNING id`, retiredBoard, earlierModule).Scan(&retiredOld))
	require.NoError(t, tx.QueryRowContext(ctx, `INSERT INTO hashboard_installation(hashboard_id,module_id,position,installed_at,last_seen_at) VALUES($1,$2,2,now(),now()) RETURNING id`, retiredBoard, currentModule).Scan(&retiredNew))
	for _, row := range []struct {
		installation, version int64
		age                   string
	}{{retiredOld, 7, "2 hours"}, {retiredNew, 3, "1 hour"}} {
		_, err = tx.ExecContext(ctx, `INSERT INTO pool_configuration_assignment(organization_id,target_kind,target_id,device_id,configuration_id,revision_id,version,adopted_at,retired_at,updated_at)
 SELECT organization_id,target_kind,$1,device_id,configuration_id,revision_id,$2,now(),now()-$4::interval,now()-$4::interval FROM pool_configuration_assignment WHERE target_id=$3`, row.installation, row.version, current, row.age)
		require.NoError(t, err)
	}
	_, err = tx.ExecContext(ctx, `ALTER TABLE pool_configuration_assignment ENABLE TRIGGER USER`)
	require.NoError(t, err)
	// Work stores the binding text that the previous encoder wrote.
	_, err = tx.ExecContext(ctx, `ALTER TABLE pool_configuration_operation_target DISABLE TRIGGER USER`)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `UPDATE pool_configuration_operation_target SET reviewed_binding=$2 WHERE operation_id=$1`, operation.ID,
		fmt.Sprintf(`{"EffectiveWorkerName":"","Version":1,"Board":{"InstallationID":%d,"HashboardID":%d,"ModuleID":%d,"Position":1,"MAC":"02:00:00:00:00:01","WorkerName":""}}`, current, board, currentModule))
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `ALTER TABLE pool_configuration_operation_target ENABLE TRIGGER USER`)
	require.NoError(t, err)
	_, err = sqlc.New(tx).SavePoolConfigurationObservation(ctx, sqlc.SavePoolConfigurationObservationParams{OrganizationID: scope.OrganizationID, TargetKind: "hashboard_installation", TargetID: earlier, AssignmentVersion: 9, State: "verified"})
	require.NoError(t, err)
	// An accepted removal review keeps its target and binding in the review.
	legacyBinding := fmt.Sprintf(`{"EffectiveWorkerName":"","Version":1,"Board":{"InstallationID":%d,"HashboardID":%d,"ModuleID":%d,"Position":1,"MAC":"02:00:00:00:00:01","WorkerName":""}}`, current, board, currentModule)
	reviewTargets, err := json.Marshal([]map[string]any{
		{"Change": map[string]any{"Target": map[string]any{"Kind": "hashboard_installation", "ID": current, "DeviceID": device.DeviceID}, "ExpectedVersion": 1}, "Binding": legacyBinding, "ClearSupported": true},
		{"Change": map[string]any{"Target": map[string]any{"Kind": "device", "ID": device.DeviceID, "DeviceID": device.DeviceID}, "ExpectedVersion": 1}, "Binding": "{}", "ClearSupported": true},
	})
	require.NoError(t, err)
	review := uuid.NewString()
	_, err = tx.ExecContext(ctx, `INSERT INTO pool_configuration_review(review_id,organization_id,configuration_id,actor_id,configuration_version,assignment_version,name,slots,settings_changed,targets,kind)
 SELECT $1,o.organization_id,o.configuration_id,o.actor_id,c.version,c.assignment_version,c.name,r.slots,false,$3,'remove'
 FROM pool_configuration_operation o JOIN pool_configuration c ON c.configuration_id=o.configuration_id
 JOIN pool_configuration_revision r ON r.revision_id=c.current_revision_id WHERE o.operation_id=$2`, review, operation.ID, reviewTargets)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())

	_, err = conn.ExecContext(ctx, string(up))
	require.NoError(t, err)
	rows, err := conn.QueryContext(ctx, `SELECT target_kind,target_id,version,retired_at IS NOT NULL FROM pool_configuration_assignment WHERE organization_id=$1 AND target_kind<>'device' AND target_id<>$2`, scope.OrganizationID, retiredBoard)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var merged int
	for rows.Next() {
		var version int64
		var retired bool
		require.NoError(t, rows.Scan(&kind, &target, &version, &retired))
		require.Equal(t, TargetHashboard, kind)
		require.Equal(t, board, target)
		require.Equal(t, int64(1), version, "the active installation's assignment survives")
		require.False(t, retired)
		merged++
	}
	require.NoError(t, rows.Err())
	require.Equal(t, 1, merged, "installation history merges into one board assignment")
	var retiredVersion int64
	require.NoError(t, conn.QueryRowContext(ctx, `SELECT version FROM pool_configuration_assignment WHERE organization_id=$1 AND target_kind='hashboard' AND target_id=$2 AND retired_at IS NOT NULL`, scope.OrganizationID, retiredBoard).Scan(&retiredVersion))
	require.Equal(t, int64(3), retiredVersion, "without an active row, the most recent generation survives")
	var binding string
	require.NoError(t, conn.QueryRowContext(ctx, `SELECT target_kind,target_id,reviewed_binding FROM pool_configuration_operation_target WHERE operation_id=$1`, operation.ID).Scan(&kind, &target, &binding))
	require.Equal(t, TargetHashboard, kind)
	require.Equal(t, board, target)
	require.Equal(t, fmt.Sprintf(`{"EffectiveWorkerName":"","Version":1,"Board":{"HashboardID":%d,"MAC":"02:00:00:00:00:01","WorkerName":""}}`, board), binding, "the binding loses only installation, module and slot")
	var reviewKind, reviewBinding, deviceKind string
	var reviewTarget int64
	require.NoError(t, conn.QueryRowContext(ctx, `SELECT targets->0->'Change'->'Target'->>'Kind',(targets->0->'Change'->'Target'->>'ID')::bigint,targets->0->>'Binding',targets->1->'Change'->'Target'->>'Kind' FROM pool_configuration_review WHERE review_id=$1`, review).Scan(&reviewKind, &reviewTarget, &reviewBinding, &deviceKind))
	require.Equal(t, TargetHashboard, reviewKind)
	require.Equal(t, board, reviewTarget)
	require.Equal(t, binding, reviewBinding, "the review binding matches the migrated operation binding")
	require.Equal(t, TargetDevice, deviceKind, "device targets keep their identity")
	var observations int
	require.NoError(t, conn.QueryRowContext(ctx, `SELECT count(*) FROM pool_configuration_observation WHERE organization_id=$1 AND target_kind=$2 AND target_id=$3`, scope.OrganizationID, TargetHashboard, board).Scan(&observations))
	require.Equal(t, 1, observations)
	result, err := repo.GetOperation(ctx, sqlc.New(conn), scope, operation.ID)
	require.NoError(t, err)
	require.Equal(t, TargetHashboard, result.Targets[0].Kind)
	require.Equal(t, board, result.Targets[0].ID)
}
