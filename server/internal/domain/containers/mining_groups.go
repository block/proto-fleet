package containers

import (
	"encoding/json"
	"time"

	pb "github.com/block/proto-fleet/server/generated/grpc/containers/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// ProjectMiningGroupObservation retains display evidence even while observed_at
// in the readiness journal is cleared. The payload timestamp is the last
// successful observation; it does not grant authority to submit a command.
func ProjectMiningGroupObservation(data json.RawMessage) *pb.MiningGroupObservation {
	var observed struct {
		Supported             *bool     `json:"supported"`
		Enabled               *bool     `json:"enabled"`
		Suspended             bool      `json:"suspended"`
		ObservedAt            time.Time `json:"observed_at"`
		Status                string    `json:"status"`
		CanResumeDeactivation bool      `json:"can_resume_deactivation"`
	}
	if json.Unmarshal(data, &observed) != nil || observed.Supported == nil || observed.Enabled == nil || observed.ObservedAt.IsZero() {
		return nil
	}
	return &pb.MiningGroupObservation{Supported: *observed.Supported, Enabled: *observed.Enabled, Suspended: observed.Suspended, ObservedAt: timestamppb.New(observed.ObservedAt), Status: observed.Status, CanResumeDeactivation: observed.CanResumeDeactivation}
}
