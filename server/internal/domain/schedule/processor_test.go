package schedule

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/alecthomas/assert/v2"
	"go.uber.org/mock/gomock"
	"google.golang.org/protobuf/types/known/timestamppb"

	commandpb "github.com/block/proto-fleet/server/generated/grpc/minercommand/v1"
	pb "github.com/block/proto-fleet/server/generated/grpc/schedule/v1"
	"github.com/block/proto-fleet/server/internal/domain/activity"
	activitymodels "github.com/block/proto-fleet/server/internal/domain/activity/models"
	commanddomain "github.com/block/proto-fleet/server/internal/domain/command"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/stores/interfaces"
	"github.com/block/proto-fleet/server/internal/domain/stores/interfaces/mocks"
)

// newTestProcessor creates a Processor with mock dependencies and a fixed clock.
func newTestProcessor(t *testing.T, now time.Time) (*Processor, *mocks.MockScheduleProcessorStore, *mocks.MockScheduleTargetStore, *mocks.MockCollectionStore, *MockCommandDispatcher) {
	t.Helper()
	ctrl := gomock.NewController(t)
	procStore := mocks.NewMockScheduleProcessorStore(ctrl)
	targetStore := mocks.NewMockScheduleTargetStore(ctrl)
	collectionStore := mocks.NewMockCollectionStore(ctrl)
	// Miner targets resolve as owned unless a test narrows them with withOwnedMiners.
	deviceStore := minerOwnershipStore(ctrl, func(string) bool { return true })
	cmdSvc := NewMockCommandDispatcher(ctrl)

	p := NewProcessor(procStore, targetStore, collectionStore, deviceStore, cmdSvc, nil)
	p.now = func() time.Time { return now }
	return p, procStore, targetStore, collectionStore, cmdSvc
}

func minerOwnershipStore(ctrl *gomock.Controller, owns func(string) bool) *mocks.MockDeviceStore {
	deviceStore := mocks.NewMockDeviceStore(ctrl)
	deviceStore.EXPECT().
		FilterDeviceIdentifiersByOrg(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, identifiers []string, _ int64) ([]string, error) {
			var kept []string
			for _, identifier := range identifiers {
				if owns(identifier) {
					kept = append(kept, identifier)
				}
			}
			return kept, nil
		}).
		AnyTimes()
	return deviceStore
}

// withOwnedMiners resolves only the given miner targets, as if the others were
// deleted, unknown, or owned by another organization.
func withOwnedMiners(t *testing.T, p *Processor, owned ...string) {
	t.Helper()
	p.deviceStore = minerOwnershipStore(gomock.NewController(t), func(identifier string) bool {
		return slices.Contains(owned, identifier)
	})
}

type recordingActivityStore struct {
	inserts []*activitymodels.Event
}

func (s *recordingActivityStore) Insert(_ context.Context, event *activitymodels.Event) error {
	clone := *event
	s.inserts = append(s.inserts, &clone)
	return nil
}

func (s *recordingActivityStore) List(context.Context, activitymodels.Filter) ([]activitymodels.Entry, error) {
	panic("not used in processor_test")
}
func (s *recordingActivityStore) Count(context.Context, activitymodels.Filter) (int64, error) {
	panic("not used in processor_test")
}
func (s *recordingActivityStore) GetDistinctUsers(context.Context, int64) ([]activitymodels.UserInfo, error) {
	panic("not used in processor_test")
}
func (s *recordingActivityStore) GetDistinctEventTypes(context.Context, int64) ([]activitymodels.EventTypeInfo, error) {
	panic("not used in processor_test")
}
func (s *recordingActivityStore) GetDistinctScopeTypes(context.Context, int64) ([]string, error) {
	panic("not used in processor_test")
}

func withRecordingActivity(p *Processor) *recordingActivityStore {
	store := &recordingActivityStore{}
	p.activitySvc = activity.NewService(store)
	return store
}

func countActivityType(store *recordingActivityStore, eventType string) int {
	n := 0
	for _, event := range store.inserts {
		if event.Type == eventType {
			n++
		}
	}
	return n
}

// An empty expected ID means the key must be absent, not an empty string.
func assertActivityLinks(t *testing.T, store *recordingActivityStore, want map[string]string) {
	t.Helper()
	got := make(map[string]string)
	for _, event := range store.inserts {
		assert.True(t, event.BatchID == nil, "%s must not join a command group", event.Type)
		_, duplicate := got[event.Type]
		assert.False(t, duplicate, "duplicate %s", event.Type)
		got[event.Type] = ""
		if value, ok := event.Metadata["results_batch_id"]; ok {
			id, ok := value.(string)
			assert.True(t, ok && id != "", "invalid results_batch_id for %s", event.Type)
			got[event.Type] = id
		}
	}
	assert.Equal(t, want, got)
}

func waitForSignal(t *testing.T, ch <-chan struct{}, msg string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal(msg)
	}
}

type doneObservedContext struct {
	doneObserved chan struct{}
	once         sync.Once
}

func (*doneObservedContext) Deadline() (time.Time, bool) { return time.Time{}, false }

func (c *doneObservedContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.doneObserved) })
	return nil
}

func (*doneObservedContext) Err() error    { return nil }
func (*doneObservedContext) Value(any) any { return nil }

// --- lifecycle shutdown ---

func TestProcessor_StartStopStart_ReRegistersUnchangedSchedules(t *testing.T) {
	p, procStore, _, _, _ := newTestProcessor(t, time.Now())
	sched := &pb.Schedule{
		Id:           1,
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_RECURRING,
		StartDate:    "2026-04-01",
		StartTime:    "09:00",
		Timezone:     "UTC",
		Status:       pb.ScheduleStatus_SCHEDULE_STATUS_ACTIVE,
		Recurrence:   &pb.ScheduleRecurrence{Frequency: pb.RecurrenceFrequency_RECURRENCE_FREQUENCY_DAILY, Interval: 1},
	}
	schedules := []interfaces.ScheduleWithOrg{{Schedule: sched, OrgID: 1}}
	procStore.EXPECT().GetActiveSchedules(gomock.Any()).Return(schedules, nil).Times(4)

	assert.NoError(t, p.Start(t.Context()))
	assert.Equal(t, 1, len(p.activation.cron.Entries()))
	assert.NoError(t, p.Stop(context.Background()))

	assert.NoError(t, p.Start(t.Context()))
	assert.Equal(t, 1, len(p.activation.cron.Entries()))
	assert.NoError(t, p.Stop(context.Background()))
}

func TestProcessor_StopDeadlineDoesNotBlockOnStartup(t *testing.T) {
	p, procStore, _, _, _ := newTestProcessor(t, time.Now())
	queryStarted := make(chan struct{})
	releaseQuery := make(chan struct{})
	procStore.EXPECT().GetActiveSchedules(gomock.Any()).DoAndReturn(
		func(context.Context) ([]interfaces.ScheduleWithOrg, error) {
			close(queryStarted)
			<-releaseQuery
			return nil, nil
		},
	)
	procStore.EXPECT().GetActiveSchedules(gomock.Any()).DoAndReturn(
		func(ctx context.Context) ([]interfaces.ScheduleWithOrg, error) { return nil, ctx.Err() },
	)

	startDone := make(chan error, 1)
	go func() { startDone <- p.Start(context.Background()) }()
	waitForSignal(t, queryStarted, "startup query did not begin")

	stopCtx, cancelStop := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancelStop()
	assert.Error(t, p.Stop(stopCtx))
	assert.True(t, errors.Is(p.Start(context.Background()), errProcessorStopping))

	close(releaseQuery)
	assert.Error(t, <-startDone)
	assert.NoError(t, p.Stop(context.Background()))

	procStore.EXPECT().GetActiveSchedules(gomock.Any()).Return(nil, nil).Times(2)
	assert.NoError(t, p.Start(context.Background()))
	assert.NoError(t, p.Stop(context.Background()))
}

func TestProcessor_ConcurrentStartPropagatesStartupFailure(t *testing.T) {
	p, procStore, _, _, _ := newTestProcessor(t, time.Now())
	queryStarted := make(chan struct{})
	joinObserved := make(chan struct{})
	startupErr := errors.New("startup query failed")
	procStore.EXPECT().GetActiveSchedules(gomock.Any()).DoAndReturn(
		func(context.Context) ([]interfaces.ScheduleWithOrg, error) {
			close(queryStarted)
			<-joinObserved
			return nil, startupErr
		},
	)

	firstStart := make(chan error, 1)
	go func() { firstStart <- p.Start(context.Background()) }()
	waitForSignal(t, queryStarted, "startup query did not begin")

	joinCtx := &doneObservedContext{
		doneObserved: joinObserved,
	}
	secondErr := p.Start(joinCtx)
	firstErr := <-firstStart
	assert.True(t, errors.Is(firstErr, startupErr))
	assert.True(t, errors.Is(secondErr, startupErr))
}

func TestProcessor_ActivationCancellationDrainsAdmittedSchedule(t *testing.T) {
	p, procStore, targetStore, _, _ := newTestProcessor(t, time.Now())
	runStarted := make(chan struct{})
	releaseRun := make(chan struct{})
	sched := &pb.Schedule{Id: 1, Action: pb.ScheduleAction_SCHEDULE_ACTION_REBOOT, ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_ONE_TIME, StartDate: "2026-04-01", StartTime: "10:00", Timezone: "UTC"}
	withOrg := []interfaces.ScheduleWithOrg{{Schedule: sched, OrgID: 1}}
	procStore.EXPECT().GetActiveSchedules(gomock.Any()).Return(withOrg, nil).Times(2)
	procStore.EXPECT().SetScheduleRunning(gomock.Any(), int64(1)).Return(int64(1), nil)
	procStore.EXPECT().GetScheduleByID(gomock.Any(), int64(1)).Return(&interfaces.ScheduleWithOrg{Schedule: sched, OrgID: 1}, nil)
	targetStore.EXPECT().GetScheduleTargets(gomock.Any(), int64(1), int64(1)).Return(nil, nil)
	// No targets still requires final state persistence.
	procStore.EXPECT().UpdateScheduleAfterRun(gomock.Any(), int64(1), gomock.Any(), gomock.Nil(), statusCompleted).DoAndReturn(
		func(ctx context.Context, _ int64, _ *int64, _ *int64, _ string) error {
			close(runStarted)
			<-releaseRun
			assert.NoError(t, ctx.Err())
			return nil
		},
	)

	activationCtx, cancelActivation := context.WithCancel(context.Background())
	assert.NoError(t, p.Start(activationCtx))
	p.jobs[1].timer.Reset(0)
	waitForSignal(t, runStarted, "schedule did not reach final state persistence")

	cancelActivation()
	assert.True(t, errors.Is(p.Start(context.Background()), errProcessorStopping))
	close(releaseRun)
	assert.NoError(t, p.Stop(context.Background()))
}

func TestProcessor_ActivationCancellationDrainsAdmittedWindowRevert(t *testing.T) {
	now := time.Date(2026, 4, 1, 17, 30, 0, 0, time.UTC)
	p, procStore, targetStore, _, cmdSvc := newTestProcessor(t, now)
	procStore.EXPECT().GetActiveSchedules(gomock.Any()).Return(nil, nil).Times(2)

	activationCtx, cancelActivation := context.WithCancel(context.Background())
	assert.NoError(t, p.Start(activationCtx))
	run := p.activation

	lastRun := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)
	sched := &pb.Schedule{
		Id:           1,
		Action:       pb.ScheduleAction_SCHEDULE_ACTION_SET_POWER_TARGET,
		Status:       pb.ScheduleStatus_SCHEDULE_STATUS_RUNNING,
		StartDate:    "2026-04-01",
		StartTime:    "09:00",
		EndTime:      "17:00",
		Timezone:     "UTC",
		LastRunAt:    timestamppb.New(lastRun),
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_RECURRING,
		Recurrence:   &pb.ScheduleRecurrence{Frequency: pb.RecurrenceFrequency_RECURRENCE_FREQUENCY_DAILY, Interval: 1},
	}
	dispatchStarted := make(chan struct{})
	releaseDispatch := make(chan struct{})
	procStore.EXPECT().GetActiveSchedules(gomock.Any()).Return([]interfaces.ScheduleWithOrg{{Schedule: sched, OrgID: 1}}, nil)
	targetStore.EXPECT().GetScheduleTargets(gomock.Any(), int64(1), int64(1)).Return([]*pb.ScheduleTarget{{TargetType: pb.ScheduleTargetType_SCHEDULE_TARGET_TYPE_MINER, TargetId: "miner-1"}}, nil)
	cmdSvc.EXPECT().SetPowerTarget(gomock.Any(), gomock.Any(), revertPerformanceMode).DoAndReturn(
		func(ctx context.Context, _ *commandpb.DeviceSelector, _ commandpb.PerformanceMode) (*commanddomain.CommandResult, error) {
			close(dispatchStarted)
			<-releaseDispatch
			assert.NoError(t, ctx.Err())
			return nil, nil
		},
	)
	procStore.EXPECT().UpdateScheduleAfterRun(gomock.Any(), int64(1), gomock.Nil(), gomock.Not(gomock.Nil()), statusActive).DoAndReturn(
		func(ctx context.Context, _ int64, _ *int64, _ *int64, _ string) error {
			assert.NoError(t, ctx.Err())
			return nil
		},
	)

	run.wg.Add(1)
	go func() {
		defer run.wg.Done()
		p.checkEndOfWindow(run.workCtx)
	}()
	waitForSignal(t, dispatchStarted, "window revert was not dispatched")
	cancelActivation()
	close(releaseDispatch)
	assert.NoError(t, p.Stop(context.Background()))
}

func TestProcessor_StopDeadlineForceCancelsAdmittedWork(t *testing.T) {
	p, procStore, _, _, _ := newTestProcessor(t, time.Now())
	procStore.EXPECT().GetActiveSchedules(gomock.Any()).Return(nil, nil).Times(2)
	assert.NoError(t, p.Start(context.Background()))
	run := p.activation
	started := make(chan struct{})
	cancelled := make(chan struct{})
	release := make(chan struct{})
	run.wg.Add(1)
	go func() {
		defer run.wg.Done()
		close(started)
		<-run.workCtx.Done()
		close(cancelled)
		<-release
	}()
	waitForSignal(t, started, "timer callback did not start")

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	assert.Error(t, p.Stop(ctx))
	waitForSignal(t, cancelled, "Stop deadline did not cancel admitted work")
	assert.True(t, errors.Is(p.Start(t.Context()), errProcessorStopping))

	close(release)
	assert.NoError(t, p.Stop(context.Background()))
}

func TestProcessor_AbortCancelsAdmittedWork(t *testing.T) {
	// Arrange
	run := newProcessorActivation(t.Context())
	close(run.startupDone)
	p := &Processor{
		activation: run,
		jobs:       make(map[int64]jobEntry),
	}
	workCanceled := make(chan struct{})
	run.wg.Add(1)
	go func() {
		defer run.wg.Done()
		<-run.workCtx.Done()
		close(workCanceled)
	}()

	// Act
	p.Abort()

	// Assert
	waitForSignal(t, run.admissionCtx.Done(), "Abort did not close schedule admission")
	waitForSignal(t, workCanceled, "Abort did not cancel admitted schedule work")
	assert.NoError(t, p.Stop(t.Context()))
}

func TestProcessor_ActivationCancellationPreventsNewTimerWork(t *testing.T) {
	p, _, _, _, _ := newTestProcessor(t, time.Now())
	run := newProcessorActivation(t.Context())

	sched := &pb.Schedule{
		Id:           1,
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_ONE_TIME,
		StartDate:    "2026-04-01",
		StartTime:    "09:00",
		Timezone:     "UTC",
	}
	p.mu.Lock()
	assert.NoError(t, p.registerJob(run, sched))
	timer := p.jobs[1].timer
	p.mu.Unlock()

	run.cancelAdmission()
	timer.Reset(0)
	run.timerWG.Wait()
}

// --- recoverStaleRunning ---

func TestRecoverStaleRunning_ResetsNonWindowSchedules(t *testing.T) {
	p, procStore, _, _, _ := newTestProcessor(t, time.Now())

	procStore.EXPECT().GetActiveSchedules(gomock.Any()).Return([]interfaces.ScheduleWithOrg{
		{Schedule: &pb.Schedule{
			Id:     1,
			Action: pb.ScheduleAction_SCHEDULE_ACTION_REBOOT,
			Status: pb.ScheduleStatus_SCHEDULE_STATUS_RUNNING,
		}, OrgID: 1},
	}, nil)
	procStore.EXPECT().RevertScheduleToActive(gomock.Any(), int64(1)).Return(nil)

	assert.NoError(t, p.recoverStaleRunning(context.Background()))
}

func TestRecoverStaleRunning_LeavesLegitimateWindows(t *testing.T) {
	p, procStore, _, _, _ := newTestProcessor(t, time.Now())

	lastRun := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)
	procStore.EXPECT().GetActiveSchedules(gomock.Any()).Return([]interfaces.ScheduleWithOrg{
		{Schedule: &pb.Schedule{
			Id:        1,
			Action:    pb.ScheduleAction_SCHEDULE_ACTION_SET_POWER_TARGET,
			Status:    pb.ScheduleStatus_SCHEDULE_STATUS_RUNNING,
			EndTime:   "17:00",
			LastRunAt: timestamppb.New(lastRun),
		}, OrgID: 1},
	}, nil)
	// No RevertScheduleToActive call expected — legitimate window.

	assert.NoError(t, p.recoverStaleRunning(context.Background()))
}

func TestRecoverStaleRunning_ResetsWindowWithNilLastRunAt(t *testing.T) {
	p, procStore, _, _, _ := newTestProcessor(t, time.Now())

	procStore.EXPECT().GetActiveSchedules(gomock.Any()).Return([]interfaces.ScheduleWithOrg{
		{Schedule: &pb.Schedule{
			Id:        1,
			Action:    pb.ScheduleAction_SCHEDULE_ACTION_SET_POWER_TARGET,
			Status:    pb.ScheduleStatus_SCHEDULE_STATUS_RUNNING,
			EndTime:   "17:00",
			LastRunAt: nil,
		}, OrgID: 1},
	}, nil)
	procStore.EXPECT().RevertScheduleToActive(gomock.Any(), int64(1)).Return(nil)

	assert.NoError(t, p.recoverStaleRunning(context.Background()))
}

// --- syncSchedules ---

func TestSyncSchedules_RegistersNewJobs(t *testing.T) {
	p, procStore, _, _, _ := newTestProcessor(t, time.Now())
	run := newProcessorActivation(context.Background())
	run.cron.Start()
	defer run.cron.Stop()

	sched := &pb.Schedule{
		Id:           1,
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_RECURRING,
		StartDate:    "2026-04-01",
		StartTime:    "09:00",
		Timezone:     "UTC",
		Status:       pb.ScheduleStatus_SCHEDULE_STATUS_ACTIVE,
		Recurrence:   &pb.ScheduleRecurrence{Frequency: pb.RecurrenceFrequency_RECURRENCE_FREQUENCY_DAILY, Interval: 1},
	}

	procStore.EXPECT().GetActiveSchedules(gomock.Any()).Return([]interfaces.ScheduleWithOrg{
		{Schedule: sched, OrgID: 1},
	}, nil)

	assert.NoError(t, p.syncSchedules(context.Background(), run))

	p.mu.Lock()
	defer p.mu.Unlock()
	assert.Equal(t, 1, len(p.jobs))
	_, exists := p.jobs[1]
	assert.True(t, exists)
}

func TestSyncSchedules_RemovesStaleJobs(t *testing.T) {
	p, procStore, _, _, _ := newTestProcessor(t, time.Now())
	run := newProcessorActivation(context.Background())
	run.cron.Start()
	defer run.cron.Stop()

	// Pre-populate a job that won't appear in the DB query.
	entryID, _ := run.cron.AddFunc("0 9 * * *", func() {})
	p.jobs[99] = jobEntry{entryID: entryID, activation: run, fingerprint: "old"}

	procStore.EXPECT().GetActiveSchedules(gomock.Any()).Return(nil, nil)

	assert.NoError(t, p.syncSchedules(context.Background(), run))

	p.mu.Lock()
	defer p.mu.Unlock()
	assert.Equal(t, 0, len(p.jobs))
}

func TestSyncSchedules_ReRegistersOnFingerprintChange(t *testing.T) {
	p, procStore, _, _, _ := newTestProcessor(t, time.Now())
	run := newProcessorActivation(context.Background())
	run.cron.Start()
	defer run.cron.Stop()

	// Pre-populate with old fingerprint.
	entryID, _ := run.cron.AddFunc("0 9 * * *", func() {})
	p.jobs[1] = jobEntry{entryID: entryID, activation: run, fingerprint: "old-fingerprint"}

	sched := &pb.Schedule{
		Id:           1,
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_RECURRING,
		StartDate:    "2026-04-01",
		StartTime:    "10:00",
		Timezone:     "UTC",
		Status:       pb.ScheduleStatus_SCHEDULE_STATUS_ACTIVE,
		Recurrence:   &pb.ScheduleRecurrence{Frequency: pb.RecurrenceFrequency_RECURRENCE_FREQUENCY_DAILY, Interval: 1},
	}

	procStore.EXPECT().GetActiveSchedules(gomock.Any()).Return([]interfaces.ScheduleWithOrg{
		{Schedule: sched, OrgID: 1},
	}, nil)

	assert.NoError(t, p.syncSchedules(context.Background(), run))

	p.mu.Lock()
	defer p.mu.Unlock()
	assert.Equal(t, 1, len(p.jobs))
	entry := p.jobs[1]
	assert.Equal(t, scheduleFingerprint(sched), entry.fingerprint)
	// Should have a new entryID (old one removed, new one registered).
	assert.NotEqual(t, entryID, entry.entryID)
}

func TestRemoveJobIfCurrent_SkipsReregistered(t *testing.T) {
	p, _, _, _, _ := newTestProcessor(t, time.Now())
	p.jobs[1] = jobEntry{isOneTime: true, generation: 2}

	p.removeJobIfCurrent(1, 1, true)

	p.mu.Lock()
	entry, exists := p.jobs[1]
	p.mu.Unlock()
	assert.True(t, exists)
	assert.Equal(t, uint64(2), entry.generation)

	p.removeJobIfCurrent(1, 2, true)

	p.mu.Lock()
	_, exists = p.jobs[1]
	p.mu.Unlock()
	assert.False(t, exists)
}

// --- scheduleFingerprint ---

func TestScheduleFingerprint(t *testing.T) {
	base := &pb.Schedule{
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_ONE_TIME,
		StartDate:    "2026-04-01",
		StartTime:    "09:00",
		Timezone:     "UTC",
	}
	fp1 := scheduleFingerprint(base)

	// Same fields → same fingerprint.
	same := &pb.Schedule{
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_ONE_TIME,
		StartDate:    "2026-04-01",
		StartTime:    "09:00",
		Timezone:     "UTC",
	}
	assert.Equal(t, fp1, scheduleFingerprint(same))

	// Changed start time → different fingerprint.
	diff := &pb.Schedule{
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_ONE_TIME,
		StartDate:    "2026-04-01",
		StartTime:    "10:00",
		Timezone:     "UTC",
	}
	assert.NotEqual(t, fp1, scheduleFingerprint(diff))

	// Recurring with recurrence fields → includes them.
	dayOfMonth := int32(15)
	rec := &pb.Schedule{
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_RECURRING,
		StartDate:    "2026-04-01",
		StartTime:    "09:00",
		Timezone:     "UTC",
		Recurrence: &pb.ScheduleRecurrence{
			Frequency:  pb.RecurrenceFrequency_RECURRENCE_FREQUENCY_MONTHLY,
			DayOfMonth: &dayOfMonth,
		},
	}
	fpRec := scheduleFingerprint(rec)
	assert.NotEqual(t, fp1, fpRec)

	// Same recurrence → same fingerprint.
	rec2 := &pb.Schedule{
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_RECURRING,
		StartDate:    "2026-04-01",
		StartTime:    "09:00",
		Timezone:     "UTC",
		Recurrence: &pb.ScheduleRecurrence{
			Frequency:  pb.RecurrenceFrequency_RECURRENCE_FREQUENCY_MONTHLY,
			DayOfMonth: &dayOfMonth,
		},
	}
	assert.Equal(t, fpRec, scheduleFingerprint(rec2))
}

// --- dispatch ---

func TestDispatch(t *testing.T) {
	tests := []struct {
		name   string
		action pb.ScheduleAction
		config *pb.PowerTargetConfig
		setup  func(*MockCommandDispatcher)
	}{
		{
			name:   "set_power_target_max",
			action: pb.ScheduleAction_SCHEDULE_ACTION_SET_POWER_TARGET,
			config: &pb.PowerTargetConfig{Mode: pb.PowerTargetMode_POWER_TARGET_MODE_MAX},
			setup: func(cmd *MockCommandDispatcher) {
				cmd.EXPECT().SetPowerTarget(gomock.Any(), gomock.Any(), commandpb.PerformanceMode_PERFORMANCE_MODE_MAXIMUM_HASHRATE).Return(nil, nil)
			},
		},
		{
			name:   "set_power_target_default",
			action: pb.ScheduleAction_SCHEDULE_ACTION_SET_POWER_TARGET,
			config: &pb.PowerTargetConfig{Mode: pb.PowerTargetMode_POWER_TARGET_MODE_DEFAULT},
			setup: func(cmd *MockCommandDispatcher) {
				cmd.EXPECT().SetPowerTarget(gomock.Any(), gomock.Any(), commandpb.PerformanceMode_PERFORMANCE_MODE_EFFICIENCY).Return(nil, nil)
			},
		},
		{
			name:   "reboot",
			action: pb.ScheduleAction_SCHEDULE_ACTION_REBOOT,
			setup: func(cmd *MockCommandDispatcher) {
				cmd.EXPECT().Reboot(gomock.Any(), gomock.Any()).Return(nil, nil)
			},
		},
		{
			name:   "sleep",
			action: pb.ScheduleAction_SCHEDULE_ACTION_SLEEP,
			setup: func(cmd *MockCommandDispatcher) {
				cmd.EXPECT().StopMining(gomock.Any(), gomock.Any()).Return(nil, nil)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, _, _, _, cmdSvc := newTestProcessor(t, time.Now())
			tt.setup(cmdSvc)

			sched := &pb.Schedule{Id: 1, Action: tt.action, ActionConfig: tt.config}
			_, err := p.dispatch(context.Background(), sched, &commandpb.DeviceSelector{})
			assert.NoError(t, err)
		})
	}
}

func TestDispatchUnspecifiedAction(t *testing.T) {
	p, _, _, _, _ := newTestProcessor(t, time.Now())
	sched := &pb.Schedule{Id: 1, Action: pb.ScheduleAction_SCHEDULE_ACTION_UNSPECIFIED}
	_, err := p.dispatch(context.Background(), sched, &commandpb.DeviceSelector{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "unspecified")
}

// --- resolveTargets ---

func TestResolveTargets_GroupErrorPropagates(t *testing.T) {
	p, _, targetStore, collectionStore, _ := newTestProcessor(t, time.Now())

	targetStore.EXPECT().GetScheduleTargets(gomock.Any(), gomock.Any(), gomock.Any()).Return([]*pb.ScheduleTarget{
		{TargetType: pb.ScheduleTargetType_SCHEDULE_TARGET_TYPE_GROUP, TargetId: "200"},
	}, nil)
	collectionStore.EXPECT().GetDeviceIdentifiersByDeviceSetID(gomock.Any(), int64(200), int64(1)).
		Return(nil, errors.New("db connection lost"))

	_, err := p.resolveTargets(context.Background(), &pb.Schedule{Id: 1}, int64(1))
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "group 200")
}

// Schedule-conflict filtering moved to command.ScheduleConflictFilter; the
// equivalent priority-semantics tests live in
// server/internal/domain/command/schedule_conflict_filter_test.go.

// --- executeSchedule ---

func TestExecuteSchedule_LinksOnlyDispatchedBatch(t *testing.T) {
	now := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)
	p, procStore, targetStore, _, cmdSvc := newTestProcessor(t, now)
	activityStore := withRecordingActivity(p)

	sched := &pb.Schedule{
		Id:           1,
		Name:         "test",
		Action:       pb.ScheduleAction_SCHEDULE_ACTION_REBOOT,
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_ONE_TIME,
		StartDate:    "2026-04-01",
		StartTime:    "10:00",
		Timezone:     "UTC",
		CreatedBy:    42,
	}

	procStore.EXPECT().SetScheduleRunning(gomock.Any(), int64(1)).Return(int64(1), nil)
	procStore.EXPECT().GetScheduleByID(gomock.Any(), int64(1)).Return(&interfaces.ScheduleWithOrg{Schedule: sched, OrgID: 1}, nil)
	targetStore.EXPECT().GetScheduleTargets(gomock.Any(), int64(1), int64(1)).Return([]*pb.ScheduleTarget{
		{TargetType: pb.ScheduleTargetType_SCHEDULE_TARGET_TYPE_MINER, TargetId: "miner-1"},
		{TargetType: pb.ScheduleTargetType_SCHEDULE_TARGET_TYPE_MINER, TargetId: "miner-2"},
	}, nil)
	cmdSvc.EXPECT().Reboot(gomock.Any(), gomock.Any()).Return(&commanddomain.CommandResult{
		BatchIdentifier: "reboot-batch", DispatchedCount: 1,
		Skipped: []commanddomain.SkippedDevice{{DeviceIdentifier: "miner-2", FilterName: commanddomain.ScheduleConflictFilterName}},
	}, nil)
	// One-time past → completed.
	procStore.EXPECT().UpdateScheduleAfterRun(gomock.Any(), int64(1), gomock.Any(), gomock.Nil(), statusCompleted).Return(nil)

	p.executeSchedule(context.Background(), 1)

	assertActivityLinks(t, activityStore, map[string]string{
		"schedule_executed": "reboot-batch", "schedule_conflict_skip": "", "schedule_completed": "",
	})
}

func TestExecuteSchedule_SkipsWhenNotActive(t *testing.T) {
	p, procStore, _, _, _ := newTestProcessor(t, time.Now())

	procStore.EXPECT().SetScheduleRunning(gomock.Any(), int64(1)).Return(int64(0), nil)
	// No further calls expected.

	p.executeSchedule(context.Background(), 1)
}

func TestExecuteSchedule_DispatchFailureReverts(t *testing.T) {
	now := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)
	p, procStore, targetStore, _, cmdSvc := newTestProcessor(t, now)

	sched := &pb.Schedule{
		Id:           1,
		Name:         "test",
		Action:       pb.ScheduleAction_SCHEDULE_ACTION_REBOOT,
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_ONE_TIME,
		StartDate:    "2026-04-01",
		StartTime:    "10:00",
		Timezone:     "UTC",
		CreatedBy:    42,
	}

	procStore.EXPECT().SetScheduleRunning(gomock.Any(), int64(1)).Return(int64(1), nil)
	procStore.EXPECT().GetScheduleByID(gomock.Any(), int64(1)).Return(&interfaces.ScheduleWithOrg{Schedule: sched, OrgID: 1}, nil)
	targetStore.EXPECT().GetScheduleTargets(gomock.Any(), int64(1), int64(1)).Return([]*pb.ScheduleTarget{
		{TargetType: pb.ScheduleTargetType_SCHEDULE_TARGET_TYPE_MINER, TargetId: "miner-1"},
	}, nil)
	cmdSvc.EXPECT().Reboot(gomock.Any(), gomock.Any()).Return(nil, errors.New("connection refused"))
	procStore.EXPECT().RevertScheduleToActive(gomock.Any(), int64(1)).Return(nil)
	// No UpdateScheduleAfterRun call expected.

	p.executeSchedule(context.Background(), 1)
}

func TestExecuteSchedule_DispatchFailureRevertFails_KeepsJob(t *testing.T) {
	now := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)
	p, procStore, targetStore, _, cmdSvc := newTestProcessor(t, now)
	run := newProcessorActivation(context.Background())
	run.cron.Start()
	defer run.cron.Stop()

	// Pre-register a job so we can verify it is NOT removed.
	entryID, _ := run.cron.AddFunc("0 10 * * *", func() {})
	p.jobs[1] = jobEntry{entryID: entryID, activation: run, fingerprint: "test"}

	sched := &pb.Schedule{
		Id:           1,
		Name:         "test",
		Action:       pb.ScheduleAction_SCHEDULE_ACTION_REBOOT,
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_ONE_TIME,
		StartDate:    "2026-04-01",
		StartTime:    "10:00",
		Timezone:     "UTC",
		CreatedBy:    42,
	}

	procStore.EXPECT().SetScheduleRunning(gomock.Any(), int64(1)).Return(int64(1), nil)
	procStore.EXPECT().GetScheduleByID(gomock.Any(), int64(1)).Return(&interfaces.ScheduleWithOrg{Schedule: sched, OrgID: 1}, nil)
	targetStore.EXPECT().GetScheduleTargets(gomock.Any(), int64(1), int64(1)).Return([]*pb.ScheduleTarget{
		{TargetType: pb.ScheduleTargetType_SCHEDULE_TARGET_TYPE_MINER, TargetId: "miner-1"},
	}, nil)
	cmdSvc.EXPECT().Reboot(gomock.Any(), gomock.Any()).Return(nil, errors.New("connection refused"))
	procStore.EXPECT().RevertScheduleToActive(gomock.Any(), int64(1)).Return(errors.New("db down"))
	// No removeJob expected because revert failed.

	p.executeSchedule(context.Background(), 1)

	p.mu.Lock()
	defer p.mu.Unlock()
	_, exists := p.jobs[1]
	assert.True(t, exists, "job should still exist when revert fails")
}

func TestExecuteSchedule_FullyContainerFilteredSkipsExecutionActivity(t *testing.T) {
	now := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)
	p, procStore, targetStore, _, cmdSvc := newTestProcessor(t, now)
	activityStore := withRecordingActivity(p)
	sched := &pb.Schedule{
		Id: 1, Name: "reboot", Action: pb.ScheduleAction_SCHEDULE_ACTION_REBOOT,
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_ONE_TIME,
		StartDate:    "2026-04-01", StartTime: "10:00", Timezone: "UTC", CreatedBy: 42,
	}
	procStore.EXPECT().SetScheduleRunning(gomock.Any(), int64(1)).Return(int64(1), nil)
	procStore.EXPECT().GetScheduleByID(gomock.Any(), int64(1)).Return(&interfaces.ScheduleWithOrg{Schedule: sched, OrgID: 1}, nil)
	targetStore.EXPECT().GetScheduleTargets(gomock.Any(), int64(1), int64(1)).Return([]*pb.ScheduleTarget{
		{TargetType: pb.ScheduleTargetType_SCHEDULE_TARGET_TYPE_MINER, TargetId: "ct1"},
	}, nil)
	cmdSvc.EXPECT().Reboot(gomock.Any(), gomock.Any()).Return(&commanddomain.CommandResult{
		Skipped: []commanddomain.SkippedDevice{{DeviceIdentifier: "ct1", FilterName: commanddomain.ScheduleContainerFilterName}},
	}, nil)
	procStore.EXPECT().UpdateScheduleAfterRun(gomock.Any(), int64(1), gomock.Any(), gomock.Nil(), statusCompleted).Return(nil)

	p.executeSchedule(context.Background(), 1)

	assertActivityLinks(t, activityStore, map[string]string{"schedule_container_skip": "", "schedule_completed": ""})
}

// Only the container command checks the site, so the general command must not reach a container.
func TestExecuteSchedule_SleepSendsEachContainerItsOwnCommand(t *testing.T) {
	now := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)
	p, procStore, targetStore, _, cmdSvc := newTestProcessor(t, now)
	activityStore := withRecordingActivity(p)
	sched := &pb.Schedule{
		Id: 1, Name: "night", Action: pb.ScheduleAction_SCHEDULE_ACTION_SLEEP,
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_ONE_TIME,
		StartDate:    "2026-04-01", StartTime: "10:00", Timezone: "UTC", CreatedBy: 42,
	}
	procStore.EXPECT().SetScheduleRunning(gomock.Any(), int64(1)).Return(int64(1), nil)
	procStore.EXPECT().GetScheduleByID(gomock.Any(), int64(1)).Return(&interfaces.ScheduleWithOrg{Schedule: sched, OrgID: 1}, nil)
	targetStore.EXPECT().GetScheduleTargets(gomock.Any(), int64(1), int64(1)).Return([]*pb.ScheduleTarget{
		{TargetType: pb.ScheduleTargetType_SCHEDULE_TARGET_TYPE_MINER, TargetId: "rig"},
	}, nil)
	container := func(identifier string) commanddomain.SkippedDevice {
		return commanddomain.SkippedDevice{DeviceIdentifier: identifier, DeviceName: "CT1 " + identifier, FilterName: commanddomain.ScheduleContainerFilterName}
	}
	curtailed := commanddomain.SkippedDevice{DeviceIdentifier: "curtailed", FilterName: commanddomain.CurtailmentActiveFilterName}
	cmdSvc.EXPECT().StopMining(gomock.Any(), gomock.Any()).Return(&commanddomain.CommandResult{
		BatchIdentifier: "miners", DispatchedCount: 3,
		Skipped: []commanddomain.SkippedDevice{container("ready"), container("curtailed"), container("denied"), container("moved"), container("broken"), container("recovered")},
	}, nil)
	internal := fleeterror.NewInternalError("private database detail")
	p.containerSleepRetryDelay = 0
	cmdSvc.EXPECT().SleepContainer(gomock.Any(), "ready").Return(&commanddomain.CommandResult{BatchIdentifier: "container", DispatchedCount: 1}, nil)
	cmdSvc.EXPECT().SleepContainer(gomock.Any(), "curtailed").Return(&commanddomain.CommandResult{Skipped: []commanddomain.SkippedDevice{curtailed}}, nil)
	cmdSvc.EXPECT().SleepContainer(gomock.Any(), "denied").Return(nil, fleeterror.NewForbiddenError("no permission at the site"))
	cmdSvc.EXPECT().SleepContainer(gomock.Any(), "moved").Return(nil, fleeterror.NewForbiddenError("no permission at the site"))
	cmdSvc.EXPECT().SleepContainer(gomock.Any(), "broken").Return(nil, internal).Times(containerSleepAttempts)
	gomock.InOrder(
		cmdSvc.EXPECT().SleepContainer(gomock.Any(), "recovered").Return(nil, internal),
		cmdSvc.EXPECT().SleepContainer(gomock.Any(), "recovered").Return(&commanddomain.CommandResult{BatchIdentifier: "recovered", DispatchedCount: 1}, nil),
	)
	procStore.EXPECT().UpdateScheduleAfterRun(gomock.Any(), int64(1), gomock.Any(), gomock.Nil(), statusCompleted).Return(nil)

	p.executeSchedule(context.Background(), 1)

	var logged []string
	for _, event := range activityStore.inserts {
		logged = append(logged, fmt.Sprintf("%s [%v]", event.Description, event.Metadata["results_batch_id"]))
	}
	assert.Equal(t, []string{
		`Schedule "night" skipped 1 miners locked by an active curtailment event [<nil>]`,
		`Schedule "night" skipped CT1 broken: internal error [<nil>]`,
		`Schedule "night" skipped CT1 denied, CT1 moved: no permission at the site [<nil>]`,
		`Schedule "night" completed (no future runs remain) [<nil>]`,
		`Schedule "night" dispatched the "sleep" command. Device count: 3 [miners]`,
		`Schedule "night" dispatched the "sleep" command. Device count: 1 [container]`,
		`Schedule "night" dispatched the "sleep" command. Device count: 1 [recovered]`,
	}, logged)
}

func TestExecuteSchedule_FullyConflictFilteredSkipsExecutionActivity(t *testing.T) {
	now := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)
	p, procStore, targetStore, _, cmdSvc := newTestProcessor(t, now)
	activityStore := withRecordingActivity(p)

	sched := &pb.Schedule{
		Id:           1,
		Name:         "power",
		Action:       pb.ScheduleAction_SCHEDULE_ACTION_SET_POWER_TARGET,
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_ONE_TIME,
		StartDate:    "2026-04-01",
		StartTime:    "10:00",
		Timezone:     "UTC",
		CreatedBy:    42,
	}

	procStore.EXPECT().SetScheduleRunning(gomock.Any(), int64(1)).Return(int64(1), nil)
	procStore.EXPECT().GetScheduleByID(gomock.Any(), int64(1)).Return(&interfaces.ScheduleWithOrg{Schedule: sched, OrgID: 1}, nil)
	targetStore.EXPECT().GetScheduleTargets(gomock.Any(), int64(1), int64(1)).Return([]*pb.ScheduleTarget{
		{TargetType: pb.ScheduleTargetType_SCHEDULE_TARGET_TYPE_MINER, TargetId: "miner-1"},
	}, nil)
	cmdSvc.EXPECT().SetPowerTarget(gomock.Any(), gomock.Any(), revertPerformanceMode).Return(&commanddomain.CommandResult{
		Skipped: []commanddomain.SkippedDevice{{DeviceIdentifier: "miner-1", FilterName: commanddomain.ScheduleConflictFilterName}},
	}, nil)
	procStore.EXPECT().UpdateScheduleAfterRun(gomock.Any(), int64(1), gomock.Any(), gomock.Nil(), statusCompleted).Return(nil)

	p.executeSchedule(context.Background(), 1)

	assert.Equal(t, 1, countActivityType(activityStore, "schedule_conflict_skip"))
	assert.Equal(t, 0, countActivityType(activityStore, "schedule_executed"))
}

func TestExecuteSchedule_FullyCurtailmentSkippedEmitsCurtailmentActivity(t *testing.T) {
	now := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)
	p, procStore, targetStore, _, cmdSvc := newTestProcessor(t, now)
	activityStore := withRecordingActivity(p)

	sched := &pb.Schedule{
		Id:           1,
		Name:         "power",
		Action:       pb.ScheduleAction_SCHEDULE_ACTION_SET_POWER_TARGET,
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_ONE_TIME,
		StartDate:    "2026-04-01",
		StartTime:    "10:00",
		Timezone:     "UTC",
		CreatedBy:    42,
	}

	procStore.EXPECT().SetScheduleRunning(gomock.Any(), int64(1)).Return(int64(1), nil)
	procStore.EXPECT().GetScheduleByID(gomock.Any(), int64(1)).Return(&interfaces.ScheduleWithOrg{Schedule: sched, OrgID: 1}, nil)
	targetStore.EXPECT().GetScheduleTargets(gomock.Any(), int64(1), int64(1)).Return([]*pb.ScheduleTarget{
		{TargetType: pb.ScheduleTargetType_SCHEDULE_TARGET_TYPE_MINER, TargetId: "miner-1"},
	}, nil)
	cmdSvc.EXPECT().SetPowerTarget(gomock.Any(), gomock.Any(), revertPerformanceMode).Return(&commanddomain.CommandResult{
		Skipped: []commanddomain.SkippedDevice{{DeviceIdentifier: "miner-1", FilterName: commanddomain.CurtailmentActiveFilterName}},
	}, nil)
	procStore.EXPECT().UpdateScheduleAfterRun(gomock.Any(), int64(1), gomock.Any(), gomock.Nil(), statusCompleted).Return(nil)

	p.executeSchedule(context.Background(), 1)

	assert.Equal(t, 1, countActivityType(activityStore, "schedule_skipped_due_to_curtailment"))
	assert.Equal(t, 0, countActivityType(activityStore, "schedule_executed"))
	assert.Equal(t, 0, countActivityType(activityStore, "schedule_conflict_skip"))
}

func TestExecuteSchedule_NonConflictZeroDispatchLogsExecution(t *testing.T) {
	now := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)
	p, procStore, targetStore, _, cmdSvc := newTestProcessor(t, now)
	activityStore := withRecordingActivity(p)

	sched := &pb.Schedule{
		Id:           1,
		Name:         "power",
		Action:       pb.ScheduleAction_SCHEDULE_ACTION_SET_POWER_TARGET,
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_ONE_TIME,
		StartDate:    "2026-04-01",
		StartTime:    "10:00",
		Timezone:     "UTC",
		CreatedBy:    42,
	}

	procStore.EXPECT().SetScheduleRunning(gomock.Any(), int64(1)).Return(int64(1), nil)
	procStore.EXPECT().GetScheduleByID(gomock.Any(), int64(1)).Return(&interfaces.ScheduleWithOrg{Schedule: sched, OrgID: 1}, nil)
	targetStore.EXPECT().GetScheduleTargets(gomock.Any(), int64(1), int64(1)).Return([]*pb.ScheduleTarget{
		{TargetType: pb.ScheduleTargetType_SCHEDULE_TARGET_TYPE_MINER, TargetId: "miner-1"},
	}, nil)
	// The miner resolved at expansion but was gone by command admission.
	cmdSvc.EXPECT().SetPowerTarget(gomock.Any(), gomock.Any(), revertPerformanceMode).Return(&commanddomain.CommandResult{}, nil)
	procStore.EXPECT().UpdateScheduleAfterRun(gomock.Any(), int64(1), gomock.Any(), gomock.Nil(), statusCompleted).Return(nil)

	p.executeSchedule(context.Background(), 1)

	assertActivityLinks(t, activityStore, map[string]string{"schedule_executed": "", "schedule_completed": ""})
}

func TestExecuteSchedule_UnresolvedTargetsSkipDispatch(t *testing.T) {
	for _, tc := range []struct {
		name   string
		target *pb.ScheduleTarget
	}{
		{name: "miner not owned or deleted", target: &pb.ScheduleTarget{TargetType: pb.ScheduleTargetType_SCHEDULE_TARGET_TYPE_MINER, TargetId: "deleted-miner"}},
		{name: "rack with no devices", target: &pb.ScheduleTarget{TargetType: pb.ScheduleTargetType_SCHEDULE_TARGET_TYPE_RACK, TargetId: "100"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)
			p, procStore, targetStore, collectionStore, _ := newTestProcessor(t, now)
			withOwnedMiners(t, p)
			activityStore := withRecordingActivity(p)

			sched := &pb.Schedule{
				Id:           1,
				Name:         "power",
				Action:       pb.ScheduleAction_SCHEDULE_ACTION_SET_POWER_TARGET,
				ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_ONE_TIME,
				StartDate:    "2026-04-01",
				StartTime:    "10:00",
				Timezone:     "UTC",
				CreatedBy:    42,
			}

			procStore.EXPECT().SetScheduleRunning(gomock.Any(), int64(1)).Return(int64(1), nil)
			procStore.EXPECT().GetScheduleByID(gomock.Any(), int64(1)).Return(&interfaces.ScheduleWithOrg{Schedule: sched, OrgID: 1}, nil)
			targetStore.EXPECT().GetScheduleTargets(gomock.Any(), int64(1), int64(1)).Return([]*pb.ScheduleTarget{tc.target}, nil)
			collectionStore.EXPECT().GetDeviceIdentifiersByDeviceSetID(gomock.Any(), int64(100), int64(1)).Return(nil, nil).AnyTimes()
			procStore.EXPECT().UpdateScheduleAfterRun(gomock.Any(), int64(1), gomock.Any(), gomock.Nil(), statusCompleted).Return(nil)

			p.executeSchedule(context.Background(), 1)

			assertActivityLinks(t, activityStore, map[string]string{"schedule_completed": ""})
		})
	}
}

// --- updateAfterRun ---

func TestUpdateAfterRun_RecurringStaysActive(t *testing.T) {
	now := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)
	p, procStore, _, _, _ := newTestProcessor(t, now)

	sched := &pb.Schedule{
		Id:           1,
		Action:       pb.ScheduleAction_SCHEDULE_ACTION_REBOOT,
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_RECURRING,
		StartDate:    "2026-04-01",
		StartTime:    "10:00",
		Timezone:     "UTC",
		Recurrence: &pb.ScheduleRecurrence{
			Frequency: pb.RecurrenceFrequency_RECURRENCE_FREQUENCY_DAILY,
			Interval:  1,
		},
	}

	// Recurring with no end_date → next run tomorrow, status active.
	procStore.EXPECT().UpdateScheduleAfterRun(gomock.Any(), int64(1), gomock.Any(), gomock.Not(gomock.Nil()), statusActive).Return(nil)

	p.updateAfterRunWithGeneration(context.Background(), sched, int64(1), now, 0, false)
}

func TestUpdateAfterRun_OneTimeCompletes(t *testing.T) {
	now := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)
	p, procStore, _, _, _ := newTestProcessor(t, now)

	sched := &pb.Schedule{
		Id:           1,
		Action:       pb.ScheduleAction_SCHEDULE_ACTION_REBOOT,
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_ONE_TIME,
		StartDate:    "2026-04-01",
		StartTime:    "10:00",
		Timezone:     "UTC",
	}

	// One-time past start → nil next run → completed.
	procStore.EXPECT().UpdateScheduleAfterRun(gomock.Any(), int64(1), gomock.Any(), gomock.Nil(), statusCompleted).Return(nil)

	p.updateAfterRunWithGeneration(context.Background(), sched, int64(1), now, 0, false)
}

func TestUpdateAfterRun_PowerTargetWindowStaysRunning(t *testing.T) {
	now := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)
	p, procStore, _, _, _ := newTestProcessor(t, now)

	sched := &pb.Schedule{
		Id:           1,
		Action:       pb.ScheduleAction_SCHEDULE_ACTION_SET_POWER_TARGET,
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_RECURRING,
		StartDate:    "2026-04-01",
		StartTime:    "10:00",
		EndTime:      "18:00",
		Timezone:     "UTC",
		Recurrence: &pb.ScheduleRecurrence{
			Frequency: pb.RecurrenceFrequency_RECURRENCE_FREQUENCY_DAILY,
			Interval:  1,
		},
	}

	// Power target with end_time → stays running.
	procStore.EXPECT().UpdateScheduleAfterRun(gomock.Any(), int64(1), gomock.Any(), gomock.Any(), statusRunning).Return(nil)

	p.updateAfterRunWithGeneration(context.Background(), sched, int64(1), now, 0, false)
}

func TestUpdateAfterRun_UpdateFailsRevertFails_KeepsJob(t *testing.T) {
	now := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)
	p, procStore, _, _, _ := newTestProcessor(t, now)
	run := newProcessorActivation(context.Background())
	run.cron.Start()
	defer run.cron.Stop()

	entryID, _ := run.cron.AddFunc("0 10 * * *", func() {})
	p.jobs[1] = jobEntry{entryID: entryID, activation: run, fingerprint: "test"}

	sched := &pb.Schedule{
		Id:           1,
		Action:       pb.ScheduleAction_SCHEDULE_ACTION_REBOOT,
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_RECURRING,
		StartDate:    "2026-04-01",
		StartTime:    "10:00",
		Timezone:     "UTC",
		Recurrence: &pb.ScheduleRecurrence{
			Frequency: pb.RecurrenceFrequency_RECURRENCE_FREQUENCY_DAILY,
			Interval:  1,
		},
	}

	procStore.EXPECT().UpdateScheduleAfterRun(gomock.Any(), int64(1), gomock.Any(), gomock.Any(), statusActive).Return(errors.New("db down"))
	procStore.EXPECT().RevertScheduleToActive(gomock.Any(), int64(1)).Return(errors.New("db down"))

	p.updateAfterRunWithGeneration(context.Background(), sched, int64(1), now, 0, true)

	p.mu.Lock()
	defer p.mu.Unlock()
	_, exists := p.jobs[1]
	assert.True(t, exists, "job should still exist when revert fails")
}

func TestUpdateAfterRun_UpdateFails_DoesNotRemoveReregisteredJob(t *testing.T) {
	now := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)
	p, procStore, _, _, _ := newTestProcessor(t, now)
	p.jobs[1] = jobEntry{isOneTime: true, generation: 2}

	sched := &pb.Schedule{
		Id:           1,
		Action:       pb.ScheduleAction_SCHEDULE_ACTION_REBOOT,
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_RECURRING,
		StartDate:    "2026-04-01",
		StartTime:    "10:00",
		Timezone:     "UTC",
		Recurrence: &pb.ScheduleRecurrence{
			Frequency: pb.RecurrenceFrequency_RECURRENCE_FREQUENCY_DAILY,
			Interval:  1,
		},
	}

	procStore.EXPECT().UpdateScheduleAfterRun(gomock.Any(), int64(1), gomock.Any(), gomock.Any(), statusActive).Return(errors.New("db down"))
	procStore.EXPECT().RevertScheduleToActive(gomock.Any(), int64(1)).Return(nil)

	p.updateAfterRunWithGeneration(context.Background(), sched, int64(1), now, 1, true)

	p.mu.Lock()
	entry, exists := p.jobs[1]
	p.mu.Unlock()
	assert.True(t, exists, "newer job should not be removed by stale retry cleanup")
	assert.Equal(t, uint64(2), entry.generation)
}

// --- transitionToCompleted ---

func TestTransitionToCompleted_UpdateFailsRevertFails_KeepsJob(t *testing.T) {
	now := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)
	p, procStore, _, _, _ := newTestProcessor(t, now)
	run := newProcessorActivation(context.Background())
	run.cron.Start()
	defer run.cron.Stop()

	entryID, _ := run.cron.AddFunc("0 10 * * *", func() {})
	p.jobs[1] = jobEntry{entryID: entryID, activation: run, fingerprint: "test"}

	sched := &pb.Schedule{
		Id:           1,
		Action:       pb.ScheduleAction_SCHEDULE_ACTION_REBOOT,
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_RECURRING,
		StartDate:    "2026-03-01",
		StartTime:    "10:00",
		EndDate:      "2026-03-31",
		Timezone:     "UTC",
		Recurrence: &pb.ScheduleRecurrence{
			Frequency: pb.RecurrenceFrequency_RECURRENCE_FREQUENCY_DAILY,
			Interval:  1,
		},
	}

	procStore.EXPECT().UpdateScheduleAfterRun(gomock.Any(), int64(1), gomock.Any(), gomock.Nil(), statusCompleted).Return(errors.New("db down"))
	procStore.EXPECT().RevertScheduleToActive(gomock.Any(), int64(1)).Return(errors.New("db down"))

	p.transitionToCompletedWithGeneration(context.Background(), sched, int64(1), now, 0, true)

	p.mu.Lock()
	defer p.mu.Unlock()
	_, exists := p.jobs[1]
	assert.True(t, exists, "job should still exist when revert fails")
}

func TestTransitionToCompleted_UpdateFails_DoesNotRemoveReregisteredJob(t *testing.T) {
	now := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)
	p, procStore, _, _, _ := newTestProcessor(t, now)
	p.jobs[1] = jobEntry{isOneTime: true, generation: 2}

	sched := &pb.Schedule{
		Id:           1,
		Action:       pb.ScheduleAction_SCHEDULE_ACTION_REBOOT,
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_RECURRING,
		StartDate:    "2026-03-01",
		StartTime:    "10:00",
		EndDate:      "2026-03-31",
		Timezone:     "UTC",
		Recurrence: &pb.ScheduleRecurrence{
			Frequency: pb.RecurrenceFrequency_RECURRENCE_FREQUENCY_DAILY,
			Interval:  1,
		},
	}

	procStore.EXPECT().UpdateScheduleAfterRun(gomock.Any(), int64(1), gomock.Any(), gomock.Nil(), statusCompleted).Return(errors.New("db down"))
	procStore.EXPECT().RevertScheduleToActive(gomock.Any(), int64(1)).Return(nil)

	p.transitionToCompletedWithGeneration(context.Background(), sched, int64(1), now, 1, true)

	p.mu.Lock()
	entry, exists := p.jobs[1]
	p.mu.Unlock()
	assert.True(t, exists, "newer job should not be removed by stale retry cleanup")
	assert.Equal(t, uint64(2), entry.generation)
}

// --- checkEndOfWindow ---

func TestCheckEndOfWindow_RevertsExpiredWindow(t *testing.T) {
	// Schedule ran at 09:00, end_time is 17:00, now is 17:30.
	now := time.Date(2026, 4, 1, 17, 30, 0, 0, time.UTC)
	p, procStore, targetStore, _, cmdSvc := newTestProcessor(t, now)

	lastRun := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)
	sched := &pb.Schedule{
		Id:           1,
		Name:         "power-sched",
		Action:       pb.ScheduleAction_SCHEDULE_ACTION_SET_POWER_TARGET,
		Status:       pb.ScheduleStatus_SCHEDULE_STATUS_RUNNING,
		StartTime:    "09:00",
		EndTime:      "17:00",
		StartDate:    "2026-04-01",
		Timezone:     "UTC",
		LastRunAt:    timestamppb.New(lastRun),
		CreatedBy:    42,
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_RECURRING,
		Recurrence:   &pb.ScheduleRecurrence{Frequency: pb.RecurrenceFrequency_RECURRENCE_FREQUENCY_DAILY, Interval: 1},
	}

	procStore.EXPECT().GetActiveSchedules(gomock.Any()).Return([]interfaces.ScheduleWithOrg{
		{Schedule: sched, OrgID: 1},
	}, nil)
	targetStore.EXPECT().GetScheduleTargets(gomock.Any(), int64(1), int64(1)).Return([]*pb.ScheduleTarget{
		{TargetType: pb.ScheduleTargetType_SCHEDULE_TARGET_TYPE_MINER, TargetId: "miner-1"},
	}, nil)
	cmdSvc.EXPECT().SetPowerTarget(gomock.Any(), gomock.Any(), revertPerformanceMode).Return(nil, nil)
	// Recurring → reverts to active with next run.
	procStore.EXPECT().UpdateScheduleAfterRun(gomock.Any(), int64(1), gomock.Nil(), gomock.Not(gomock.Nil()), statusActive).Return(nil)

	p.checkEndOfWindow(context.Background())
}

func TestCheckEndOfWindow_UnresolvedTargetsRevertWithoutDispatch(t *testing.T) {
	now := time.Date(2026, 4, 1, 17, 30, 0, 0, time.UTC)
	p, procStore, targetStore, _, _ := newTestProcessor(t, now)
	withOwnedMiners(t, p)
	activityStore := withRecordingActivity(p)

	sched := &pb.Schedule{
		Id:           1,
		Name:         "power-sched",
		Action:       pb.ScheduleAction_SCHEDULE_ACTION_SET_POWER_TARGET,
		Status:       pb.ScheduleStatus_SCHEDULE_STATUS_RUNNING,
		StartTime:    "09:00",
		EndTime:      "17:00",
		StartDate:    "2026-04-01",
		Timezone:     "UTC",
		LastRunAt:    timestamppb.New(time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)),
		CreatedBy:    42,
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_RECURRING,
		Recurrence:   &pb.ScheduleRecurrence{Frequency: pb.RecurrenceFrequency_RECURRENCE_FREQUENCY_DAILY, Interval: 1},
	}

	procStore.EXPECT().GetActiveSchedules(gomock.Any()).Return([]interfaces.ScheduleWithOrg{
		{Schedule: sched, OrgID: 1},
	}, nil)
	targetStore.EXPECT().GetScheduleTargets(gomock.Any(), int64(1), int64(1)).Return([]*pb.ScheduleTarget{
		{TargetType: pb.ScheduleTargetType_SCHEDULE_TARGET_TYPE_MINER, TargetId: "deleted-miner"},
	}, nil)
	procStore.EXPECT().UpdateScheduleAfterRun(gomock.Any(), int64(1), gomock.Nil(), gomock.Not(gomock.Nil()), statusActive).Return(nil)

	p.checkEndOfWindow(context.Background())

	assertActivityLinks(t, activityStore, map[string]string{"schedule_window_ended": ""})
	assert.Contains(t, activityStore.inserts[0].Description, "no command was dispatched")
}

func TestCheckEndOfWindow_OvernightWindowNotExpired(t *testing.T) {
	// Schedule started at 22:00, end_time is 06:00 (overnight), now is 23:00 same night.
	now := time.Date(2026, 4, 1, 23, 0, 0, 0, time.UTC)
	p, procStore, _, _, _ := newTestProcessor(t, now)

	lastRun := time.Date(2026, 4, 1, 22, 0, 0, 0, time.UTC)
	sched := &pb.Schedule{
		Id:           1,
		Action:       pb.ScheduleAction_SCHEDULE_ACTION_SET_POWER_TARGET,
		Status:       pb.ScheduleStatus_SCHEDULE_STATUS_RUNNING,
		StartTime:    "22:00",
		EndTime:      "06:00",
		StartDate:    "2026-04-01",
		Timezone:     "UTC",
		LastRunAt:    timestamppb.New(lastRun),
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_RECURRING,
		Recurrence:   &pb.ScheduleRecurrence{Frequency: pb.RecurrenceFrequency_RECURRENCE_FREQUENCY_DAILY, Interval: 1},
	}

	procStore.EXPECT().GetActiveSchedules(gomock.Any()).Return([]interfaces.ScheduleWithOrg{
		{Schedule: sched, OrgID: 1},
	}, nil)
	// No revert calls expected — window hasn't expired yet.

	p.checkEndOfWindow(context.Background())
}

func TestCheckEndOfWindow_OvernightWindowExpired(t *testing.T) {
	// Schedule started at 22:00, end_time is 06:00, now is 06:30 next morning.
	now := time.Date(2026, 4, 2, 6, 30, 0, 0, time.UTC)
	p, procStore, targetStore, _, cmdSvc := newTestProcessor(t, now)

	lastRun := time.Date(2026, 4, 1, 22, 0, 0, 0, time.UTC)
	sched := &pb.Schedule{
		Id:           1,
		Name:         "overnight",
		Action:       pb.ScheduleAction_SCHEDULE_ACTION_SET_POWER_TARGET,
		Status:       pb.ScheduleStatus_SCHEDULE_STATUS_RUNNING,
		StartTime:    "22:00",
		EndTime:      "06:00",
		StartDate:    "2026-04-01",
		Timezone:     "UTC",
		LastRunAt:    timestamppb.New(lastRun),
		CreatedBy:    42,
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_RECURRING,
		Recurrence:   &pb.ScheduleRecurrence{Frequency: pb.RecurrenceFrequency_RECURRENCE_FREQUENCY_DAILY, Interval: 1},
	}

	procStore.EXPECT().GetActiveSchedules(gomock.Any()).Return([]interfaces.ScheduleWithOrg{
		{Schedule: sched, OrgID: 1},
	}, nil)
	targetStore.EXPECT().GetScheduleTargets(gomock.Any(), int64(1), int64(1)).Return([]*pb.ScheduleTarget{
		{TargetType: pb.ScheduleTargetType_SCHEDULE_TARGET_TYPE_MINER, TargetId: "miner-1"},
	}, nil)
	cmdSvc.EXPECT().SetPowerTarget(gomock.Any(), gomock.Any(), revertPerformanceMode).Return(nil, nil)
	procStore.EXPECT().UpdateScheduleAfterRun(gomock.Any(), int64(1), gomock.Nil(), gomock.Any(), statusActive).Return(nil)

	p.checkEndOfWindow(context.Background())
}

func TestCheckEndOfWindow_FailedRevertRetries(t *testing.T) {
	// Revert dispatch fails → schedule stays running (no status update).
	now := time.Date(2026, 4, 1, 17, 30, 0, 0, time.UTC)
	p, procStore, targetStore, _, cmdSvc := newTestProcessor(t, now)

	lastRun := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)
	sched := &pb.Schedule{
		Id:           1,
		Name:         "power-sched",
		Action:       pb.ScheduleAction_SCHEDULE_ACTION_SET_POWER_TARGET,
		Status:       pb.ScheduleStatus_SCHEDULE_STATUS_RUNNING,
		StartTime:    "09:00",
		EndTime:      "17:00",
		StartDate:    "2026-04-01",
		Timezone:     "UTC",
		LastRunAt:    timestamppb.New(lastRun),
		CreatedBy:    42,
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_RECURRING,
		Recurrence:   &pb.ScheduleRecurrence{Frequency: pb.RecurrenceFrequency_RECURRENCE_FREQUENCY_DAILY, Interval: 1},
	}

	procStore.EXPECT().GetActiveSchedules(gomock.Any()).Return([]interfaces.ScheduleWithOrg{
		{Schedule: sched, OrgID: 1},
	}, nil)
	targetStore.EXPECT().GetScheduleTargets(gomock.Any(), int64(1), int64(1)).Return([]*pb.ScheduleTarget{
		{TargetType: pb.ScheduleTargetType_SCHEDULE_TARGET_TYPE_MINER, TargetId: "miner-1"},
	}, nil)
	cmdSvc.EXPECT().SetPowerTarget(gomock.Any(), gomock.Any(), revertPerformanceMode).Return(nil, errors.New("timeout"))
	// No UpdateScheduleAfterRun — stays running for retry.

	p.checkEndOfWindow(context.Background())
}

func TestCheckEndOfWindow_StateWriteFailureLogsOnlyDispatchedBatches(t *testing.T) {
	now := time.Date(2026, 4, 1, 17, 30, 0, 0, time.UTC)
	p, procStore, targetStore, _, cmdSvc := newTestProcessor(t, now)
	activityStore := withRecordingActivity(p)

	lastRun := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)
	sched := &pb.Schedule{
		Id:           1,
		Name:         "power-sched",
		Action:       pb.ScheduleAction_SCHEDULE_ACTION_SET_POWER_TARGET,
		Status:       pb.ScheduleStatus_SCHEDULE_STATUS_RUNNING,
		StartTime:    "09:00",
		EndTime:      "17:00",
		StartDate:    "2026-04-01",
		Timezone:     "UTC",
		LastRunAt:    timestamppb.New(lastRun),
		CreatedBy:    42,
		ScheduleType: pb.ScheduleType_SCHEDULE_TYPE_RECURRING,
		Recurrence:   &pb.ScheduleRecurrence{Frequency: pb.RecurrenceFrequency_RECURRENCE_FREQUENCY_DAILY, Interval: 1},
	}

	procStore.EXPECT().GetActiveSchedules(gomock.Any()).Return([]interfaces.ScheduleWithOrg{
		{Schedule: sched, OrgID: 1},
	}, nil).Times(2)
	targetStore.EXPECT().GetScheduleTargets(gomock.Any(), int64(1), int64(1)).Return([]*pb.ScheduleTarget{
		{TargetType: pb.ScheduleTargetType_SCHEDULE_TARGET_TYPE_MINER, TargetId: "miner-1"},
	}, nil).Times(2)
	cmdSvc.EXPECT().SetPowerTarget(gomock.Any(), gomock.Any(), revertPerformanceMode).Return(nil, nil)
	cmdSvc.EXPECT().SetPowerTarget(gomock.Any(), gomock.Any(), revertPerformanceMode).Return(&commanddomain.CommandResult{
		BatchIdentifier: "restore-batch", DispatchedCount: 1,
	}, nil)
	procStore.EXPECT().UpdateScheduleAfterRun(gomock.Any(), int64(1), gomock.Nil(), gomock.Any(), statusActive).
		Return(errors.New("db down")).Times(2)

	p.checkEndOfWindow(context.Background())
	assert.Equal(t, 0, len(activityStore.inserts))

	p.checkEndOfWindow(context.Background())
	assertActivityLinks(t, activityStore, map[string]string{"schedule_window_ended": "restore-batch"})
}
