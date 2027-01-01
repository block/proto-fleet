package schedule

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	capabilitiespb "github.com/block/proto-fleet/server/generated/grpc/capabilities/v1"
	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	commandpb "github.com/block/proto-fleet/server/generated/grpc/minercommand/v1"
	pairingpb "github.com/block/proto-fleet/server/generated/grpc/pairing/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/schedule/v1"
	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/activity"
	activitymodels "github.com/block/proto-fleet/server/internal/domain/activity/models"
	"github.com/block/proto-fleet/server/internal/domain/command"
	"github.com/block/proto-fleet/server/internal/domain/commandtype"
	sitemodels "github.com/block/proto-fleet/server/internal/domain/sites/models"
	"github.com/block/proto-fleet/server/internal/domain/stores/sqlstores"
	"github.com/block/proto-fleet/server/internal/infrastructure/queue"
	"github.com/block/proto-fleet/server/internal/testutil"
)

type scheduleTestCapabilities struct{}

func (scheduleTestCapabilities) GetMinerCapabilitiesForDevice(context.Context, *pairingpb.Device) *capabilitiespb.MinerCapabilities {
	// Model capability discovery is unavailable. This must not exclude an
	// ordinary miner or turn a window restore into a successful empty batch.
	return nil
}

func TestProcessorDispatchMixedSiteSkipsUnsupportedContainers(t *testing.T) {
	cfg, err := testutil.GetTestConfig()
	require.NoError(t, err)
	database := testutil.NewDatabaseService(t, cfg)
	ctx := t.Context()
	user := database.CreateSuperAdminUser()
	controller := database.CreateDevice(user.OrganizationID, "proto")
	miner := database.CreateDevice(user.OrganizationID, "antminer")
	_, err = database.DB.ExecContext(ctx, `UPDATE discovered_device SET device_class=2, model='CT1' WHERE device_identifier=$1`, controller.ID)
	require.NoError(t, err)
	_, err = database.DB.ExecContext(ctx, `INSERT INTO device_pairing(device_id,pairing_status) VALUES($1,'PAIRED'),($2,'PAIRED')`, controller.DatabaseID, miner.DatabaseID)
	require.NoError(t, err)
	siteStore := sqlstores.NewSQLSiteStore(database.DB)
	site, err := siteStore.CreateSite(ctx, sitemodels.CreateSiteParams{OrgID: user.OrganizationID, Name: "Mixed site"})
	require.NoError(t, err)
	_, err = siteStore.AssignDevicesToSite(ctx, user.OrganizationID, &site.ID, []string{miner.ID})
	require.NoError(t, err)
	_, err = database.DB.ExecContext(ctx, `UPDATE device SET site_id=$1, custom_name='CT1 East' WHERE id=$2`, site.ID, controller.DatabaseID)
	require.NoError(t, err)

	deviceStore := sqlstores.NewSQLDeviceStore(database.DB)
	activityStore := sqlstores.NewSQLActivityStore(database.DB)
	activitySvc := activity.NewService(activityStore)
	messageQueue := queue.NewDatabaseMessageQueue(&queue.Config{MaxFailureRetries: 1}, database.DB)
	// No execution slots: inspect durable admission without contacting miners.
	commandConfig := &command.Config{BatchStatusUpdatePollingInterval: 10 * time.Millisecond}
	execution := command.NewExecutionService(commandConfig, database.DB, messageQueue, nil, nil, deviceStore, nil, nil)
	require.NoError(t, execution.Start(ctx))
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		require.NoError(t, execution.Stop(stopCtx))
	})
	commands := command.NewService(commandConfig, database.DB, execution, messageQueue,
		command.NewStatusService(database.DB, messageQueue), nil, nil, deviceStore, nil, nil, nil, scheduleTestCapabilities{}, activitySvc)
	commands.RegisterFilter(command.NewScheduleContainerFilter(database.DB))
	processor := NewProcessor(nil, nil, nil, deviceStore, commands, nil)
	identifiers, err := processor.expandTargets(ctx, []*pb.ScheduleTarget{{
		TargetType: pb.ScheduleTargetType_SCHEDULE_TARGET_TYPE_SITE,
		TargetId:   strconv.FormatInt(site.ID, 10),
	}}, user.OrganizationID)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{controller.ID, miner.ID}, identifiers)
	selector := &commandpb.DeviceSelector{SelectionType: &commandpb.DeviceSelector_IncludeDevices{
		IncludeDevices: &commonpb.DeviceIdentifierList{DeviceIdentifiers: identifiers},
	}}

	for _, tc := range []struct {
		action pb.ScheduleAction
		kind   commandtype.Type
	}{
		{pb.ScheduleAction_SCHEDULE_ACTION_REBOOT, commandtype.Reboot},
		{pb.ScheduleAction_SCHEDULE_ACTION_SET_POWER_TARGET, commandtype.SetPowerTarget},
	} {
		t.Run(tc.action.String(), func(t *testing.T) {
			sched := &pb.Schedule{Action: tc.action, CreatedBy: user.DatabaseID}
			result, err := processor.dispatch(schedulerContext(ctx, sched, user.OrganizationID), sched, selector)
			require.NoError(t, err)
			require.Equal(t, 1, result.DispatchedCount)
			require.Equal(t, []string{miner.ID}, result.DispatchedDeviceIdentifiers)
			require.Equal(t, []command.SkippedDevice{{
				DeviceIdentifier: controller.ID,
				DeviceName:       "CT1 East",
				FilterName:       command.ScheduleContainerFilterName,
				Reason:           "containers do not support generic " + tc.kind.String() + " commands",
			}}, result.Skipped)
			var count, deviceID int64
			var kind string
			require.NoError(t, database.DB.QueryRowContext(ctx, `SELECT count(*), min(device_id), min(command_type) FROM queue_message WHERE command_batch_log_uuid=$1`, result.BatchIdentifier).Scan(&count, &deviceID, &kind))
			require.EqualValues(t, 1, count)
			require.Equal(t, miner.DatabaseID, deviceID)
			require.Equal(t, tc.kind.String(), kind)
			// Finish the admitted row so its normal status tracker can exit.
			_, err = database.DB.ExecContext(ctx, `UPDATE queue_message SET status='FAILED' WHERE command_batch_log_uuid=$1`, result.BatchIdentifier)
			require.NoError(t, err)
			require.Eventually(t, func() bool {
				var status string
				err := database.DB.QueryRowContext(ctx, `SELECT status FROM command_batch_log WHERE uuid=$1`, result.BatchIdentifier).Scan(&status)
				return err == nil && status == "FINISHED"
			}, time.Second, 10*time.Millisecond)
		})
	}

	skipEvents := func(t *testing.T) int {
		t.Helper()
		entries, err := activityStore.List(ctx, activitymodels.Filter{OrganizationID: user.OrganizationID, EventTypes: []string{"command_filter_skip"}})
		require.NoError(t, err)
		return len(entries)
	}
	t.Run("sleep also stops the container", func(t *testing.T) {
		sched := &pb.Schedule{Action: pb.ScheduleAction_SCHEDULE_ACTION_SLEEP, CreatedBy: user.DatabaseID}
		cmdCtx := schedulerContext(ctx, sched, user.OrganizationID)
		require.Equal(t, 2, skipEvents(t), "the reboot and the power target skipped the container")
		result, err := processor.dispatch(cmdCtx, sched, selector)
		require.NoError(t, err)
		require.Equal(t, 2, skipEvents(t), "the container gets its own sleep, so nothing skipped it")
		require.Equal(t, []string{miner.ID}, result.DispatchedDeviceIdentifiers)
		containers := processor.sleepContainers(cmdCtx, sched.Id, result)
		require.Len(t, containers, 1)
		require.Equal(t, []string{controller.ID}, containers[0].DispatchedDeviceIdentifiers)
		require.Empty(t, result.Skipped)
		rows, err := database.DB.QueryContext(ctx, `UPDATE queue_message SET status='FAILED' WHERE status='PENDING' RETURNING device_id, command_type, payload->'request'->>'action'`)
		require.NoError(t, err)
		defer rows.Close()
		sent := map[int64][2]string{}
		for rows.Next() {
			var id int64
			var kind string
			var action sql.NullString
			require.NoError(t, rows.Scan(&id, &kind, &action))
			sent[id] = [2]string{kind, action.String}
		}
		require.NoError(t, rows.Err())
		require.Equal(t, map[int64][2]string{
			miner.DatabaseID:      {"StopMining", ""},
			controller.DatabaseID: {"ContainerMining", "sleep"},
		}, sent)
	})

	t.Run("window start and restore each link to their finished batch", func(t *testing.T) {
		schedules := sqlstores.NewSQLScheduleStore(database.DB)
		windowProcessor := NewProcessor(schedules, schedules, nil, deviceStore, commands, activitySvc)
		now := time.Date(2026, 10, 15, 9, 0, 0, 0, time.UTC)
		windowProcessor.now = func() time.Time { return now }
		scheduleID, err := schedules.CreateSchedule(ctx, user.OrganizationID, &pb.Schedule{
			Name: "Morning power", CreatedBy: user.DatabaseID, Action: pb.ScheduleAction_SCHEDULE_ACTION_SET_POWER_TARGET,
			ActionConfig: &pb.PowerTargetConfig{Mode: pb.PowerTargetMode_POWER_TARGET_MODE_MAX},
			ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_ONE_TIME, Priority: 1,
			StartDate: "2026-10-15", StartTime: "09:00", EndTime: "10:00", Timezone: "UTC",
		})
		require.NoError(t, err)
		require.NoError(t, schedules.CreateScheduleTarget(ctx, user.OrganizationID, scheduleID, "site", strconv.FormatInt(site.ID, 10)))
		operator := testutil.MockAuthContextForTesting(ctx, user.DatabaseID, user.OrganizationID)
		q := sqlc.New(database.DB)

		for _, step := range []struct {
			eventType string
			status    pb.ScheduleStatus
			run       func()
		}{
			{"schedule_executed", pb.ScheduleStatus_SCHEDULE_STATUS_RUNNING, func() { windowProcessor.executeSchedule(ctx, scheduleID) }},
			{"schedule_window_ended", pb.ScheduleStatus_SCHEDULE_STATUS_COMPLETED, func() {
				now = now.Add(2 * time.Hour)
				windowProcessor.checkEndOfWindow(ctx)
			}},
		} {
			step.run()
			sched, err := schedules.GetSchedule(ctx, user.OrganizationID, scheduleID)
			require.NoError(t, err)
			require.Equal(t, step.status, sched.Status)

			// Read the batch ID from the queue independently of the Activity row.
			messages, err := messageQueue.Dequeue(ctx, 2)
			require.NoError(t, err)
			require.Len(t, messages, 1)
			msg := messages[0]
			require.Equal(t, miner.DatabaseID, msg.DeviceID)
			require.Equal(t, commandtype.SetPowerTarget, msg.CommandType)
			require.NoError(t, q.UpsertCommandOnDeviceLog(ctx, sqlc.UpsertCommandOnDeviceLogParams{
				Uuid: msg.BatchLogUUID, DeviceID: msg.DeviceID, Status: sqlc.DeviceCommandStatusEnumFAILED, UpdatedAt: now,
			}))
			_, err = q.UpdateMessageStatus(ctx, sqlc.UpdateMessageStatusParams{ID: msg.ID, Status: sqlc.QueueStatusEnumFAILED})
			require.NoError(t, err)
			require.Eventually(t, func() bool {
				var status string
				err := database.DB.QueryRowContext(ctx, `SELECT status FROM command_batch_log WHERE uuid=$1`, msg.BatchLogUUID).Scan(&status)
				return err == nil && status == "FINISHED"
			}, 5*time.Second, 10*time.Millisecond)

			entries, err := activityStore.List(ctx, activitymodels.Filter{OrganizationID: user.OrganizationID, EventTypes: []string{step.eventType}})
			require.NoError(t, err)
			require.Len(t, entries, 1)
			require.Nil(t, entries[0].BatchID)
			require.Contains(t, entries[0].Description, "dispatched")
			require.Contains(t, entries[0].Description, "Device count: 1")
			var metadata struct {
				ResultsBatchID string `json:"results_batch_id"`
			}
			require.NoError(t, json.Unmarshal(entries[0].Metadata, &metadata))
			require.Equal(t, msg.BatchLogUUID, metadata.ResultsBatchID)
			results, err := commands.GetCommandBatchDeviceResults(operator, &commandpb.GetCommandBatchDeviceResultsRequest{BatchIdentifier: metadata.ResultsBatchID})
			require.NoError(t, err)
			require.Equal(t, "finished", results.Status)
			require.Equal(t, "internal", results.GetOrigin().GetKind())
			require.Equal(t, "scheduler:"+strconv.FormatInt(scheduleID, 10), results.GetOrigin().GetIdentifier())
			require.Len(t, results.DeviceResults, 1)
			require.Equal(t, miner.ID, results.DeviceResults[0].DeviceIdentifier)
			require.Equal(t, "failed", results.DeviceResults[0].Status)
		}

		// The site sees both command completions, but no organization-wide schedule events.
		filter := activitymodels.Filter{OrganizationID: user.OrganizationID, SiteIDs: []int64{site.ID}, EventTypes: []string{"set_power_target.completed"}}
		entries, err := activityStore.List(ctx, filter)
		require.NoError(t, err)
		require.Len(t, entries, 2)
		filter.EventTypes = nil
		filter.EventCategories = []string{string(activitymodels.CategorySchedule)}
		entries, err = activityStore.List(ctx, filter)
		require.NoError(t, err)
		require.Empty(t, entries)
	})

	controllerOnly := &commandpb.DeviceSelector{SelectionType: &commandpb.DeviceSelector_IncludeDevices{
		IncludeDevices: &commonpb.DeviceIdentifierList{DeviceIdentifiers: []string{controller.ID}},
	}}
	sched := &pb.Schedule{Action: pb.ScheduleAction_SCHEDULE_ACTION_REBOOT, CreatedBy: user.DatabaseID}
	result, err := processor.dispatch(schedulerContext(ctx, sched, user.OrganizationID), sched, controllerOnly)
	require.NoError(t, err)
	require.Zero(t, result.DispatchedCount)
	require.Empty(t, result.BatchIdentifier)
	require.Len(t, result.Skipped, 1)

	sched.Action = pb.ScheduleAction_SCHEDULE_ACTION_SLEEP
	cmdCtx := schedulerContext(ctx, sched, user.OrganizationID)
	result, err = processor.dispatch(cmdCtx, sched, controllerOnly)
	require.NoError(t, err)
	require.Zero(t, result.DispatchedCount)
	containers := processor.sleepContainers(cmdCtx, sched.Id, result)
	require.Len(t, containers, 1, "a schedule with only containers stops them too")
	require.Equal(t, []string{controller.ID}, containers[0].DispatchedDeviceIdentifiers)
}
