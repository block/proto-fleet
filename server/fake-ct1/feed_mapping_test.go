package main

import (
	"net"
	"net/http"
	"testing"
	"time"

	"connectrpc.com/connect"
	mdk "github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2"
	"github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2/mdkv2connect"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

func mappingConfig() *mdk.FeedMappingRunConfig {
	return &mdk.FeedMappingRunConfig{ConfirmPowerCycle: true, RestoreAllOn: true}
}

func unlocatedCount(s *ContainerState) int {
	count := 0
	for _, tank := range s.containerMapDTO().ContainerMap.Tanks {
		if tank.ID == 0 {
			for _, module := range tank.Modules {
				count += len(module.Slots)
			}
		}
	}
	return count
}

func TestFeedMappingLifecycleAcrossTransports(t *testing.T) {
	srv, s := newConnectTestServer(t)
	s.Config.UnlocatedBoards = -1
	client := mdkv2connect.NewFeedMappingServiceClient(http.DefaultClient, srv.URL)
	now := s.StartTime
	s.now = func() time.Time { return now }
	advance := func(steps int) {
		s.mu.Lock()
		defer s.mu.Unlock()
		now = s.StartTime.Add(time.Duration(steps) * mappingPhaseDuration)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := newGRPCServer(s)
	t.Cleanup(server.Stop)
	go func() { _ = server.Serve(listener) }()
	conn, err := grpc.NewClient(listener.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	native := mdk.NewFeedMappingServiceClient(conn)
	ctx := t.Context()

	report, err := client.GetFeedMappingReport(ctx, connect.NewRequest(&mdk.GetFeedMappingReportRequest{}))
	if err != nil || report.Msg.GetWiring().GetMode() != "manual" || report.Msg.GetReport() == nil {
		t.Fatalf("report: %v, %v", report, err)
	}
	plan, err := client.PlanFeedMappingRun(ctx, connect.NewRequest(&mdk.PlanFeedMappingRunRequest{Config: mappingConfig()}))
	if err != nil || !plan.Msg.GetPlan().GetDryRun() || len(plan.Msg.Plan.Feeds) != len(s.Modules) {
		t.Fatalf("plan: %v, %v", plan, err)
	}
	if s.mappingActive() || unlocatedCount(s) != s.BoardCount() {
		t.Fatal("planning mutated state")
	}
	_, err = native.GetActiveFeedMappingRun(ctx, &mdk.GetActiveFeedMappingRunRequest{})
	if status.Code(err) != codes.NotFound {
		t.Fatalf("active before start: %v", err)
	}
	started, err := client.StartFeedMappingRun(ctx, connect.NewRequest(&mdk.StartFeedMappingRunRequest{Config: mappingConfig()}))
	if err != nil {
		t.Fatal(err)
	}
	id := started.Msg.RunId
	_, err = client.StartFeedMappingRun(ctx, connect.NewRequest(&mdk.StartFeedMappingRunRequest{Config: mappingConfig()}))
	if connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("duplicate start: %v", err)
	}
	_, err = mdk.NewMiningServiceClient(conn).StartMining(ctx, &mdk.StartMiningRequest{})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("conflicting mining write: %v", err)
	}
	for _, phase := range []struct {
		step int
		name string
	}{{1, "ISOLATING"}, {2, "WAITING_ONLINE"}, {3, "WAITING_OFFLINE"}} {
		advance(phase.step)
		active, err := native.GetActiveFeedMappingRun(ctx, &mdk.GetActiveFeedMappingRunRequest{})
		if err != nil || active.GetRun().GetRunId() != id || active.GetRun().GetPhase() != phase.name {
			t.Fatalf("phase %s: %v, %v", phase.name, active, err)
		}
		if _, err := mdk.NewHashboardServiceClient(conn).GetContainerMap(ctx, &mdk.GetContainerMapRequest{}); err != nil {
			t.Fatalf("topology during %s: %v", phase.name, err)
		}
		if phase.step == 1 {
			mining, err := mdk.NewMiningServiceClient(conn).GetMiningStatus(ctx, &mdk.GetMiningStatusRequest{})
			if err != nil || mining.GetHashrate() != 0 {
				t.Fatalf("mining during isolation: %v, %v", mining, err)
			}
			feeds, err := mdk.NewPowerServiceClient(conn).ListPowerFeeds(ctx, &mdk.ListPowerFeedsRequest{})
			if err != nil {
				t.Fatal(err)
			}
			for _, feed := range feeds.PowerFeeds {
				if feed.GetState() != mdk.PowerFeedState_POWER_FEED_STATE_DISABLED || feed.GetPowerW() != 0 {
					t.Fatalf("isolated feed: %v", feed)
				}
			}
		}
		if phase.step == 3 {
			board := s.Modules[0].Slots[0].Board
			response, err := mdk.NewHashboardServiceClient(conn).GetHashboard(ctx, &mdk.GetHashboardRequest{Identifier: board.MAC})
			lastOnline := s.StartTime.Add(simulationSamplePeriod)
			if err != nil || !response.GetHashboard().GetHealth().GetTimestamp().AsTime().Equal(lastOnline) {
				t.Fatalf("second cut must retain the reading from the online phase at %v: %v, %v", lastOnline, response, err)
			}
		}
	}
	// Jump past all phases: completion must not depend on polling frequency.
	advance(4 + len(plan.Msg.Plan.Feeds)*2)
	finished, err := native.GetFeedMappingRun(ctx, &mdk.GetFeedMappingRunRequest{RunId: id})
	if err != nil || finished.GetRun().GetStatus() != mdk.FeedMappingRunStatus_FEED_MAPPING_RUN_STATUS_COMPLETED {
		t.Fatalf("complete: %v, %v", finished, err)
	}
	if unlocatedCount(s) != 0 {
		t.Fatal("completed mapping did not assign locations")
	}
	for _, feed := range finished.Run.Feeds {
		if feed.Status != mdk.FeedMappingFeedStatus_FEED_MAPPING_FEED_STATUS_COMPLETED || len(feed.Boards) != s.Config.SlotsPerModule {
			t.Fatalf("feed result: %v", feed)
		}
	}
	mining, err := mdk.NewMiningServiceClient(conn).GetMiningStatus(ctx, &mdk.GetMiningStatusRequest{})
	if err != nil || mining.GetHashrate() <= 0 {
		t.Fatalf("restored mining: %v, %v", mining, err)
	}
	report, err = client.GetFeedMappingReport(ctx, connect.NewRequest(&mdk.GetFeedMappingReportRequest{}))
	if err != nil || len(report.Msg.Report.Feeds) != len(plan.Msg.Plan.Feeds) {
		t.Fatalf("mapped report: %v, %v", report, err)
	}
}

func TestFeedMappingValidationAndCancellation(t *testing.T) {
	_, s := newConnectTestServer(t)
	s.Config.UnlocatedBoards = -1
	api := &grpcAPI{state: s}
	ctx := t.Context()
	for _, cfg := range []*mdk.FeedMappingRunConfig{nil, {RestoreAllOn: true}, {ConfirmPowerCycle: true}, {ConfirmPowerCycle: true, RestoreAllOn: true, FeedIds: []string{"unknown"}}} {
		_, err := api.StartFeedMappingRun(ctx, &mdk.StartFeedMappingRunRequest{Config: cfg})
		if status.Code(err) != codes.InvalidArgument {
			t.Fatalf("invalid config accepted: %v, %v", cfg, err)
		}
	}
	started, err := api.StartFeedMappingRun(ctx, &mdk.StartFeedMappingRunRequest{Config: mappingConfig()})
	if err != nil {
		t.Fatal(err)
	}
	canceled, err := api.CancelFeedMappingRun(ctx, &mdk.CancelFeedMappingRunRequest{RunId: started.RunId})
	if err != nil || canceled.GetRun().GetPhase() != "CANCELING" {
		t.Fatalf("cancel: %v, %v", canceled, err)
	}
	s.advance(s.StartTime.Add(mappingPhaseDuration))
	if s.mappingActive() || s.feedMapping.run.Status != mdk.FeedMappingRunStatus_FEED_MAPPING_RUN_STATUS_CANCELED {
		t.Fatal("cancel did not finish")
	}
	if unlocatedCount(s) != s.BoardCount() {
		t.Fatal("early cancellation assigned untested boards")
	}
	for _, b := range s.eachBoard() {
		if !b.isMining() {
			t.Fatal("cancel did not restore mining")
		}
	}
	_, err = api.GetFeedMappingRun(ctx, &mdk.GetFeedMappingRunRequest{RunId: "unknown"})
	if status.Code(err) != codes.NotFound {
		t.Fatalf("unknown run: %v", err)
	}
}

func TestFeedMappingRetainsHealthAtPowerCut(t *testing.T) {
	boot := time.Date(2026, 9, 18, 0, 0, 0, 0, time.UTC)
	s := newContainerState(testConfig(), boot)
	now := boot.Add(3 * time.Hour)
	s.now = func() time.Time { return now }
	idleModule := s.Modules[2]
	for _, slot := range idleModule.Slots {
		stopBoard(slot.Board)
	}
	s.advance(boot)
	s.advance(now)
	lastOnline := now
	board := s.Modules[0].Slots[0].Board
	before := s.hashboardDTO(board).Health
	idleBoard := idleModule.Slots[0].Board
	idleBefore := s.hashboardDTO(idleBoard).Health

	api := &grpcAPI{state: s}
	cfg := mappingConfig()
	cfg.FeedIds = []string{s.Modules[1].Slots[0].PowerFeedID}
	started, err := api.StartFeedMappingRun(t.Context(), &mdk.StartFeedMappingRunRequest{Config: cfg})
	if err != nil {
		t.Fatal(err)
	}

	// The first read skips the isolation phase. It must keep the most recent
	// reading from before the cut.
	for _, elapsed := range []time.Duration{3 * mappingPhaseDuration, 4 * mappingPhaseDuration} {
		now = lastOnline.Add(elapsed)
		s.advance(now)
		detail := s.hashboardDTO(board)
		health := detail.Health
		if detail.MiningState != miningStateDisconnected || !health.Timestamp.Equal(lastOnline) {
			t.Fatalf("after %v, board state = %s and health timestamp = %v, want disconnected and %v", elapsed, detail.MiningState, health.Timestamp, lastOnline)
		}
		if health.Hashrate != before.Hashrate || health.Power != before.Power || health.Voltage != before.Voltage ||
			health.AverageAsicTemperatureC != before.AverageAsicTemperatureC || health.Temperatures[0] != before.Temperatures[0] {
			t.Fatalf("after %v, health readings changed during power loss: %+v", elapsed, health)
		}
		if health.PsuElectrical != before.PsuElectrical || health.PsuThermal != before.PsuThermal {
			t.Fatalf("after %v, expected the last PSU readings with their original age and validity: %+v / %+v", elapsed, health.PsuElectrical, health.PsuThermal)
		}
		psuObservedAt := health.Timestamp.Add(-time.Duration(health.PsuElectrical.SampleAgeMs) * time.Millisecond)
		if !psuObservedAt.Equal(lastOnline) {
			t.Fatalf("after %v, PSU observation moved to %v, want %v", elapsed, psuObservedAt, lastOnline)
		}
		idleHealth := s.hashboardDTO(idleBoard).Health
		if idleHealth.Temperatures[0] != idleBefore.Temperatures[0] || idleHealth.PsuThermal.SrHeatsinkTemperature != idleBefore.PsuThermal.SrHeatsinkTemperature {
			t.Fatalf("after %v, expected cooled readings from before the cut: %+v", elapsed, idleHealth)
		}
		feed := s.containerTelemetry().PowerFeeds[0]
		if feed.Active || feed.PowerW != 0 || feed.State != powerFeedStateDisabled {
			t.Fatalf("after %v, expected the cut feed to be disabled with no load: %+v", elapsed, feed)
		}
		sample := s.recordSample()
		for _, metric := range []string{timeSeriesMetricTemperature, timeSeriesMetricHashrate, timeSeriesMetricPower} {
			if value, ok := sample.metric(metric, board.MAC, 0); ok {
				t.Fatalf("after %v, recorded an unobserved %s reading: %v", elapsed, metric, value)
			}
		}
		s.startBoard(board)
		s.advance(now)
		if board.State != miningStateDisconnected || !s.boardSample(board).Timestamp.Equal(lastOnline) {
			t.Fatalf("after %v, the feed cut must still apply after a mining write", elapsed)
		}
	}

	_, err = api.CancelFeedMappingRun(t.Context(), &mdk.CancelFeedMappingRunRequest{RunId: started.RunId})
	if err != nil {
		t.Fatal(err)
	}
	if health := s.hashboardDTO(board).Health; !board.isMining() || !health.Timestamp.After(lastOnline) || board.DisconnectedSample != nil {
		t.Fatalf("cancellation must restore mining and publish fresh health: %+v", health)
	}
}

func TestFeedMappingCutSamplesDoNotDependOnPolling(t *testing.T) {
	boot := time.Date(2026, 9, 18, 0, 0, 0, 0, time.UTC)
	startedAt := boot.Add(3*time.Hour + 3*time.Second)
	lastStep := 5
	run := func(t *testing.T, pollEachPhase bool) [3]boardSample {
		t.Helper()
		s := newContainerState(testConfig(), boot)
		s.now = func() time.Time { return startedAt }
		for _, slot := range s.Modules[1].Slots {
			stopBoard(slot.Board)
		}
		s.advance(boot)
		s.advance(startedAt)
		cfg := mappingConfig()
		cfg.FeedIds = []string{s.Modules[0].Slots[0].PowerFeedID, s.Modules[1].Slots[0].PowerFeedID}
		api := &grpcAPI{state: s}
		if _, err := api.StartFeedMappingRun(t.Context(), &mdk.StartFeedMappingRunRequest{Config: cfg}); err != nil {
			t.Fatal(err)
		}
		if pollEachPhase {
			for step := 1; step < lastStep; step++ {
				s.advance(startedAt.Add(time.Duration(step) * mappingPhaseDuration))
			}
		}
		s.advance(startedAt.Add(time.Duration(lastStep) * mappingPhaseDuration))
		var samples [3]boardSample
		for i, module := range s.Modules[:len(samples)] {
			board := module.Slots[0].Board
			if board.State != miningStateDisconnected {
				t.Fatalf("module %s is %s, want disconnected", module.ModuleID, board.State)
			}
			samples[i] = s.boardSample(board)
		}
		return samples
	}
	polled, skipped := run(t, true), run(t, false)
	for i, want := range []time.Time{
		startedAt.Add(2 * mappingPhaseDuration),
		startedAt.Add(4 * mappingPhaseDuration),
		startedAt.Add(mappingPhaseDuration).Truncate(simulationSamplePeriod),
	} {
		if polled[i] != skipped[i] || !polled[i].Timestamp.Equal(want) {
			t.Errorf("feed %d, last sample must be at %v: poll each phase %+v, skip phases %+v", i, want, polled[i], skipped[i])
		}
	}
}

func TestFeedMappingSubsetPreservesUnmappedBoards(t *testing.T) {
	_, s := newConnectTestServer(t)
	s.Config.UnlocatedBoards = 7
	api := &grpcAPI{state: s}
	cfg := mappingConfig()
	cfg.FeedIds = []string{s.Modules[1].Slots[0].PowerFeedID}
	_, err := api.StartFeedMappingRun(t.Context(), &mdk.StartFeedMappingRunRequest{Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	s.advance(s.StartTime.Add(6 * mappingPhaseDuration))
	if unlocatedCount(s) != 4 {
		t.Fatalf("unlocated = %d, want 4", unlocatedCount(s))
	}
}
