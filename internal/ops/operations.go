package ops

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"time"
)

const SynthesisPauseFile = ".rk-synthesis-disabled"

type requestIDKey struct{}

func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey{}, id)
}

func LogStage(ctx context.Context, stage, status string, started time.Time) {
	id, _ := ctx.Value(requestIDKey{}).(string)
	slog.InfoContext(ctx, "ask_stage", "request_id", id, "stage", stage, "status", status,
		"duration_ms", time.Since(started).Milliseconds())
}

func FailureStatus(err error) string {
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	var networkErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &networkErr) && networkErr.Timeout()) {
		return "timeout"
	}
	return "failed"
}

// The workspace is read-only in Compose. Operators change the file on the host.
func SynthesisPaused(path string) bool {
	_, err := os.Stat(path)
	// If the configured state cannot be read, hold back the optional synthesis.
	return !errors.Is(err, os.ErrNotExist)
}
