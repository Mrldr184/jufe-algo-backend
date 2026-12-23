package app_test

// Binding use-case tests for the full-sync enrolment on bind AND rebind (W7-R59,
// 《用户与登录》).
//
// L2 layer: fake repo / tx / enqueuer, no SQL. The real transaction + partial unique
// index stay covered by the integration tests (w3_binding_integration_test.go); here we
// pin the use-case boundary: a server-scraped platform is flagged for a full sync and
// enqueued as one BIND job in the same transaction (Create, and Rebind so the new handle
// does not wait for the hourly stale scan), a plugin-only platform is not, and an
// enqueue failure rolls the whole Create/Rebind back.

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
	// pluginAuthorizations is the count DeletePluginData reports; the audit test
	// asserts the unbind row carries it.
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

// recordingPurger is the OJD purge port double: it records the (user, platform) call
// and reports count as the number of deleted submission rows.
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

// newBindingService keeps the pre-rebind-purge call shape: a recording no-op purger is
// enough for Create and for same-handle refreshes, which must not purge anything.
func newBindingService(repo *fakeBindingRepo, enqueuer app.BindSyncEnqueuer) *app.Service {
	return newBindingServiceWithPurger(repo, &recordingPurger{}, enqueuer)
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

func TestCreateRejectsPluginPlatform(t *testing.T) {
	repo := newFakeBindingRepo()
	spy := &bindSyncSpy{created: true}

	_, err := newBindingService(repo, spy).Create(context.Background(),
		bindingStudent, bindingPlugin, "luogu_handle")
	if !errors.Is(err, app.ErrPluginAccountBinding) {
		t.Fatalf("Create(PLUGIN) error = %v，want ErrPluginAccountBinding (422)", err)
	}
	if boundary := problem.AsError(err); boundary == nil || boundary.Status != 422 {
		t.Fatalf("Create(PLUGIN) status = %v，want 422", boundary)
	}
	if len(repo.accounts) != 0 || len(repo.states) != 0 {
		t.Fatalf("插件渠道不得落库：accounts=%d states=%d", len(repo.accounts), len(repo.states))
	}
	if len(spy.calls) != 0 || len(repo.marks) != 0 {
		t.Fatalf("插件渠道不得入队/标记：enqueue=%d marks=%d", len(spy.calls), len(repo.marks))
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

func TestCreatePluginPlatformRejectedWithoutEnqueuePort(t *testing.T) {
	repo := newFakeBindingRepo()

	_, err := newBindingService(repo, nil).Create(context.Background(),
		bindingStudent, bindingPlugin, "luogu_handle")
	if !errors.Is(err, app.ErrPluginAccountBinding) {
		t.Fatalf("插件渠道先返回 422，Create error = %v", err)
	}
	if len(repo.accounts) != 0 {
		t.Fatalf("绑定行数 = %d，want 0", len(repo.accounts))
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

// seedExistingBinding puts one pre-existing binding + its sync state into the fake repo
// WITHOUT going through Create, so the rebind cases observe only the rebind side effects
// (Create would enrol its own full sync and pollute the call counters).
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

// TestRebindEnrolsFullSyncForServerPlatform pins the fix: a server-scraped rebind must
// flag pending_full_sync AND enqueue the BIND job in the same transaction, otherwise the
// new handle waits for the hourly scan (up to 6h). The flag must be written exactly once.
func TestRebindEnrolsFullSyncForServerPlatform(t *testing.T) {
	repo := newFakeBindingRepo()
	spy := &bindSyncSpy{created: true}
	id := seedExistingBinding(repo, bindingServer, "cf_old")

	view, err := newBindingService(repo, spy).Rebind(context.Background(), bindingStudent, id, "cf_new")
	if err != nil {
		t.Fatalf("Rebind(SERVER): %v", err)
	}
	want := bindingCall{userID: bindingUserID, platform: bindingServer}
	if len(repo.marks) != 1 || repo.marks[0] != want {
		t.Fatalf("换绑 MarkPendingFullSync calls = %+v，want exactly %+v（只标记一次，不重复两次）",
			repo.marks, want)
	}
	if !view.State.PendingFullSync {
		t.Fatal("服务端换绑后 sync state 必须 pending_full_sync=true（新 handle 立刻全量重抓）")
	}
	if len(spy.calls) != 1 || spy.calls[0] != want {
		t.Fatalf("换绑 EnqueueBind calls = %+v，want exactly %+v（同一事务内入队一次）",
			spy.calls, want)
	}
	if view.Account.Username != "cf_new" || view.Account.BindingVersion != 2 {
		t.Fatalf("换绑返回 username/version = %q/%d，want cf_new/2",
			view.Account.Username, view.Account.BindingVersion)
	}
}

// TestRebindRejectsPluginPlatform: plugin-channel rows are historical only; PATCH must
// answer 422 without changing the handle, checkpoint or sync state.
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
		t.Fatalf("Rebind(PLUGIN) error = %v，want ErrPluginAccountBinding (422)", err)
	}
	if len(spy.calls) != 0 || len(repo.marks) != 0 {
		t.Fatalf("插件渠道换绑不得入队/标记：enqueue=%d marks=%d", len(spy.calls), len(repo.marks))
	}
	if got := repo.accounts[0]; got.Username != "luogu_old" || got.BindingVersion != 1 {
		t.Fatalf("插件渠道换绑不得改行：%+v", got)
	}
	if repo.states[key].Checkpoint != "plugin-cp" {
		t.Fatalf("checkpoint = %q，want 原值 plugin-cp", repo.states[key].Checkpoint)
	}
}

// TestRebindRollsBackWhenEnqueueFails: the new handle, the version bump and the pending
// flag must all roll back when the BIND job cannot be enqueued (username stays unchanged).
func TestRebindRollsBackWhenEnqueueFails(t *testing.T) {
	repo := newFakeBindingRepo()
	enqueueErr := errors.New("river unavailable")
	spy := &bindSyncSpy{err: enqueueErr}
	id := seedExistingBinding(repo, bindingServer, "cf_old")

	_, err := newBindingService(repo, spy).Rebind(context.Background(), bindingStudent, id, "cf_new")
	if !errors.Is(err, enqueueErr) {
		t.Fatalf("Rebind error = %v，want it to wrap the enqueue failure", err)
	}
	if len(spy.calls) != 1 {
		t.Fatalf("EnqueueBind calls = %+v，want 1（证明确实走到入队才失败）", spy.calls)
	}
	if len(repo.accounts) != 1 {
		t.Fatalf("换绑后绑定行数 = %d，want 1（更新不是新建）", len(repo.accounts))
	}
	if account := repo.accounts[0]; account.Username != "cf_old" || account.BindingVersion != 1 {
		t.Fatalf("入队失败后绑定行 = %+v，want username=cf_old/version=1（同事务回滚）", account)
	}
	if len(repo.marks) != 0 {
		t.Fatalf("入队失败后 pending_full_sync 标记 = %+v，want 回滚为空", repo.marks)
	}
	if state := repo.states[bindingKey(bindingUserID, bindingServer)]; state.PendingFullSync {
		t.Fatal("入队失败后 pending_full_sync = true，want 回滚为 false")
	}
}

// TestRebindFailsLoudlyWithoutEnqueuePort: a server-scraped rebind without the port must
// fail instead of leaving pending_full_sync set with no job behind it.
func TestRebindFailsLoudlyWithoutEnqueuePort(t *testing.T) {
	repo := newFakeBindingRepo()
	id := seedExistingBinding(repo, bindingServer, "cf_old")

	_, err := newBindingService(repo, nil).Rebind(context.Background(), bindingStudent, id, "cf_new")
	if err == nil || !strings.Contains(err.Error(), "sync enqueuer") {
		t.Fatalf("Rebind error = %v，want an explicit sync-enqueuer error", err)
	}
	if account := repo.accounts[0]; account.Username != "cf_old" || account.BindingVersion != 1 {
		t.Fatalf("缺端口时不得落库：绑定行 = %+v，want username=cf_old/version=1", account)
	}
}
