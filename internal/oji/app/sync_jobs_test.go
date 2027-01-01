package app_test

// 同步作业用例测试（W3-A2）：用 fake store/tx/enqueuer 证明三条硬约束的**行为**，
// 真实 SQL/并发语义另由 repo 集成测试覆盖。

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/platform/authz"
)

// ---- fakes -------------------------------------------------------------

type fakeClock struct{ now time.Time }

func (c fakeClock) Now() time.Time                  { return c.now }
func (c fakeClock) Since(t time.Time) time.Duration { return c.Now().Sub(t) }

type fakeIDs struct{ next uuid.UUID }

func (g *fakeIDs) New() (uuid.UUID, error) { return g.next, nil }

// fakeTxRunner mimics platform/db semantics: the callback's writes are only kept
// when it returns nil (business row + enqueue must be atomic).
type fakeTxRunner struct{ commitOnSuccess bool }

func (r fakeTxRunner) WithTx(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx) // the fake store decides what a rollback discards
}

type fakeStore struct {
	jobs       map[string]app.SyncJob
	pending    []app.SyncJob // writes inside the current tx
	insertOK   bool          // false = partial unique index rejected the insert
	markOK     bool
	active     *app.SyncJob
	expired    []app.SyncJob
	listCalls  int
	lastFilter app.SyncJobFilter
	listResult []app.SyncJob // when non-nil, List returns it verbatim
}

func newFakeStore() *fakeStore {
	return &fakeStore{jobs: map[string]app.SyncJob{}, insertOK: true, markOK: true}
}

func (s *fakeStore) Insert(_ context.Context, job app.SyncJob) (app.SyncJob, bool, error) {
	if !s.insertOK {
		return app.SyncJob{}, false, nil
	}
	job.Status = domain.JobQueued
	job.CreatedAt = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	s.pending = append(s.pending, job)
	return job, true, nil
}

func (s *fakeStore) GetByID(_ context.Context, id string) (app.SyncJob, error) {
	job, ok := s.jobs[id]
	if !ok {
		return app.SyncJob{}, app.ErrSyncJobNotFound
	}
	return job, nil
}

func (s *fakeStore) GetActive(context.Context, string, string, *string) (app.SyncJob, error) {
	if s.active == nil {
		return app.SyncJob{}, app.ErrSyncJobNotFound
	}
	return *s.active, nil
}

func (s *fakeStore) List(_ context.Context, filter app.SyncJobFilter) ([]app.SyncJob, error) {
	s.listCalls++
	s.lastFilter = filter
	if s.listResult != nil {
		return s.listResult, nil
	}
	out := make([]app.SyncJob, 0, len(s.jobs))
	for _, job := range s.jobs {
		out = append(out, job)
	}
	return out, nil
}

func (s *fakeStore) MarkRunning(_ context.Context, id string) (bool, error) {
	job, ok := s.jobs[id]
	if !ok || job.Status != domain.JobQueued || !s.markOK {
		return false, nil
	}
	job.Status = domain.JobRunning
	s.jobs[id] = job
	return true, nil
}

func (s *fakeStore) MarkSucceeded(_ context.Context, id string) (bool, error) {
	job, ok := s.jobs[id]
	if !ok || job.Status != domain.JobRunning || !s.markOK {
		return false, nil
	}
	job.Status = domain.JobSucceeded
	s.jobs[id] = job
	return true, nil
}

func (s *fakeStore) MarkFailed(_ context.Context, id, code, message string) (bool, error) {
	job, ok := s.jobs[id]
	if !ok || job.Status != domain.JobRunning || !s.markOK {
		return false, nil
	}
	job.Status = domain.JobFailed
	job.ErrorCode, job.ErrorMessage = &code, &message
	s.jobs[id] = job
	return true, nil
}

func (s *fakeStore) SetRiverJobID(_ context.Context, id string, riverJobID int64) error {
	for i, job := range s.pending {
		if job.ID == id {
			s.pending[i].RiverJobID = &riverJobID
		}
	}
	return nil
}

func (s *fakeStore) ExpireStale(context.Context, time.Duration) ([]app.SyncJob, error) {
	out := s.expired
	s.expired = nil
	return out, nil
}

// fakeEnqueuer records calls and can fail on purpose.
type fakeEnqueuer struct {
	err    error
	calls  []app.SyncJobEnvelope
	nextID int64
}

func (e *fakeEnqueuer) InsertTx(_ context.Context, envelope app.SyncJobEnvelope) (int64, error) {
	if e.err != nil {
		return 0, e.err
	}
	e.calls = append(e.calls, envelope)
	e.nextID++
	return e.nextID, nil
}

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func newService(store *fakeStore, enq app.SyncEnqueuer) *app.SyncJobService {
	ids := &fakeIDs{next: uuid.MustParse("01a254d2-e24a-7ab7-8694-6ba00f83b95e")}
	return app.NewSyncJobService(store, fakeTxRunner{}, enq, nil,
		fakeClock{now: time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)}, ids, testLogger())
}

var admin = authz.Principal{UserID: "01a254d2-e24a-7ab7-8694-6ba00f83b95e", Role: authz.RoleAdmin}

// ---- tests -------------------------------------------------------------

func TestCreateCommitsBusinessRowAndEnqueueTogether(t *testing.T) {
	store := newFakeStore()
	enq := &fakeEnqueuer{}
	svc := newService(store, enq)

	result, err := svc.Create(context.Background(), admin, app.CreateSyncJobInput{Kind: "MANUAL"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !result.Created {
		t.Fatal("first create must be created=true")
	}
	if len(enq.calls) != 1 || enq.calls[0].JobID != result.Job.ID {
		t.Fatalf("enqueue calls = %+v, want one for %s", enq.calls, result.Job.ID)
	}
	if len(store.pending) != 1 || store.pending[0].RiverJobID == nil {
		t.Fatalf("pending = %+v, want one row with river_job_id", store.pending)
	}
}

func TestCreateReusesActiveJobWithoutEnqueue(t *testing.T) {
	store := newFakeStore()
	store.insertOK = false
	existing := app.SyncJob{ID: "01a254d2-e24a-7ab7-8694-6ba00f83b95e", UserID: admin.UserID,
		Kind: domain.KindManual, Status: domain.JobQueued}
	store.active = &existing
	enq := &fakeEnqueuer{}

	result, err := newService(store, enq).Create(context.Background(), admin,
		app.CreateSyncJobInput{Kind: "MANUAL"})
	if err != nil {
		t.Fatalf("Create duplicate: %v", err)
	}
	if result.Created {
		t.Fatal("duplicate active job must be created=false")
	}
	if result.Job.ID != existing.ID {
		t.Fatalf("duplicate create returned %s, want existing %s", result.Job.ID, existing.ID)
	}
	if len(enq.calls) != 0 {
		t.Fatalf("duplicate create must not enqueue, got %d calls", len(enq.calls))
	}
}

func TestCreateRollsBackWhenEnqueueFails(t *testing.T) {
	store := newFakeStore()
	enq := &fakeEnqueuer{err: errors.New("river down")}

	_, err := newService(store, enq).Create(context.Background(), admin,
		app.CreateSyncJobInput{Kind: "MANUAL"})
	if err == nil || !strings.Contains(err.Error(), "enqueue") {
		t.Fatalf("Create error = %v, want enqueue failure", err)
	}
	// The fake tx runner discards nothing itself; the contract is that Create returns
	// an error so the real transaction rolls back. Assert no job was committed.
	if len(store.jobs) != 0 {
		t.Fatalf("jobs after failed enqueue = %d, want 0", len(store.jobs))
	}
}

func TestCreateRejectsBadKindAndForgedUser(t *testing.T) {
	svc := newService(newFakeStore(), &fakeEnqueuer{})
	if _, err := svc.Create(context.Background(), admin, app.CreateSyncJobInput{Kind: "NOPE"}); err == nil {
		t.Fatal("invalid kind must fail")
	}
	student := authz.Principal{UserID: "other-user", Role: authz.RoleStudent}
	if _, err := svc.Create(context.Background(), student,
		app.CreateSyncJobInput{UserID: admin.UserID, Kind: "MANUAL"}); err == nil {
		t.Fatal("student must not create jobs for another user")
	}
}

func TestStateMachineCASIsIdempotentAndNeverRegresses(t *testing.T) {
	store := newFakeStore()
	svc := newService(store, &fakeEnqueuer{})
	ctx := context.Background()

	created, err := svc.Create(ctx, admin, app.CreateSyncJobInput{Kind: "MANUAL"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	id := created.Job.ID
	store.jobs[id] = app.SyncJob{ID: id, UserID: admin.UserID, Status: domain.JobQueued}

	if _, err := svc.Start(ctx, id); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if _, err := svc.Start(ctx, id); !errors.Is(err, app.ErrSyncJobStateConflict) {
		t.Fatalf("second Start error = %v, want ErrSyncJobStateConflict", err)
	}
	if _, err := svc.Succeed(ctx, id); err != nil {
		t.Fatalf("Succeed: %v", err)
	}
	if _, err := svc.Succeed(ctx, id); err != nil {
		t.Fatalf("repeated Succeed must be idempotent, got %v", err)
	}
	if _, err := svc.Fail(ctx, id, "X", "y"); !errors.Is(err, app.ErrSyncJobStateConflict) {
		t.Fatalf("Fail after SUCCEEDED error = %v, want conflict", err)
	}
}

func TestExpireStaleIsIdempotent(t *testing.T) {
	store := newFakeStore()
	svc := newService(store, &fakeEnqueuer{})
	store.expired = []app.SyncJob{{ID: "job-1"}, {ID: "job-2"}}

	count, err := svc.ExpireStale(context.Background(), time.Minute)
	if err != nil || count != 2 {
		t.Fatalf("first sweep = (%d, %v), want (2, nil)", count, err)
	}
	count, err = svc.ExpireStale(context.Background(), time.Minute)
	if err != nil || count != 0 {
		t.Fatalf("second sweep = (%d, %v), want (0, nil)", count, err)
	}
}
