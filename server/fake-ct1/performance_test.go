package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"testing"
	"time"

	"connectrpc.com/connect"
	mdk "github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2"
	"github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2/mdkv2connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func createPerformanceDefinition(t *testing.T, client mdkv2connect.RunInServiceClient, serial, name string) *mdk.RunInDefinition {
	t.Helper()
	response, err := client.CreateRunInDefinition(t.Context(), connect.NewRequest(&mdk.CreateRunInDefinitionRequest{
		Definition: &mdk.RunInDefinition{
			Name:          name,
			Boards:        &mdk.RunInBoardSelector{Serials: []string{serial}},
			TemperaturesC: []float64{30, 35},
			Trials: []*mdk.RunInPowerTrial{
				{Watts: 1000, Duration: durationpb.New(time.Minute)},
				{Watts: 1200, Duration: durationpb.New(time.Minute)},
			},
		},
	}))
	if err != nil {
		t.Fatal(err)
	}
	return response.Msg.Definition
}

func setPerformanceTestTime(state *ContainerState, elapsed time.Duration) {
	state.mu.Lock()
	defer state.mu.Unlock()
	state.now = func() time.Time { return state.StartTime.Add(elapsed) }
}

func TestPerformanceCampaignQueueAndCancellation(t *testing.T) {
	srv, state := newConnectTestServer(t)
	ctx := t.Context()
	client := mdkv2connect.NewRunInServiceClient(http.DefaultClient, srv.URL, connect.WithGRPCWeb())
	module := state.Tanks[0].Modules[0]
	first := createPerformanceDefinition(t, client, module.Slots[0].Board.Serial, "First test")
	second := createPerformanceDefinition(t, client, module.Slots[1].Board.Serial, "Second test")
	read, err := client.GetRunInDefinition(ctx, connect.NewRequest(&mdk.GetRunInDefinitionRequest{Id: first.Id}))
	if err != nil || !proto.Equal(read.Msg.Definition, first) || first.TrialCount != 4 {
		t.Fatalf("saved definition = %v, %v", read, err)
	}
	definitions, err := client.ListRunInDefinitions(ctx, connect.NewRequest(&mdk.ListRunInDefinitionsRequest{}))
	if err != nil || len(definitions.Msg.Definitions) != 2 {
		t.Fatalf("definitions = %v, %v", definitions, err)
	}
	draft := createPerformanceDefinition(t, client, module.Slots[0].Board.Serial, "Unused settings")
	discard := func(revision int64) error {
		_, err := client.DeleteRunInDefinition(ctx, connect.NewRequest(&mdk.DeleteRunInDefinitionRequest{
			Id: draft.Id, ExpectedRevision: revision,
		}))
		return err
	}
	requireCode(t, discard(draft.Revision+1), connect.CodeAborted)
	if err := discard(draft.Revision); err != nil {
		t.Fatal(err)
	}
	_, err = client.GetRunInDefinition(ctx, connect.NewRequest(&mdk.GetRunInDefinitionRequest{Id: draft.Id}))
	requireCode(t, err, connect.CodeNotFound)

	enqueue := func(definitionID, key string) *mdk.RunInCampaign {
		t.Helper()
		res, err := client.EnqueueRunInCampaign(ctx, connect.NewRequest(&mdk.EnqueueRunInCampaignRequest{
			DefinitionId: definitionID, IdempotencyKey: key,
		}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.Campaign
	}
	list := func(limit int32) []*mdk.RunInCampaign {
		t.Helper()
		res, err := client.ListRunInCampaigns(ctx, connect.NewRequest(&mdk.ListRunInCampaignsRequest{Limit: limit}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.Campaigns
	}
	cancel := func(id string) *mdk.RunInCampaign {
		t.Helper()
		res, err := client.CancelRunInCampaign(ctx, connect.NewRequest(&mdk.CancelRunInCampaignRequest{Id: id}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.Campaign
	}

	running := enqueue(first.Id, "first")
	if running.Status != runQueued || running.StartedAt != nil {
		t.Fatalf("enqueue snapshot = %v", running)
	}
	queued := enqueue(second.Id, "second")
	abandoned := enqueue(first.Id, "abandoned")
	if replay := enqueue(first.Id, "first"); replay.Id != running.Id || replay.Status != runActive {
		t.Fatalf("replay = %v", replay)
	}
	_, err = client.EnqueueRunInCampaign(ctx, connect.NewRequest(&mdk.EnqueueRunInCampaignRequest{
		DefinitionId: second.Id, IdempotencyKey: "first",
	}))
	requireCode(t, err, connect.CodeAborted)
	if canceled := cancel(abandoned.Id); canceled.Status != runCanceled || canceled.StartedAt != nil {
		t.Fatalf("canceled queued test = %v", canceled)
	}

	setPerformanceTestTime(state, 2*simulatedPointTime+simulatedPointTime/2)
	progress, err := client.GetRunInCampaign(ctx, connect.NewRequest(&mdk.GetRunInCampaignRequest{Id: running.Id}))
	if err != nil || progress.Msg.Campaign.Status != runActive || progress.Msg.Campaign.TemperatureIndex != 1 {
		t.Fatalf("test progress = %v, %v", progress, err)
	}
	runs := list(2)
	if len(runs) != 2 || runs[0].Id != running.Id || runs[0].Status != runActive || runs[0].Phase != "TRIAL 1/2" ||
		runs[0].TrialIndex != 0 || runs[0].TemperatureIndex != 1 || runs[1].Id != queued.Id || runs[1].Status != runQueued {
		t.Fatalf("active queue = %v", runs)
	}
	if requested := cancel(running.Id); requested.Status != runActive || !requested.CancelRequested {
		t.Fatalf("cancel request = %v", requested)
	}
	setPerformanceTestTime(state, 2*simulatedPointTime+simulatedPointTime/2+simulatedCancelTime)
	runs = list(0)
	if len(runs) != 3 || runs[0].Id != queued.Id || runs[0].Status != runActive || runs[2].Id != running.Id ||
		runs[2].Status != runCanceled || !runs[2].CancelRequested || runs[2].EndedAt == nil {
		t.Fatalf("queue after cancellation = %v", runs)
	}
	page, err := client.ListRunInCampaignExecutions(ctx, connect.NewRequest(&mdk.ListRunInCampaignExecutionsRequest{CampaignId: running.Id}))
	if err != nil || page.Msg.Total != 2 || page.Msg.Limit != 100 {
		t.Fatalf("executions after cancellation = %v, %v", page, err)
	}

	setPerformanceTestTime(state, time.Minute)
	delayed, err := client.EnqueueRunInCampaign(ctx, connect.NewRequest(&mdk.EnqueueRunInCampaignRequest{
		DefinitionId: first.Id, NotBefore: timestamppb.New(state.StartTime.Add(10 * time.Minute)),
	}))
	if err != nil {
		t.Fatal(err)
	}
	follower := enqueue(second.Id, "follower")
	setPerformanceTestTime(state, 2*time.Minute)
	runs = list(2)
	if len(runs) != 2 || runs[0].Id != delayed.Msg.Campaign.Id || runs[0].Status != runQueued || runs[1].Status != runQueued {
		t.Fatalf("scheduled queue = %v", runs)
	}
	removed := cancel(delayed.Msg.Campaign.Id)
	runs = list(1)
	if len(runs) != 1 || runs[0].Id != follower.Id || runs[0].Status != runActive || !proto.Equal(runs[0].StartedAt, removed.EndedAt) {
		t.Fatalf("next test after removing the scheduled test = %v", runs)
	}
}

func TestPerformanceResultChunks(t *testing.T) {
	srv, state := newConnectTestServer(t)
	ctx := t.Context()
	client := mdkv2connect.NewRunInServiceClient(http.DefaultClient, srv.URL)
	capabilities, err := client.GetRunInCapabilities(ctx, connect.NewRequest(&mdk.GetRunInCapabilitiesRequest{}))
	wantCapabilities := &mdk.GetRunInCapabilitiesResponse{SummaryArtifacts: true, OwnerAwareReads: true, ArtifactIntegrityMetadata: true}
	if err != nil || !proto.Equal(capabilities.Msg, wantCapabilities) {
		t.Fatalf("run-in capabilities = %v, %v", capabilities, err)
	}
	board := state.Tanks[0].Modules[0].Slots[0].Board
	definition := createPerformanceDefinition(t, client, board.Serial, "Performance results")
	enqueued, err := client.EnqueueRunInCampaign(ctx, connect.NewRequest(&mdk.EnqueueRunInCampaignRequest{DefinitionId: definition.Id}))
	if err != nil {
		t.Fatal(err)
	}
	setPerformanceTestTime(state, 4*simulatedPointTime)
	campaignID := enqueued.Msg.Campaign.Id
	page, err := client.ListRunInCampaignExecutions(ctx, connect.NewRequest(&mdk.ListRunInCampaignExecutionsRequest{
		CampaignId: campaignID, Offset: 1, Limit: 2,
	}))
	if err != nil || page.Msg.Offset != 1 || page.Msg.Total != 4 || len(page.Msg.Executions) != 2 {
		t.Fatalf("execution page = %v, %v", page, err)
	}
	for i, row := range page.Msg.Executions {
		if row.CampaignId != campaignID || row.DefinitionId != definition.Id || row.ServerId != state.ServerID ||
			row.BoardMac != board.MAC || row.BoardSerial != board.Serial || row.PhaseKind != "POWER_TRIAL" ||
			row.TemperatureIndex != int32(i) || row.TemperatureC != definition.TemperaturesC[i] || row.WorkloadIndex != int32(1-i) {
			t.Fatalf("execution %d = %v", i, row)
		}
		request := &mdk.ReadHashboardRunInResultChunkRequest{TaskId: row.TaskId, ServerId: row.ServerId, MaxBytes: 128}
		var compressed []byte
		for request.Offset < row.ArtifactCompressedSize {
			res, err := client.ReadHashboardRunInResultChunk(ctx, connect.NewRequest(request))
			if err != nil {
				t.Fatal(err)
			}
			chunk := res.Msg
			request.Offset += int64(len(chunk.Data))
			if len(chunk.Data) == 0 || len(chunk.Data) > int(request.MaxBytes) ||
				chunk.ServerId != row.ServerId || chunk.TaskId != row.TaskId || chunk.TotalSize != row.ArtifactCompressedSize ||
				chunk.Filename != row.ArtifactFilename || chunk.Sha256 != row.ArtifactSha256 || chunk.Done != (request.Offset == chunk.TotalSize) {
				t.Fatalf("chunk metadata = %v", chunk)
			}
			compressed = append(compressed, chunk.Data...)
		}
		digest := sha256.Sum256(compressed)
		if hex.EncodeToString(digest[:]) != row.ArtifactSha256 {
			t.Fatal("compressed result does not match its digest")
		}
		reader, err := gzip.NewReader(bytes.NewReader(compressed))
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(reader)
		_ = reader.Close()
		if err != nil || int64(len(data)) != row.ArtifactUncompressedSize || !bytes.HasPrefix(data, []byte("SQLite format 3\x00")) {
			t.Fatalf("result database size = %d, %v", len(data), err)
		}
		request.Offset++
		_, err = client.ReadHashboardRunInResultChunk(ctx, connect.NewRequest(request))
		requireCode(t, err, connect.CodeOutOfRange)
		request.Offset = 0
		request.ServerId = "another-controller"
		_, err = client.ReadHashboardRunInResultChunk(ctx, connect.NewRequest(request))
		requireCode(t, err, connect.CodeNotFound)
	}
	if page.Msg.Executions[0].ArtifactSha256 == page.Msg.Executions[1].ArtifactSha256 {
		t.Fatal("different power targets returned the same fixture")
	}
}
