package testutil

// Reusable port doubles shared across domain tests. Domain-specific narrow fakes
// stay next to the tests whose behavior they pin.

import (
	"context"
	"sync"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/audit"
)

// FixedIDs is an ids.Source that always returns the configured UUID.
type FixedIDs struct{ ID uuid.UUID }

// New implements ids.Source.
func (f FixedIDs) New() (uuid.UUID, error) { return f.ID, nil }

// RecordingAuditWriter captures audit entries; safe for concurrent use.
// Err is returned after the entry is appended so tests can exercise best-effort
// failure handling while still observing what was written.
type RecordingAuditWriter struct {
	mu      sync.Mutex
	entries []audit.Entry
	Err     error
}

// Write implements audit.Writer.
func (w *RecordingAuditWriter) Write(_ context.Context, entry audit.Entry) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.entries = append(w.entries, entry)
	return w.Err
}

// Entries returns a copy of the recorded entries.
func (w *RecordingAuditWriter) Entries() []audit.Entry {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]audit.Entry(nil), w.entries...)
}

// Len returns the number of recorded entries.
func (w *RecordingAuditWriter) Len() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.entries)
}

// Actions returns the recorded action names in write order.
func (w *RecordingAuditWriter) Actions() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]string, 0, len(w.entries))
	for _, entry := range w.entries {
		out = append(out, entry.Action)
	}
	return out
}

// Single returns the only recorded entry, failing unless there is exactly one.
func (w *RecordingAuditWriter) Single(t Reporter) audit.Entry {
	t.Helper()
	entries := w.Entries()
	if len(entries) != 1 {
		t.Fatalf("audit entries = %d, want 1", len(entries))
	}
	return entries[0]
}
