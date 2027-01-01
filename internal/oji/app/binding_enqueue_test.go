package app_test

// Binding use-case tests for the full-sync enrolment on bind AND rebind
// (《用户与登录》): a server-scraped platform is flagged for a full sync and
// enqueued as one BIND job in the same transaction; a plugin-only platform is
// not, and an enqueue failure rolls the whole Create/Rebind back.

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
	"jufe-algo/internal/platform/problem"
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

type bindingCall struct {
	userID   string
	platform string
}

// fakeBindingRepo is an in-memory Repo; the tx fake snapshots it so a rollback really
// discards staged writes.
type fakeBindingRepo struct {
	accounts             []app.Account
	states               map[string]app.SyncState
	marks                []bindingCall
	markErr              error
	pluginAuthorizations int64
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
		if r.accounts[index].ID == id {
			r.accounts[index].Username = username
			r.accounts[index].BoundAt = boundAt
			r.accounts[index].BindingVersion++
			return r.accounts[index], nil
		}
	}
	return app.Account{}, app.ErrAccountNotFound
}

func (r *fakeBindingRepo) EnsureSyncState(_ context.Context, userID, platform, mode string) error {
	r.states[bindingKey(userID, platform)] = app.SyncState{UserID: userID, Platform: platform, Mode: mode, Status: "IDLE"}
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

func (r *fakeBindingRepo) DeletePluginData(context.Context, string, string) (int64, error) {
	deleted := r.pluginAuthorizations
	r.pluginAuthorizations = 0
	return deleted, nil
}

func (r *fakeBindingRepo) GetByUserPlatform(_ context.Context, userID, platform string) (app.Account, error) {
	for _, account := range r.accounts {
		if account.UserID == userID && account.Platform == platform {
			return account, nil
		}
	}
	return app.Account{}, app.ErrAccountNotFound
}

func (r *fakeBindingRepo) HasSyncState(_ context.Context, userID, platform string) (bool, error) {
	_, ok := r.states[bindingKey(userID, platform)]
	return ok, nil
}

func (r *fakeBindingRepo) LockPlatformSlot(context.Context, string, string) error { return nil }

func (r *fakeBindingRepo) CountPluginAuthorizations(context.Context, string, string) (int64, error) {
	return r.pluginAuthorizations, nil
}

func (r *fakeBindingRepo) DeleteByUserPlatform(_ context.Context, userID, platform string) error {
	for index, account := range r.accounts {
		if account.UserID == userID && account.Platform == platform {
			r.accounts = append(r.accounts[:index], r.accounts[index+1:]...)
			break
		}
	}
	delete(r.states, bindingKey(userID, platform))
	return nil
}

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

type recordingPurger struct {
	calls int
	seen  []bindingCall
	count int64
	err   error
}

func (p *recordingPurger) PurgePlatformData(_ context.Context, userID, platform string) (int64, error) {
	p.calls++
	p.seen = append(p.seen, bindingCall{userID: userID, platform: platform})
	if p.err != nil {
		return 0, p.err
	}
	return p.count, nil
}

func newBindingServiceWithPurger(repo *fakeBindingRepo, purger app.DataPurger,
	enqueuer app.BindSyncEnqueuer) *app.Service {
	return app.NewService(repo, bindingTx{repo: repo}, fakeClock{now: bindingNow},
		&fakeIDs{next: uuid.MustParse(bindingID)}, purger, enqueuer, nil, testLogger())
}

func newBindingService(repo *fakeBindingRepo, enqueuer app.BindSyncEnqueuer) *app.Service {
	return newBindingServiceWithPurger(repo, &recordingPurger{}, enqueuer)
}

func TestCreateEnrolsFirstFullSyncForServerPlatform(t *testing.T) {
	repo := newFakeBindingRepo()
	spy := &bindSyncSpy{created: true}
	view, err := newBindingService(repo, spy).Create(context.Background(), bindingStudent, bindingServer, "cf_handle")
	if err != nil {
		t.Fatalf("Create(SERVER): %v", err)
	}
	want := bindingCall{userID: bindingUserID, platform: bindingServer}
	if len(repo.marks) != 1 || repo.marks[0] != want {
		t.Fatalf("MarkPendingFullSync calls = %+v, want only %+v", repo.marks, want)
	}
	if !view.State.PendingFullSync {
		t.Fatal("首次绑定后的 sync state 必须 pending_full_sync=true")
	}
	if len(spy.calls) != 1 || spy.calls[0] != want {
		t.Fatalf("EnqueueBind calls = %+v, want only %+v", spy.calls, want)
	}
	if len(repo.accounts) != 1 {
		t.Fatalf("绑定行数 = %d, want 1", len(repo.accounts))
	}
}

func TestCreateRejectsPluginPlatform(t *testing.T) {
	t.Run("with enqueuer", func(t *testing.T) {
		repo := newFakeBindingRepo()
		spy := &bindSyncSpy{created: true}
		_, err := newBindingService(repo, spy).Create(context.Background(), bindingStudent, bindingPlugin, "luogu_handle")
		if !errors.Is(err, app.ErrPluginAccountBinding) {
			t.Fatalf("error = %v, want ErrPluginAccountBinding", err)
		}
		if boundary := problem.AsError(err); boundary == nil || boundary.Status != 422 {
			t.Fatalf("status = %v, want 422", boundary)
		}
		if len(repo.accounts) != 0 || len(repo.states) != 0 || len(spy.calls) != 0 || len(repo.marks) != 0 {
			t.Fatalf("插件渠道不得落库/入队：accounts=%d states=%d enqueue=%d marks=%d",
				len(repo.accounts), len(repo.states), len(spy.calls), len(repo.marks))
		}
	})
	t.Run("without enqueuer", func(t *testing.T) {
		repo := newFakeBindingRepo()
		_, err := newBindingService(repo, nil).Create(context.Background(), bindingStudent, bindingPlugin, "luogu_handle")
		if !errors.Is(err, app.ErrPluginAccountBinding) || len(repo.accounts) != 0 {
			t.Fatalf("err = %v, accounts = %d, want 422-plugin and no rows", err, len(repo.accounts))
		}
	})
}

func TestBindingCreateRollsBackWhenEnqueueFails(t *testing.T) {
	repo := newFakeBindingRepo()
	enqueueErr := errors.New("river unavailable")
	spy := &bindSyncSpy{err: enqueueErr}
	_, err := newBindingService(repo, spy).Create(context.Background(), bindingStudent, bindingServer, "cf_handle")
	if !errors.Is(err, enqueueErr) {
		t.Fatalf("Create error = %v, want wrapped enqueue failure", err)
	}
	if len(repo.accounts) != 0 || len(repo.states) != 0 || len(repo.marks) != 0 {
		t.Fatalf("入队失败必须回滚：accounts=%d states=%d marks=%v",
			len(repo.accounts), len(repo.states), repo.marks)
	}
}

func TestCreateToleratesActiveJobAtEnqueue(t *testing.T) {
	repo := newFakeBindingRepo()
	spy := &bindSyncSpy{created: false} // (false, nil) = 已有活跃作业的幂等空转
	view, err := newBindingService(repo, spy).Create(context.Background(), bindingStudent, bindingServer, "cf_handle")
	if err != nil {
		t.Fatalf("已有活跃作业不得让绑定失败: %v", err)
	}
	if len(spy.calls) != 1 || len(repo.accounts) != 1 || !view.State.PendingFullSync {
		t.Fatalf("enqueue=%d accounts=%d pending=%v, want 1/1/true", len(spy.calls), len(repo.accounts), view.State.PendingFullSync)
	}
}

func TestCreateFailsLoudlyWithoutEnqueuePort(t *testing.T) {
	repo := newFakeBindingRepo()
	_, err := newBindingService(repo, nil).Create(context.Background(), bindingStudent, bindingServer, "cf_handle")
	if err == nil || !strings.Contains(err.Error(), "sync enqueuer") || len(repo.accounts) != 0 || len(repo.states) != 0 {
		t.Fatalf("err = %v accounts=%d states=%d, want enqueuer error and no rows", err, len(repo.accounts), len(repo.states))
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
	if err != nil || !created || len(store.pending) != 1 {
		t.Fatalf("EnqueueBind = (%v, %v), pending=%d, want (true, nil, 1)", created, err, len(store.pending))
	}
	job := store.pending[0]
	if job.Kind != domain.KindBind || job.UserID != bindingUserID ||
		job.Platform == nil || *job.Platform != bindingServer || len(enqueuer.calls) != 1 ||
		enqueuer.calls[0].Kind != domain.KindBind {
		t.Fatalf("job = %+v envelopes = %+v, want one BIND job", job, enqueuer.calls)
	}
}

func TestEnqueueBindActiveJobIsIdempotentNoOp(t *testing.T) {
	store := newFakeStore()
	store.insertOK = false
	enqueuer := &fakeEnqueuer{}
	sync := app.NewServerSync(app.ServerSyncDeps{
		Jobs: store, Enqueuer: enqueuer, Tx: fakeTxRunner{},
		Clock: fakeClock{now: bindingNow}, IDs: &fakeIDs{next: uuid.MustParse(bindingJobID)},
		Logger: testLogger(),
	})
	created, err := sync.EnqueueBind(context.Background(), bindingUserID, bindingServer)
	if err != nil || created || len(enqueuer.calls) != 0 {
		t.Fatalf("EnqueueBind = (%v, %v), envelopes=%+v, want (false, nil, none)", created, err, enqueuer.calls)
	}
}

// seedExistingBinding puts one pre-existing binding + its sync state into the fake repo
// WITHOUT going through Create.
func seedExistingBinding(repo *fakeBindingRepo, platform, username string) string {
	account := app.Account{
		ID: bindingID, UserID: bindingUserID, Platform: platform, Username: username,
		BindingVersion: 1, BoundAt: bindingNow,
	}
	repo.accounts = append(repo.accounts, account)
	repo.states[bindingKey(bindingUserID, platform)] = app.SyncState{
		UserID: bindingUserID, Platform: platform, Mode: domain.SyncModeFor(platform), Status: "IDLE",
	}
	return account.ID
}

func TestRebindEnrolsFullSyncForServerPlatform(t *testing.T) {
	repo := newFakeBindingRepo()
	spy := &bindSyncSpy{created: true}
	id := seedExistingBinding(repo, bindingServer, "cf_old")
	view, err := newBindingService(repo, spy).Rebind(context.Background(), bindingStudent, id, "cf_new")
	if err != nil {
		t.Fatalf("Rebind(SERVER): %v", err)
	}
	want := bindingCall{userID: bindingUserID, platform: bindingServer}
	if len(repo.marks) != 1 || repo.marks[0] != want || !view.State.PendingFullSync ||
		len(spy.calls) != 1 || spy.calls[0] != want {
		t.Fatalf("marks=%+v enqueue=%+v pending=%v, want one mark+enqueue and pending", repo.marks, spy.calls, view.State.PendingFullSync)
	}
	if view.Account.Username != "cf_new" || view.Account.BindingVersion != 2 {
		t.Fatalf("rebind username/version = %q/%d, want cf_new/2", view.Account.Username, view.Account.BindingVersion)
	}
}

func TestRebindRejectsPluginPlatform(t *testing.T) {
	repo := newFakeBindingRepo()
	spy := &bindSyncSpy{created: true}
	id := seedExistingBinding(repo, bindingPlugin, "luogu_old")
	key := bindingKey(bindingUserID, bindingPlugin)
	state := repo.states[key]
	state.Checkpoint = "plugin-cp"
	repo.states[key] = state

	_, err := newBindingService(repo, spy).Rebind(context.Background(), bindingStudent, id, "luogu_new")
	if !errors.Is(err, app.ErrPluginAccountBinding) {
		t.Fatalf("Rebind(PLUGIN) error = %v, want ErrPluginAccountBinding", err)
	}
	if len(spy.calls) != 0 || len(repo.marks) != 0 {
		t.Fatalf("插件渠道换绑不得入队/标记：enqueue=%d marks=%d", len(spy.calls), len(repo.marks))
	}
	if got := repo.accounts[0]; got.Username != "luogu_old" || got.BindingVersion != 1 || repo.states[key].Checkpoint != "plugin-cp" {
		t.Fatalf("插件渠道换绑不得改行/断点：%+v checkpoint=%q", got, repo.states[key].Checkpoint)
	}
}

func TestRebindRollsBackWhenEnqueueFails(t *testing.T) {
	repo := newFakeBindingRepo()
	enqueueErr := errors.New("river unavailable")
	spy := &bindSyncSpy{err: enqueueErr}
	id := seedExistingBinding(repo, bindingServer, "cf_old")
	_, err := newBindingService(repo, spy).Rebind(context.Background(), bindingStudent, id, "cf_new")
	if !errors.Is(err, enqueueErr) || len(spy.calls) != 1 || len(repo.marks) != 0 {
		t.Fatalf("err=%v enqueue=%d marks=%v, want wrapped failure after one enqueue and no marks", err, len(spy.calls), repo.marks)
	}
	if len(repo.accounts) != 1 || repo.accounts[0].Username != "cf_old" || repo.accounts[0].BindingVersion != 1 {
		t.Fatalf("入队失败后绑定行 = %+v, want cf_old/version=1", repo.accounts)
	}
	if repo.states[bindingKey(bindingUserID, bindingServer)].PendingFullSync {
		t.Fatal("入队失败后 pending_full_sync = true, want false")
	}
}

func TestRebindFailsLoudlyWithoutEnqueuePort(t *testing.T) {
	repo := newFakeBindingRepo()
	id := seedExistingBinding(repo, bindingServer, "cf_old")
	_, err := newBindingService(repo, nil).Rebind(context.Background(), bindingStudent, id, "cf_new")
	if err == nil || !strings.Contains(err.Error(), "sync enqueuer") {
		t.Fatalf("Rebind error = %v, want explicit sync-enqueuer error", err)
	}
	if account := repo.accounts[0]; account.Username != "cf_old" || account.BindingVersion != 1 {
		t.Fatalf("缺端口时不得落库：%+v, want cf_old/version=1", account)
	}
}
