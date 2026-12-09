package main

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	mdk "github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	simulatedPointTime    = 2 * time.Second
	simulatedCancelTime   = time.Second
	defaultCampaignLimit  = 200
	defaultExecutionLimit = 100
)

// Two retained SQLite summaries exercise the same file format as a controller.
//
//go:embed testdata/performance/low.sqlite.gz
var lowPowerResult []byte

//go:embed testdata/performance/high.sqlite.gz
var highPowerResult []byte

type simulatedPerformance struct {
	definitions []*mdk.RunInDefinition
	runs        []*simulatedPerformanceRun
	requests    map[string]*simulatedPerformanceRun
	head        int
	availableAt time.Time
}

type simulatedPerformanceRun struct {
	*mdk.RunInCampaign
	boardMAC    string
	boardSerial string
	cancelAt    time.Time
}

func (p *simulatedPerformance) findDefinition(id string) *mdk.RunInDefinition {
	for _, definition := range p.definitions {
		if definition.Id == id {
			return definition
		}
	}
	return nil
}

func (p *simulatedPerformance) findRun(id string) *simulatedPerformanceRun {
	for _, run := range p.runs {
		if run.Id == id {
			return run
		}
	}
	return nil
}

const (
	runQueued   = mdk.RunInCampaignStatus_RUN_IN_CAMPAIGN_STATUS_QUEUED
	runActive   = mdk.RunInCampaignStatus_RUN_IN_CAMPAIGN_STATUS_RUNNING
	runComplete = mdk.RunInCampaignStatus_RUN_IN_CAMPAIGN_STATUS_COMPLETED
	runCanceled = mdk.RunInCampaignStatus_RUN_IN_CAMPAIGN_STATUS_CANCELED
)

func (s *ContainerState) performanceBoard(serial string) *Hashboard {
	if board := s.boardsBySerial[serial]; board != nil {
		return board
	}
	for knownSerial, board := range s.boardsBySerial {
		if strings.EqualFold(knownSerial, serial) {
			return board
		}
	}
	return nil
}

func (a *grpcAPI) GetRunInCapabilities(context.Context, *mdk.GetRunInCapabilitiesRequest) (*mdk.GetRunInCapabilitiesResponse, error) {
	return &mdk.GetRunInCapabilitiesResponse{
		SummaryArtifacts:          true,
		OwnerAwareReads:           true,
		ArtifactIntegrityMetadata: true,
	}, nil
}

func (a *grpcAPI) CreateRunInDefinition(_ context.Context, req *mdk.CreateRunInDefinitionRequest) (*mdk.CreateRunInDefinitionResponse, error) {
	s := a.state
	s.mu.Lock()
	defer s.mu.Unlock()
	d := req.GetDefinition()
	boards := d.GetBoards()
	serials := boards.GetSerials()
	if len(serials) != 1 || boards.GetAll() || len(boards.GetModuleIds()) > 0 || s.performanceBoard(strings.TrimSpace(serials[0])) == nil {
		return nil, status.Error(codes.InvalidArgument, "Select one known hashboard.")
	}
	name := strings.TrimSpace(d.Name)
	description := strings.TrimSpace(d.Description)
	passes := max(1, len(d.TemperaturesC))
	points := len(d.Trials) * passes
	if name == "" || len(name) > 120 || len(description) > 4096 ||
		len(d.Trials) == 0 || len(d.Trials) > 64 || len(d.TemperaturesC) > 64 || points > 1024 {
		return nil, status.Error(codes.InvalidArgument, "Enter a test name and valid test points.")
	}
	if d.GetTuningSweep() != nil || d.GetFirmware() != nil || d.GetBetweenTrials() != nil || d.GetAfterCampaign() != nil {
		return nil, status.Error(codes.Unimplemented, "This simulator supports only power trials.")
	}
	var dwell time.Duration
	for _, trial := range d.Trials {
		watts := trial.GetWatts()
		duration := trial.GetDuration().AsDuration()
		if math.IsNaN(watts) || watts < 10 || watts > 10000 || duration < time.Millisecond || duration > 7*24*time.Hour {
			return nil, status.Error(codes.InvalidArgument, "Invalid power trial.")
		}
		dwell += duration
	}
	for _, t := range d.GetTemperaturesC() {
		if math.IsNaN(t) || t < 20 || t > 55 {
			return nil, status.Error(codes.InvalidArgument, "Invalid inlet target.")
		}
	}
	nominal := dwell * time.Duration(passes)
	timeout := d.GetStabilization().GetTimeout().AsDuration()
	if timeout == 0 {
		timeout = 90 * time.Minute
	}
	if timeout < time.Millisecond || timeout > 7*24*time.Hour {
		return nil, status.Error(codes.InvalidArgument, "Invalid inlet stabilization time.")
	}
	worstCase := nominal + time.Duration(len(d.TemperaturesC))*timeout
	if worstCase > 30*24*time.Hour {
		return nil, status.Error(codes.InvalidArgument, "Test duration exceeds 30 days.")
	}
	for _, existing := range s.performance.definitions {
		if existing.Name == name {
			return nil, status.Error(codes.AlreadyExists, "Test name already exists.")
		}
	}
	saved := proto.CloneOf(d)
	saved.Id = uuid.NewString()
	saved.Name = name
	saved.Description = description
	saved.Boards.Serials[0] = strings.TrimSpace(serials[0])
	saved.Revision = 1
	saved.TrialCount = int32(points)
	saved.CreatedAt = timestamppb.New(s.now())
	saved.UpdatedAt = saved.CreatedAt
	saved.NominalDuration = durationpb.New(nominal)
	saved.WorstCaseDuration = durationpb.New(worstCase)
	s.performance.definitions = append(s.performance.definitions, saved)
	return &mdk.CreateRunInDefinitionResponse{Definition: proto.CloneOf(saved)}, nil
}

func (a *grpcAPI) DeleteRunInDefinition(_ context.Context, req *mdk.DeleteRunInDefinitionRequest) (*mdk.DeleteRunInDefinitionResponse, error) {
	if req.Id == "" || req.ExpectedRevision <= 0 {
		return nil, status.Error(codes.InvalidArgument, "The test ID and revision are required.")
	}
	s := a.state
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, definition := range s.performance.definitions {
		if definition.Id != req.Id {
			continue
		}
		if definition.Revision != req.ExpectedRevision {
			return nil, status.Error(codes.Aborted, "The saved settings changed.")
		}
		s.performance.definitions = slices.Delete(s.performance.definitions, i, i+1)
		return &mdk.DeleteRunInDefinitionResponse{}, nil
	}
	return nil, status.Error(codes.NotFound, "Test settings not found.")
}

func (a *grpcAPI) GetRunInDefinition(_ context.Context, req *mdk.GetRunInDefinitionRequest) (*mdk.GetRunInDefinitionResponse, error) {
	s := a.state
	s.mu.RLock()
	defer s.mu.RUnlock()
	definition := s.performance.findDefinition(req.Id)
	if definition == nil {
		return nil, status.Error(codes.NotFound, "Test settings not found.")
	}
	return &mdk.GetRunInDefinitionResponse{Definition: proto.CloneOf(definition)}, nil
}

func (a *grpcAPI) ListRunInDefinitions(context.Context, *mdk.ListRunInDefinitionsRequest) (*mdk.ListRunInDefinitionsResponse, error) {
	s := a.state
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := &mdk.ListRunInDefinitionsResponse{}
	for _, definition := range s.performance.definitions {
		out.Definitions = append(out.Definitions, proto.CloneOf(definition))
	}
	return out, nil
}

func (a *grpcAPI) EnqueueRunInCampaign(_ context.Context, req *mdk.EnqueueRunInCampaignRequest) (*mdk.EnqueueRunInCampaignResponse, error) {
	s := a.state
	s.mu.Lock()
	defer s.mu.Unlock()
	if req.IdempotencyKey != strings.TrimSpace(req.IdempotencyKey) || len(req.IdempotencyKey) > 128 ||
		(req.NotBefore != nil && req.NotBefore.CheckValid() != nil) {
		return nil, status.Error(codes.InvalidArgument, "Invalid test request.")
	}
	if req.AmbientStart != nil {
		return nil, status.Error(codes.Unimplemented, "This simulator does not schedule tests by outside temperature.")
	}
	p := &s.performance
	now := s.now()
	p.advance(now)
	if prior := p.requests[req.IdempotencyKey]; prior != nil {
		if prior.DefinitionId != req.DefinitionId || !proto.Equal(prior.NotBefore, req.NotBefore) {
			return nil, status.Error(codes.Aborted, "Request key belongs to another test request.")
		}
		return &mdk.EnqueueRunInCampaignResponse{Campaign: proto.CloneOf(prior.RunInCampaign)}, nil
	}
	d := p.findDefinition(req.DefinitionId)
	if d == nil {
		return nil, status.Error(codes.NotFound, "Test settings not found.")
	}
	board := s.performanceBoard(d.Boards.Serials[0])
	if board == nil {
		return nil, status.Error(codes.FailedPrecondition, "The hashboard is unavailable.")
	}
	run := &simulatedPerformanceRun{
		RunInCampaign: &mdk.RunInCampaign{
			Id: uuid.NewString(), Definition: d, DefinitionId: d.Id,
			DefinitionName: d.Name, DefinitionRevision: d.Revision,
			Status: runQueued, Phase: "QUEUED", QueuePosition: int64(len(p.runs) + 1),
			RequestedAt: timestamppb.New(now), NotBefore: proto.CloneOf(req.NotBefore),
		},
		boardMAC: board.MAC, boardSerial: board.Serial,
	}
	p.runs = append(p.runs, run)
	if req.IdempotencyKey != "" {
		if p.requests == nil {
			p.requests = make(map[string]*simulatedPerformanceRun)
		}
		p.requests[req.IdempotencyKey] = run
	}
	return &mdk.EnqueueRunInCampaignResponse{Campaign: proto.CloneOf(run.RunInCampaign)}, nil
}

func (run *simulatedPerformanceRun) measuredPoints(now time.Time) int {
	if run.StartedAt == nil {
		return 0
	}
	if !run.cancelAt.IsZero() {
		now = run.cancelAt
	} else if run.EndedAt != nil {
		now = run.EndedAt.AsTime()
	}
	return min(int(run.Definition.TrialCount), max(0, int(now.Sub(run.StartedAt.AsTime())/simulatedPointTime)))
}

// advance uses elapsed time to claim the queue head and finish its work.
// This keeps progress independent of the rate at which clients poll.
func (p *simulatedPerformance) advance(now time.Time) {
	for ; p.head < len(p.runs); p.head++ {
		run := p.runs[p.head]
		if run.Status == runCanceled {
			if end := run.EndedAt.AsTime(); end.After(p.availableAt) {
				p.availableAt = end
			}
			continue
		}
		if run.Status == runQueued {
			start := run.RequestedAt.AsTime()
			if p.availableAt.After(start) {
				start = p.availableAt
			}
			if run.NotBefore != nil && run.NotBefore.AsTime().After(start) {
				start = run.NotBefore.AsTime()
			}
			if now.Before(start) {
				return
			}
			run.StartedAt = timestamppb.New(start)
			run.Status = runActive
		}

		done := run.measuredPoints(now)
		trials := len(run.Definition.Trials)
		run.TrialIndex = int32(done % trials)
		run.TemperatureIndex = int32(done / trials)
		if run.CancelRequested {
			end := run.cancelAt.Add(simulatedCancelTime)
			if now.Before(end) {
				return
			}
			run.Status = runCanceled
			run.Phase = "CANCELED"
			run.Reason = "canceled"
			p.availableAt = end
		} else if done == int(run.Definition.TrialCount) {
			run.Status = runComplete
			run.Phase = "COMPLETED"
			p.availableAt = run.StartedAt.AsTime().Add(time.Duration(done) * simulatedPointTime)
		} else {
			run.Phase = fmt.Sprintf("TRIAL %d/%d", run.TrialIndex+1, trials)
			return
		}
		run.EndedAt = timestamppb.New(p.availableAt)
	}
}

func (a *grpcAPI) GetRunInCampaign(_ context.Context, req *mdk.GetRunInCampaignRequest) (*mdk.GetRunInCampaignResponse, error) {
	s := a.state
	s.mu.Lock()
	defer s.mu.Unlock()
	s.performance.advance(s.now())
	run := s.performance.findRun(req.Id)
	if run == nil {
		return nil, status.Error(codes.NotFound, "Test not found.")
	}
	return &mdk.GetRunInCampaignResponse{Campaign: proto.CloneOf(run.RunInCampaign)}, nil
}

func (a *grpcAPI) ListRunInCampaigns(_ context.Context, req *mdk.ListRunInCampaignsRequest) (*mdk.ListRunInCampaignsResponse, error) {
	s := a.state
	s.mu.Lock()
	defer s.mu.Unlock()
	p := &s.performance
	p.advance(s.now())
	limit := int(req.Limit)
	if limit <= 0 || limit > 1000 {
		limit = defaultCampaignLimit
	}
	out := &mdk.ListRunInCampaignsResponse{}
	for _, run := range p.runs[p.head:] {
		if len(out.Campaigns) == limit {
			return out, nil
		}
		if run.Status == runActive || run.Status == runQueued {
			out.Campaigns = append(out.Campaigns, proto.CloneOf(run.RunInCampaign))
		}
	}
	for _, run := range slices.Backward(p.runs) {
		if len(out.Campaigns) == limit {
			return out, nil
		}
		if run.Status == runComplete || run.Status == runCanceled {
			out.Campaigns = append(out.Campaigns, proto.CloneOf(run.RunInCampaign))
		}
	}
	return out, nil
}

func (a *grpcAPI) CancelRunInCampaign(_ context.Context, req *mdk.CancelRunInCampaignRequest) (*mdk.CancelRunInCampaignResponse, error) {
	s := a.state
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.performance.advance(now)
	run := s.performance.findRun(req.Id)
	if run == nil {
		return nil, status.Error(codes.NotFound, "Test not found.")
	}
	if run.Status == runQueued {
		run.CancelRequested = true
		run.Status = runCanceled
		run.Phase = "CANCELED"
		run.EndedAt = timestamppb.New(now)
	} else if run.Status == runActive && !run.CancelRequested {
		run.CancelRequested = true
		run.cancelAt = now
		run.Phase = "CLEANUP"
	}
	return &mdk.CancelRunInCampaignResponse{Campaign: proto.CloneOf(run.RunInCampaign)}, nil
}

func pointArtifact(run *simulatedPerformanceRun, trial int) []byte {
	if run.Definition.Trials[trial].Watts >= 1100 {
		return highPowerResult
	}
	return lowPowerResult
}

func performanceDigest(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func (a *grpcAPI) ListRunInCampaignExecutions(_ context.Context, req *mdk.ListRunInCampaignExecutionsRequest) (*mdk.ListRunInCampaignExecutionsResponse, error) {
	s := a.state
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(req.CampaignId) == "" || req.Offset < 0 || req.Limit < 0 || req.Limit > 500 {
		return nil, status.Error(codes.InvalidArgument, "Invalid page.")
	}
	limit := req.Limit
	if limit == 0 {
		limit = defaultExecutionLimit
	}
	now := s.now()
	s.performance.advance(now)
	run := s.performance.findRun(req.CampaignId)
	if run == nil {
		return nil, status.Error(codes.NotFound, "Test not found.")
	}
	total := run.measuredPoints(now)
	out := &mdk.ListRunInCampaignExecutionsResponse{Total: int32(total), Offset: req.Offset, Limit: limit}
	for i := int(req.Offset); i < min(total, int(req.Offset)+int(limit)); i++ {
		trial := i % len(run.Definition.Trials)
		temperatureIndex := i / len(run.Definition.Trials)
		var temperature float64
		if len(run.Definition.TemperaturesC) > 0 {
			temperature = run.Definition.TemperaturesC[temperatureIndex]
		}
		taskID := fmt.Sprintf("%s:%d", run.Id, i)
		data := pointArtifact(run, trial)
		// The gzip trailer stores the original size of these small fixtures.
		rawSize := binary.LittleEndian.Uint32(data[len(data)-4:])
		start := run.StartedAt.AsTime().Add(time.Duration(i) * simulatedPointTime)
		startedAt := timestamppb.New(start)
		endedAt := timestamppb.New(start.Add(simulatedPointTime))
		out.Executions = append(out.Executions, &mdk.RunInCampaignExecution{
			CampaignId: run.Id, DefinitionId: run.DefinitionId, DefinitionRevision: run.DefinitionRevision,
			BoardMac: run.boardMAC, BoardSerial: run.boardSerial, SelectedIdentifier: run.boardMAC,
			ServerId: s.ServerID, TaskId: taskID, Attempt: 1,
			PhaseKind: "POWER_TRIAL", WorkloadIndex: int32(trial), TemperatureIndex: int32(temperatureIndex), TemperatureC: temperature,
			State: "COMPLETED", RequestedAt: startedAt, StartedAt: startedAt, EndedAt: endedAt, UpdatedAt: endedAt,
			ArtifactDetail: mdk.RunInArtifactDetail_RUN_IN_ARTIFACT_DETAIL_SUMMARY,
			ArtifactState:  "READY", ArtifactFilename: taskID + ".sqlite.gz", ArtifactCompressedSize: int64(len(data)),
			ArtifactUncompressedSize: int64(rawSize), ArtifactSha256: performanceDigest(data), ArtifactFinalizedAt: endedAt,
		})
	}
	return out, nil
}

func (a *grpcAPI) ReadHashboardRunInResultChunk(_ context.Context, req *mdk.ReadHashboardRunInResultChunkRequest) (*mdk.ReadHashboardRunInResultChunkResponse, error) {
	s := a.state
	s.mu.Lock()
	defer s.mu.Unlock()
	if req.Offset < 0 || req.MaxBytes <= 0 || req.MaxBytes > 1<<20 {
		return nil, status.Error(codes.InvalidArgument, "Invalid result range.")
	}
	id, rawIndex, ok := strings.Cut(req.TaskId, ":")
	index, err := strconv.Atoi(rawIndex)
	if !ok || err != nil || index < 0 || strconv.Itoa(index) != rawIndex || (req.ServerId != "" && req.ServerId != s.ServerID) {
		return nil, status.Error(codes.NotFound, "Result not found.")
	}
	now := s.now()
	s.performance.advance(now)
	run := s.performance.findRun(id)
	if run == nil || index >= run.measuredPoints(now) {
		return nil, status.Error(codes.NotFound, "Result not found.")
	}
	data := pointArtifact(run, index%len(run.Definition.Trials))
	size := int64(len(data))
	if req.Offset > size {
		return nil, status.Error(codes.OutOfRange, "Offset exceeds the result size.")
	}
	end := min(size, req.Offset+int64(req.MaxBytes))
	return &mdk.ReadHashboardRunInResultChunkResponse{
		TaskId: req.TaskId, ServerId: s.ServerID, Data: slices.Clone(data[req.Offset:end]), TotalSize: size,
		Done: end == size, Filename: req.TaskId + ".sqlite.gz", Sha256: performanceDigest(data),
	}, nil
}
