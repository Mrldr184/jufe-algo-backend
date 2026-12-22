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

// fakeUserDir is the in-memory IAM read port used by config/oplog enrichment tests.
type fakeUserDir struct {
	summaries   map[string]UserSummary
	searchRows  []UserSummary
	byIDCalls   int
	lastIDs     []string
	searchCalls int
	lastKeyword string
	lastLimit   int
	err         error
}

func (f *fakeUserDir) GetUsersByIDs(_ context.Context, ids []string) ([]UserSummary, error) {
	f.byIDCalls++
	f.lastIDs = append([]string(nil), ids...)
	if f.err != nil {
		return nil, f.err
	}
	out := make([]UserSummary, 0, len(ids))
	for _, id := range ids {
		if summary, ok := f.summaries[id]; ok {
			out = append(out, summary)
		}
	}
	return out, nil
}

func (f *fakeUserDir) SearchUsers(_ context.Context, keyword string, limit int) ([]UserSummary, error) {
	f.searchCalls++
	f.lastKeyword, f.lastLimit = keyword, limit
	if f.err != nil {
		return nil, f.err
	}
	return f.searchRows, nil
}
