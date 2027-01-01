package http_test

import (
	"context"
	"io"
	"log/slog"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	admapp "jufe-algo/internal/adm/app"
	admhttp "jufe-algo/internal/adm/internal/http"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/problem"
)

// fixedNow is the deterministic instant for cursor expiry and row stamps.
var fixedNow = time.Date(2026, 12, 9, 1, 0, 0, 0, time.UTC)

// fakeHealth is the deterministic snapshot the handler tests serve; the real one is
// cmd/server's adapter over platform/httpapi.Snapshot (same body as /healthz, plus the
// admin-only sources section).
func fakeHealth(context.Context) admapp.HealthSnapshot {
	upstream := fixedNow.Add(-30 * time.Minute)
	return admapp.HealthSnapshot{
		Status: "ok", DB: "ok", MigrationVersion: 1, MigrationOK: true,
		RiverQueued: 3, Version: "test",
		Sources: []admapp.SourceHealth{{
			Platform: "ATCODER", Status: "ok", LastUpstreamAt: &upstream,
			CheckedAt: &upstream, ConsecutiveEmpty: 0,
		}},
	}
}

// callerContext is the request context the platform router hands a private ADM
// handler: the resolved operator (id, role, display-name snapshot from the account
// row) under the request's trace id. An empty userID is an anonymous request — no
// principal in the context at all.
func callerContext(userID, role string) context.Context {
	return callerContextNamed(userID, role, "运维甲")
}

// callerContextNamed is callerContext with an explicit display-name snapshot.
func callerContextNamed(userID, role, name string) context.Context {
	ctx := problem.WithTraceID(context.Background(), "trace-admin")
	if userID == "" {
		return ctx
	}
	return authz.WithPrincipal(ctx, authz.Principal{UserID: userID, Role: authz.Role(role), Name: name})
}

// fakeUsers implements admapp.UserReader.
type fakeUsers struct {
	summaries   map[string]admapp.UserSummary
	searchRows  []admapp.UserSummary
	byIDCalls   int
	searchCalls int
	lastSearch  string
	err         error
}

func (f *fakeUsers) GetUsersByIDs(_ context.Context, ids []string) ([]admapp.UserSummary, error) {
	f.byIDCalls++
	if f.err != nil {
		return nil, f.err
	}
	out := make([]admapp.UserSummary, 0, len(ids))
	for _, id := range ids {
		if summary, ok := f.summaries[id]; ok {
			out = append(out, summary)
		}
	}
	return out, nil
}

func (f *fakeUsers) SearchUsers(_ context.Context, keyword string, _ int) ([]admapp.UserSummary, error) {
	f.searchCalls++
	f.lastSearch = keyword
	if f.err != nil {
		return nil, f.err
	}
	return f.searchRows, nil
}

// fakeLogRepo implements admapp.OperationLogRepo.
type fakeLogRepo struct {
	rows   []admapp.OperationLog
	filter admapp.OperationLogFilter
}

func (r *fakeLogRepo) ListOperationLogs(_ context.Context, filter admapp.OperationLogFilter) ([]admapp.OperationLog, error) {
	r.filter = filter
	return r.rows, nil
}

// fakeConfigRepo implements admapp.SystemConfigRepo.
type fakeConfigRepo struct {
	rows    map[string]admapp.SystemConfig
	upserts []admapp.SystemConfigUpsert
	listErr error
	getErr  error
}

func newFakeConfigRepo() *fakeConfigRepo {
	return &fakeConfigRepo{rows: map[string]admapp.SystemConfig{}}
}

func (r *fakeConfigRepo) ListSystemConfigKeys(_ context.Context) ([]admapp.SystemConfigSummary, error) {
	if r.listErr != nil {
		return nil, r.listErr
	}
	keys := make([]string, 0, len(r.rows))
	for key := range r.rows {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	items := make([]admapp.SystemConfigSummary, 0, len(keys))
	for _, key := range keys {
		row := r.rows[key]
		items = append(items, admapp.SystemConfigSummary{Key: row.Key, UpdatedBy: row.UpdatedBy, UpdatedAt: row.UpdatedAt})
	}
	return items, nil
}

func (r *fakeConfigRepo) GetSystemConfig(_ context.Context, key string) (admapp.SystemConfig, bool, error) {
	if r.getErr != nil {
		return admapp.SystemConfig{}, false, r.getErr
	}
	row, ok := r.rows[key]
	return row, ok, nil
}

func (r *fakeConfigRepo) UpsertSystemConfig(_ context.Context, in admapp.SystemConfigUpsert) (admapp.SystemConfig, error) {
	r.upserts = append(r.upserts, in)
	row := admapp.SystemConfig{Key: in.Key, Value: in.Value, UpdatedBy: in.UpdatedBy, UpdatedAt: fixedNow}
	r.rows[in.Key] = row
	return row, nil
}

// recordingWriter captures audit entries written by the config use case.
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

// fixture bundles the handler and the fakes a test needs to inspect.
type fixture struct {
	handler *admhttp.PrivateHandler
	logs    *fakeLogRepo
	configs *fakeConfigRepo
	audit   *recordingWriter
	users   *fakeUsers
	// ctx is the caller's request context (trace id + resolved principal).
	ctx context.Context
}

// newFixture builds the real use cases around fake repos and a caller context.
// userID "" produces an anonymous request; role drives the authz decision.
func newFixture(userID, role string) *fixture {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	users := &fakeUsers{summaries: map[string]admapp.UserSummary{}}
	if userID != "" {
		users.summaries[userID] = admapp.UserSummary{
			ID: userID, Username: "ops_user", Name: "运维甲", Role: role,
		}
	}
	logs := &fakeLogRepo{}
	configs := newFakeConfigRepo()
	recorder := &recordingWriter{}
	handler := admhttp.NewPrivateHandler(
		admapp.NewOperationLogService(logs, users),
		admapp.NewSystemConfigService(configs, users, recorder, logger),
		clock.NewFixed(fixedNow), fakeHealth,
	)
	return &fixture{handler: handler, logs: logs, configs: configs, audit: recorder, users: users,
		ctx: callerContext(userID, role)}
}

// newAdminFixture builds a logged-in ADMIN caller with a trace id.
func newAdminFixture() (*fixture, context.Context) {
	fx := newFixture(uuid.NewString(), "ADMIN")
	return fx, fx.ctx
}

// requireProblemStatus asserts the problem status of a handler error.
func requireProblemStatus(t *testing.T, err error, status int) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected problem status %d, got nil", status)
	}
	boundary := problem.AsError(err)
	if boundary == nil {
		t.Fatalf("error %v is not a problem error", err)
	}
	if boundary.Status != status {
		t.Fatalf("problem status = %d, want %d (code %s)", boundary.Status, status, boundary.Code)
	}
}
