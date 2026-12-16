package main

import (
	"slices"
	"sync"
	"time"

	pb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

// A procedure can outlive a control stream. Retain only its reply, never
// the start request. Even a successful Send can race a dropped connection.
// The server accepts only replies to commands it is still waiting for.
type fanReversalReplies struct {
	mu      sync.Mutex
	current *lockedAcker
	recent  []fanReversalReply
}

type fanReversalReply struct {
	message *pb.ControlStreamRequest
	expires time.Time
}

func (r *fanReversalReplies) connect(sender *lockedAcker, pending []string) {
	r.mu.Lock()
	r.current = sender
	r.prune(time.Now())
	// Fleet has already processed replies it did not request.
	r.recent = slices.DeleteFunc(r.recent, func(reply fanReversalReply) bool {
		return !slices.Contains(pending, reply.message.GetAck().GetCommandId())
	})
	replies := slices.Clone(r.recent)
	r.mu.Unlock()
	if len(replies) == 0 {
		return
	}
	go func() {
		for _, reply := range replies {
			if sender.Send(reply.message) != nil {
				return
			}
		}
	}()
}

func (r *fanReversalReplies) disconnect(sender *lockedAcker) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.current == sender {
		r.current = nil
	}
}

func (r *fanReversalReplies) prune(now time.Time) {
	for len(r.recent) > 0 && !now.Before(r.recent[0].expires) {
		r.recent = r.recent[1:]
	}
}

func (r *fanReversalReplies) Send(msg *pb.ControlStreamRequest) error {
	r.mu.Lock()
	sender := r.current
	if msg.GetAck() != nil {
		now := time.Now()
		r.prune(now)
		if len(r.recent) >= commandPoolSize {
			r.recent = r.recent[1:]
		}
		r.recent = append(r.recent, fanReversalReply{msg, now.Add(sdk.FanReversalFleetTimeout(10))})
	}
	r.mu.Unlock()
	if sender == nil {
		return errControlSenderClosed
	}
	return sender.Send(msg)
}
