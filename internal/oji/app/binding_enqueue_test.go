package app_test

// Binding use-case tests for the bind-time full-sync enrolment (W7-R59, 08 §2.6-4).
//
// L2 layer: fake repo / tx / enqueuer, no SQL. The real transaction + partial unique
// index stay covered by the integration tests (w3_binding_integration_test.go); here we
// pin the use-case boundary: a server-scraped platform is flagged for a full sync and
// enqueued as one BIND job in the same transaction, a plugin-only platform is not, and
// an enqueue failure rolls the whole Create back.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/platform/authz"
)

const (
	bindingID     = "0192f0c4-7a3b-7c4d-8e9f-0000000b0001"
	bindingJobID  = "01a254d2-e24a-7ab7-8694-6ba00f83b95e"
	bindingUserID = "0192f0c4-7a3b-7c4d-8e9f-0000000b0002"
	bindingServer = "CODEFORCES"
	bindingPlugin = "LUOGU"
)

var (
	bindingNow     = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	bindingStudent = authz.Principal{UserID: bindingUserID, Role: authz.RoleStudent}
)

// bindingCall is one (user, platform) side-effect assertion.
type bindingCall struct {
	userID   string
	platform string
}

// fakeBindingRepo is an in-memory Repo; the tx fake snapshots it so a rollback really
// discards staged writes, mirroring platform/db's "error rolls back the unit of work".
type fakeBindingRepo struct {
	accounts []app.Account
	states   map[string]app.SyncState
	marks    []bindingCall
	markErr  error
}

func newFakeBindingRepo() *fakeBindingRepo {
	return &fakeBindingRepo{states: map[string]app.SyncState{}}
}

func bindingKey(userID, platform string) string { return userID + "/" + platform }

func (r *fakeBindingRepo) Create(_ context.Context, in app.CreateAccount) (app.Account, error) {
	account := app.Account{
		ID: in.ID, UserID: in.UserID, Platform: in.Platform, Username: in.Username,
		BindingVersion: 1, BoundAt: in.BoundAt,
	}
	r.accounts = append(r.accounts, account)
	return account, nil
}

func (r *fakeBindingRepo) GetByID(_ context.Context, id string) (app.Account, error) {
	for _, account := range r.accounts {
		if account.ID == id {
			return account, nil
		}
	}
	return app.Account{}, app.ErrAccountNotFound
}

func (r *fakeBindingRepo) ListByUser(_ context.Context, userID string) ([]app.Account, error) {
	out := make([]app.Account, 0, len(r.accounts))
	for _, account := range r.accounts {
		if account.UserID == userID {
			out = append(out, account)
		}
	}
	return out, nil
}

func (r *fakeBindingRepo) UsernameTaken(context.Context, string, string, string) (bool, error) {
	return false, nil
}

func (r *fakeBindingRepo) UserPlatformTaken(context.Context, string, string) (bool, error) {
	return false, nil
}

func (r *fakeBindingRepo) UpdateUsername(_ context.Context, id, username string, boundAt time.Time) (app.Account, error) {
	for index := range r.accounts {
		if r.accounts[index].ID != id {
			continue
		}
		r.accounts[index].Username = username
		r.accounts[index].BoundAt = boundAt
		r.accounts[index].BindingVersion++
		return r.accounts[index], nil
	}
	return app.Account{}, app.ErrAccountNotFound
}

func (r *fakeBindingRepo) EnsureSyncState(_ context.Context, userID, platform, mode string) error {
	r.states[bindingKey(userID, platform)] = app.SyncState{
		UserID: userID, Platform: platform, Mode: mode, Status: "IDLE",
	}
	return nil
}

func (r *fakeBindingRepo) GetSyncState(_ context.Context, userID, platform string) (app.SyncState, error) {
	state, ok := r.states[bindingKey(userID, platform)]
	if !ok {
		return app.SyncState{}, app.ErrAccountNotFound
	}
	return state, nil
}

func (r *fakeBindingRepo) MarkPendingFullSync(_ context.Context, userID, platform string) error {
	r.marks = append(r.marks, bindingCall{userID: userID, platform: platform})
	if r.markErr != nil {
		return r.markErr
	}
	key := bindingKey(userID, platform)
	state := r.states[key]
	state.PendingFullSync = true
	state.Checkpoint = ""
	r.states[key] = state
	return nil
}

func (r *fakeBindingRepo) Delete(_ context.Context, account app.Account) error {
	for index := range r.accounts {
		if r.accounts[index].ID == account.ID {
			r.accounts = append(r.accounts[:index], r.accounts[index+1:]...)
			return nil
		}
	}
	return app.ErrAccountNotFound
}

func (r *fakeBindingRepo) DeletePluginData(context.Context, string, string) error { return nil }

// bindingSnapshot is the fake repo state a failed unit of work must discard.
type bindingSnapshot struct {
	accounts []app.Account
	states   map[string]app.SyncState
	marks    []bindingCall
}

func (r *fakeBindingRepo) snapshot() bindingSnapshot {
	states := make(map[string]app.SyncState, len(r.states))
	for key, state := range r.states {
		states[key] = state
	}
	return bindingSnapshot{
		accounts: append([]app.Account(nil), r.accounts...),
		states:   states,
		marks:    append([]bindingCall(nil), r.marks...),
	}
}

func (r *fakeBindingRepo) restore(snapshot bindingSnapshot) {
	r.accounts, r.states, r.marks = snapshot.accounts, snapshot.states, snapshot.marks
}

// bindingTx mimics platform/db: only a nil callback commits the staged writes.
type bindingTx struct{ repo *fakeBindingRepo }

func (t bindingTx) WithTx(ctx context.Context, fn func(context.Context) error) error {
	snapshot := t.repo.snapshot()
	if err := fn(ctx); err != nil {
		t.repo.restore(snapshot)
		return err
	}
	return nil
}

// bindSyncSpy records the bind-time enrolment calls and can fail on purpose.
type bindSyncSpy struct {
	calls   []bindingCall
	created bool
	err     error
}

func (s *bindSyncSpy) EnqueueBind(_ context.Context, userID, platform string) (bool, error) {
	s.calls = append(s.calls, bindingCall{userID: userID, platform: platform})
	if s.err != nil {
		return false, s.err
	}
	return s.created, nil
}

func newBindingService(repo *fakeBindingRepo, enqueuer app.BindSyncEnqueuer) *app.Service {
	return app.NewService(repo, bindingTx{repo: repo}, fakeClock{now: bindingNow},
		&fakeIDs{next: uuid.MustParse(bindingID)}, nil, enqueuer)
}

func TestCreateEnrolsFirstFullSyncForServerPlatform(t *testing.T) {
	repo := newFakeBindingRepo()
	spy := &bindSyncSpy{created: true}

	view, err := newBindingService(repo, spy).Create(context.Background(),
		bindingStudent, bindingServer, "cf_handle")
	if err != nil {
		t.Fatalf("Create(SERVER): %v", err)
	}
	want := bindingCall{userID: bindingUserID, platform: bindingServer}
	if len(repo.marks) != 1 || repo.marks[0] != want {
		t.Fatalf("MarkPendingFullSync calls = %+v，want exactly %+v", repo.marks, want)
	}
	if !view.State.PendingFullSync {
		t.Fatal("首次绑定后的 sync state 必须 pending_full_sync=true（首次全量）")
	}
	if len(spy.calls) != 1 || spy.calls[0] != want {
		t.Fatalf("EnqueueBind calls = %+v，want exactly %+v", spy.calls, want)
	}
	if len(repo.accounts) != 1 {
		t.Fatalf("绑定行数 = %d，want 1", len(repo.accounts))
	}
}

func TestCreateSkipsEnrolmentForPluginPlatform(t *testing.T) {
	repo := newFakeBindingRepo()
	spy := &bindSyncSpy{created: true}

	view, err := newBindingService(repo, spy).Create(context.Background(),
		bindingStudent, bindingPlugin, "luogu_handle")
	if err != nil {
		t.Fatalf("Create(PLUGIN): %v", err)
	}
	if len(spy.calls) != 0 {
		t.Fatalf("插件平台不得入队，EnqueueBind calls = %+v", spy.calls)
	}
	if len(repo.marks) != 0 {
		t.Fatalf("插件平台不得标记首次全量，MarkPendingFullSync calls = %+v", repo.marks)
	}
	if view.State.PendingFullSync || view.State.Mode != domain.SyncModePlugin {
		t.Fatalf("插件平台 sync state = %+v，want mode=PLUGIN/pending=false", view.State)
	}
	if len(repo.accounts) != 1 {
		t.Fatalf("绑定行数 = %d，want 1", len(repo.accounts))
	}
}

func TestBindingCreateRollsBackWhenEnqueueFails(t *testing.T) {
	repo := newFakeBindingRepo()
	enqueueErr := errors.New("river unavailable")
	spy := &bindSyncSpy{err: enqueueErr}

	_, err := newBindingService(repo, spy).Create(context.Background(),
		bindingStudent, bindingServer, "cf_handle")
	if !errors.Is(err, enqueueErr) {
		t.Fatalf("Create error = %v，want it to wrap the enqueue failure", err)
	}
	if len(repo.accounts) != 0 {
		t.Fatalf("入队失败后绑定行 = %d，want 0（同事务回滚）", len(repo.accounts))
	}
	if len(repo.states) != 0 {
		t.Fatalf("入队失败后 sync_states 行 = %d，want 0（同事务回滚）", len(repo.states))
	}
	if len(repo.marks) != 0 {
		t.Fatalf("入队失败后 pending_full_sync 标记 = %+v，want 回滚为空", repo.marks)
	}
}

func TestCreateToleratesActiveJobAtEnqueue(t *testing.T) {
	repo := newFakeBindingRepo()
	spy := &bindSyncSpy{created: false} // (false, nil) = 已有活跃作业的幂等空转

	view, err := newBindingService(repo, spy).Create(context.Background(),
		bindingStudent, bindingServer, "cf_handle")
	if err != nil {
		t.Fatalf("已有活跃作业不得让绑定失败: %v", err)
	}
	if len(spy.calls) != 1 {
		t.Fatalf("EnqueueBind calls = %+v，want 1", spy.calls)
	}
	if len(repo.accounts) != 1 || !view.State.PendingFullSync {
		t.Fatalf("绑定行/pending = %d/%v，want 1/true", len(repo.accounts), view.State.PendingFullSync)
	}
}

func TestCreateFailsLoudlyWithoutEnqueuePort(t *testing.T) {
	repo := newFakeBindingRepo()

	_, err := newBindingService(repo, nil).Create(context.Background(),
		bindingStudent, bindingServer, "cf_handle")
	if err == nil || !strings.Contains(err.Error(), "sync enqueuer") {
		t.Fatalf("Create error = %v，want an explicit sync-enqueuer error", err)
	}
	if len(repo.accounts) != 0 || len(repo.states) != 0 {
		t.Fatalf("缺端口时不得落库：绑定 %d 行 / sync_states %d 行",
			len(repo.accounts), len(repo.states))
	}
}

func TestCreatePluginPlatformNeedsNoEnqueuePort(t *testing.T) {
	repo := newFakeBindingRepo()

	if _, err := newBindingService(repo, nil).Create(context.Background(),
		bindingStudent, bindingPlugin, "luogu_handle"); err != nil {
		t.Fatalf("插件平台不需要入队端口，Create error = %v", err)
	}
	if len(repo.accounts) != 1 {
		t.Fatalf("绑定行数 = %d，want 1", len(repo.accounts))
	}
}

func TestEnqueueBindCreatesKindBindJob(t *testing.T) {
	store := newFakeStore()
	enqueuer := &fakeEnqueuer{}
	sync := app.NewServerSync(app.ServerSyncDeps{
		Jobs: store, Enqueuer: enqueuer, Tx: fakeTxRunner{},
		Clock: fakeClock{now: bindingNow}, IDs: &fakeIDs{next: uuid.MustParse(bindingJobID)},
		Logger: testLogger(),
	})

	created, err := sync.EnqueueBind(context.Background(), bindingUserID, bindingServer)
	if err != nil || !created {
		t.Fatalf("EnqueueBind = (%v, %v)，want (true, nil)", created, err)
	}
	if len(store.pending) != 1 {
		t.Fatalf("sync_jobs rows = %d，want 1", len(store.pending))
	}
	job := store.pending[0]
	if job.Kind != domain.KindBind || job.UserID != bindingUserID ||
		job.Platform == nil || *job.Platform != bindingServer {
		t.Fatalf("job = %+v，want kind=BIND user=%s platform=%s", job, bindingUserID, bindingServer)
	}
	if len(enqueuer.calls) != 1 || enqueuer.calls[0].Kind != domain.KindBind {
		t.Fatalf("enqueue envelopes = %+v，want one BIND envelope", enqueuer.calls)
	}
}

func TestEnqueueBindActiveJobIsIdempotentNoOp(t *testing.T) {
	store := newFakeStore()
	store.insertOK = false // 活跃唯一键命中：- 不新建作业、不重复入队
	enqueuer := &fakeEnqueuer{}
	sync := app.NewServerSync(app.ServerSyncDeps{
		Jobs: store, Enqueuer: enqueuer, Tx: fakeTxRunner{},
		Clock: fakeClock{now: bindingNow}, IDs: &fakeIDs{next: uuid.MustParse(bindingJobID)},
		Logger: testLogger(),
	})

	created, err := sync.EnqueueBind(context.Background(), bindingUserID, bindingServer)
	if err != nil || created {
		t.Fatalf("EnqueueBind = (%v, %v)，want (false, nil)", created, err)
	}
	if len(enqueuer.calls) != 0 {
		t.Fatalf("已有活跃作业时不得重复入队，envelopes = %+v", enqueuer.calls)
	}
}
