package app

import (
	"context"
	"io"
	"log/slog"
	"sync"

	"jufe-algo/internal/platform/audit"
)

// testLogger discards output; unit tests must not depend on log text.
func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// recordingWriter captures audit entries written through audit.BestEffort.
type recordingWriter struct {
	mu      sync.Mutex
	entries []audit.Entry
}

func (w *recordingWriter) Write(_ context.Context, entry audit.Entry) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.entries = append(w.entries, entry)
	return nil
}

func (w *recordingWriter) snapshot() []audit.Entry {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]audit.Entry, len(w.entries))
	copy(out, w.entries)
	return out
}
