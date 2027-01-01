package app

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/content/internal/domain"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// fakeBroadcastRepo implements the broadcast write CreateBroadcast performs;
// the embedded interface keeps the read/fan-out stubs out of the test.
type fakeBroadcastRepo struct {
	BroadcastRepo
	created domain.Broadcast
}

func (r *fakeBroadcastRepo) Create(_ context.Context, broadcast domain.Broadcast) (domain.Broadcast, error) {
	broadcast.CreatedAt = time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	r.created = broadcast
	return broadcast, nil
}

// fakeEnqueuer records the fan-out job instead of touching River.
type fakeEnqueuer struct{ ids []uuid.UUID }

func (e *fakeEnqueuer) EnqueueBroadcast(_ context.Context, id uuid.UUID) error {
	e.ids = append(e.ids, id)
	return nil
}

// fakeTx runs the callback inline: unit tests need no database.
type fakeTx struct{}

func (fakeTx) WithTx(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }

// fakeIDs returns a fixed UUID so the audit target is predictable.
type fakeIDs struct{ id uuid.UUID }

func (f fakeIDs) New() (uuid.UUID, error) { return f.id, nil }

// recordingWriter captures the entries audit.BestEffort emits.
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

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// TestCreateBroadcastAuditsSendWithRequestID pins the CNT audit gaps: the
// broadcast action is content.broadcast.send, the entry carries the request id
// (problem.TraceID), and the detail keeps only the title length.
func TestCreateBroadcastAuditsSendWithRequestID(t *testing.T) {
	writer := &recordingWriter{}
	repo := &fakeBroadcastRepo{}
	enqueuer := &fakeEnqueuer{}
	broadcastID := uuid.New()
	service := NewService(Deps{
		Broadcasts: repo, Enqueuer: enqueuer, Tx: fakeTx{}, IDs: fakeIDs{id: broadcastID},
		Audit: writer, Logger: testLogger(),
	})
	actorUUID := uuid.New()
	actor := authz.Principal{UserID: actorUUID.String(), Name: "管理员甲", Role: authz.RoleAdmin}
	ctx := problem.WithTraceID(context.Background(), "trace-content-broadcast")

	created, err := service.CreateBroadcast(ctx, actor, CreateBroadcastInput{
		Title: "停服通知", Body: "今晚 22 点维护。",
	})
	if err != nil {
		t.Fatalf("CreateBroadcast = %v, want nil", err)
	}
	if created.ID != broadcastID {
		t.Fatalf("created broadcast id = %s, want %s", created.ID, broadcastID)
	}
	if len(enqueuer.ids) != 1 || enqueuer.ids[0] != broadcastID {
		t.Fatalf("enqueued = %v, want exactly [%s]", enqueuer.ids, broadcastID)
	}

	entries := writer.snapshot()
	if len(entries) != 1 {
		t.Fatalf("audit entries = %d, want exactly 1", len(entries))
	}
	entry := entries[0]
	if entry.Action != "content.broadcast.send" {
		t.Fatalf("action = %q, want content.broadcast.send", entry.Action)
	}
	if entry.TargetType != "broadcast" || entry.TargetID != broadcastID.String() {
		t.Fatalf("target = %s/%s, want broadcast/%s", entry.TargetType, entry.TargetID, broadcastID)
	}
	if entry.RequestID != "trace-content-broadcast" {
		t.Fatalf("request id = %q, want trace-content-broadcast", entry.RequestID)
	}
	if entry.ActorID == nil || *entry.ActorID != actorUUID || entry.ActorName != actor.Name || entry.ActorRole != string(actor.Role) {
		t.Fatalf("actor snapshot = %+v", entry)
	}

	for _, secret := range []string{"停服通知", "今晚 22 点维护。"} {
		if strings.Contains(string(entry.Detail), secret) {
			t.Fatalf("audit detail leaks broadcast text: %s", entry.Detail)
		}
	}
	var detail map[string]any
	if err := json.Unmarshal(entry.Detail, &detail); err != nil {
		t.Fatalf("decode detail %q: %v", entry.Detail, err)
	}
	if len(detail) != 1 || detail["title_length"] != float64(4) {
		t.Fatalf("detail = %#v, want only title_length=4", detail)
	}
}
