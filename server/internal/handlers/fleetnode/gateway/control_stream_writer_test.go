package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	pb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
)

type interruptRecorder struct {
	*httptest.ResponseRecorder
	deadline chan time.Time
}

func (r *interruptRecorder) SetWriteDeadline(deadline time.Time) error {
	r.deadline <- deadline
	return nil
}

func TestControlStreamWriterInterruptsCurrentWriteAndDropsQueuedWrites(t *testing.T) {
	recorder := &interruptRecorder{ResponseRecorder: httptest.NewRecorder(), deadline: make(chan time.Time, 1)}
	writer := controlStreamWriter{controller: http.NewResponseController(recorder)}
	closed := make(chan struct{})
	started := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		result <- writer.send(closed, func(*pb.ControlStreamResponse) error {
			close(started)
			select {
			case <-recorder.deadline:
				return io.ErrClosedPipe
			case <-t.Context().Done():
				return t.Context().Err()
			}
		}, &pb.ControlStreamResponse{})
	}()
	<-started

	close(closed)
	writer.interrupt()

	select {
	case err := <-result:
		require.ErrorIs(t, err, io.ErrClosedPipe)
	case <-time.After(time.Second):
		t.Fatal("write did not finish after interruption")
	}
	err := writer.send(closed, func(*pb.ControlStreamResponse) error {
		t.Fatal("queued response reached the transport after stream closure")
		return nil
	}, &pb.ControlStreamResponse{})
	require.ErrorIs(t, err, io.EOF)
}
