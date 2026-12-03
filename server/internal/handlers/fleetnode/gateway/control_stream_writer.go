package gateway

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	pb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	"github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1/fleetnodegatewayv1connect"
)

type controlStreamControllerKey struct{}

// WithControlStreamWriteInterrupt enables interruption of a blocked ControlStream response.
func WithControlStreamWriteInterrupt(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == fleetnodegatewayv1connect.FleetNodeGatewayServiceControlStreamProcedure {
			ctx := context.WithValue(r.Context(), controlStreamControllerKey{}, http.NewResponseController(w))
			r = r.WithContext(ctx)
		}
		next.ServeHTTP(w, r)
	})
}

func controlStreamResponseController(ctx context.Context) *http.ResponseController {
	controller, _ := ctx.Value(controlStreamControllerKey{}).(*http.ResponseController)
	return controller
}

type controlStreamWriter struct {
	controller *http.ResponseController
	mu         sync.Mutex
	writing    bool
}

func (w *controlStreamWriter) send(done <-chan struct{}, send func(*pb.ControlStreamResponse) error, response *pb.ControlStreamResponse) error {
	w.mu.Lock()
	select {
	case <-done:
		w.mu.Unlock()
		return io.EOF
	default:
	}
	w.writing = true
	w.mu.Unlock()

	err := send(response)

	// Wait for any deadline change before the handler returns its writer.
	w.mu.Lock()
	w.writing = false
	w.mu.Unlock()
	return err
}

func (w *controlStreamWriter) interrupt() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.writing && w.controller != nil {
		if err := w.controller.SetWriteDeadline(time.Now()); err != nil {
			slog.Warn("could not interrupt Fleet Node control stream write", "error", err)
		}
	}
}
