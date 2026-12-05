package task

import (
	"errors"
	"fmt"
	"jufe-algo/app/common/event"
	"jufe-algo/app/core_data/internal/data/model"
	spiderpkg "jufe-algo/app/core_data/internal/spider"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hibiken/asynq"
)

// fakeSpiderJobStore 是 spiderJobStore 的内存实现：按脚本返回错误、记录调用顺序。
type fakeSpiderJobStore struct {
	mu sync.Mutex

	createErrs  []error // 依次返回；nil 表示本次成功（并分配自增 ID）
	created     []model.SpiderRefreshJob
	createCalls int

	expireCalls     int
	expireUserIds   []int64
	expirePlatforms []string
	expireErr       error

	expireAllCalls int
	expireAllErr   error

	activeJobID    int64
	activeJobErr   error
	activeJobCalls int

	activeBindID    int64
	activeBindErr   error
	activeBindCalls int

	lastBindAt    time.Time
	lastBindErr   error
	lastBindCalls int

	marked []markedJob

	pending          bool
	pendingPlatforms []string
	pendingErr       error
	pendingCalls     int

	queuedPlatforms []string
	idlePlatforms   []string

	nextID int64
}

type markedJob struct {
	JobID int64
	Code  string
	Text  string
}

func (f *fakeSpiderJobStore) CreateJob(job *model.SpiderRefreshJob) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createCalls++
	if len(f.createErrs) > 0 {
		err := f.createErrs[0]
		f.createErrs = f.createErrs[1:]
		if err != nil {
			return err
		}
	}
	f.nextID++
	job.ID = f.nextID
	f.created = append(f.created, *job)
	return nil
}

func (f *fakeSpiderJobStore) ExpireStaleActiveJobs(userId int64, platform string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.expireCalls++
	f.expireUserIds = append(f.expireUserIds, userId)
	f.expirePlatforms = append(f.expirePlatforms, platform)
	return f.expireErr
}

func (f *fakeSpiderJobStore) ExpireAllStaleActiveJobs() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.expireAllCalls++
	return f.expireAllErr
}

func (f *fakeSpiderJobStore) ActiveJobID(userId int64, platform string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.activeJobCalls++
	return f.activeJobID, f.activeJobErr
}

func (f *fakeSpiderJobStore) ActiveBindJobID(userId int64) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.activeBindCalls++
	return f.activeBindID, f.activeBindErr
}

func (f *fakeSpiderJobStore) HasPendingFullSync(userId int64) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pendingCalls++
	if f.pendingErr != nil {
		return false, f.pendingErr
	}
	if f.pending {
		return true, nil
	}
	// 与生产实现 gormSpiderJobStore.HasPendingFullSync 一致：按 spider.IsServerSyncEnabled 过滤。
	return hasRunnablePendingFullSync(f.pendingPlatforms), nil
}

func (f *fakeSpiderJobStore) LastBindJobCreatedAt(userId int64) (time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastBindCalls++
	return f.lastBindAt, f.lastBindErr
}

func (f *fakeSpiderJobStore) MarkJobFailed(jobId int64, errorCode string, errText string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.marked = append(f.marked, markedJob{JobID: jobId, Code: errorCode, Text: errText})
}

func (f *fakeSpiderJobStore) MarkPlatformQueued(userId int64, platform string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queuedPlatforms = append(f.queuedPlatforms, platform)
}

func (f *fakeSpiderJobStore) MarkPlatformIdleIfQueued(userId int64, platform string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.idlePlatforms = append(f.idlePlatforms, platform)
}

// fakeAsynqEnqueuer 是 asynqEnqueuer 的 fake：记录投递的任务，按脚本返回错误。
type fakeAsynqEnqueuer struct {
	mu    sync.Mutex
	tasks []*asynq.Task
	errs  []error
}

func (f *fakeAsynqEnqueuer) Enqueue(t *asynq.Task, _ ...asynq.Option) (*asynq.TaskInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tasks = append(f.tasks, t)
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		if err != nil {
			return nil, err
		}
	}
	return &asynq.TaskInfo{ID: "fake-task-id", Type: t.Type()}, nil
}

func (f *fakeAsynqEnqueuer) stats() (int, []*asynq.Task) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.tasks), append([]*asynq.Task(nil), f.tasks...)
}

type fakeSQLStateError struct{ code string }

func (e fakeSQLStateError) Error() string {
	return fmt.Sprintf("ERROR: postgres sqlstate %s", e.code)
}
func (e fakeSQLStateError) SQLState() string { return e.code }

func errActiveJobConflict() error { return fakeSQLStateError{code: "23505"} }

func newTestSpiderTask(store spiderJobStore, enqueuer asynqEnqueuer) *SpiderTask {
	return &SpiderTask{client: enqueuer, store: store, now: time.Now}
}

func decodePayload(t *testing.T, task *asynq.Task) event.SpiderRefreshPayload {
	t.Helper()
	payload, err := event.DecodeSpiderRefreshPayload(task.Payload())
	if err != nil {
		t.Fatalf("DecodeSpiderRefreshPayload() error = %v", err)
	}
	return payload
}

func TestDo_InsertsQueuedJobAndEnqueues(t *testing.T) {
	store := &fakeSpiderJobStore{}
	enqueuer := &fakeAsynqEnqueuer{}
	task := newTestSpiderTask(store, enqueuer)

	jobId, err := task.Do(7, model.SpiderJobKindManual, "", "manual", 3)
	if err != nil {
		t.Fatalf("Do() error = %v", err)
	}
	if jobId != 1 {
		t.Fatalf("Do() jobId = %d, want 1", jobId)
	}
	if store.expireCalls != 0 {
		t.Fatalf("expireCalls = %d, want 0", store.expireCalls)
	}
	if len(store.created) != 1 {
		t.Fatalf("created = %d, want 1", len(store.created))
	}
	got := store.created[0]
	if got.UserID != 7 || got.RequestedBy != 3 || got.Source != "manual" || got.Kind != model.SpiderJobKindManual {
		t.Fatalf("created job = %+v", got)
	}
	if got.Status != model.SpiderJobStatusQueued || got.Platform != "" {
		t.Fatalf("created job = %+v", got)
	}

	n, tasks := enqueuer.stats()
	if n != 1 {
		t.Fatalf("enqueue calls = %d, want 1", n)
	}
	payload := decodePayload(t, tasks[0])
	// payload 的兼容旧字段仅保留用于旧消息解析（执行以 job 行为准）。
	if payload.JobId != 1 || payload.UserId != 7 || !payload.NeedAll || payload.Platform != "" || payload.AllowShrink {
		t.Fatalf("payload = %+v", payload)
	}
	if tasks[0].Type() != event.TypeSpiderRefresh {
		t.Fatalf("task type = %q, want %q", tasks[0].Type(), event.TypeSpiderRefresh)
	}
}

func TestDo_CronPayloadIsIncremental(t *testing.T) {
	store := &fakeSpiderJobStore{}
	enqueuer := &fakeAsynqEnqueuer{}
	task := newTestSpiderTask(store, enqueuer)

	if _, err := task.Do(7, model.SpiderJobKindCron, "", "cron", 0); err != nil {
		t.Fatalf("Do() error = %v", err)
	}
	_, tasks := enqueuer.stats()
	if payload := decodePayload(t, tasks[0]); payload.NeedAll {
		t.Fatalf("cron payload.NeedAll = true, want false（兼容字段按 kind 近似）")
	}
}

func TestDo_PlatformScopeJobMarksQueued(t *testing.T) {
	store := &fakeSpiderJobStore{}
	enqueuer := &fakeAsynqEnqueuer{}
	task := newTestSpiderTask(store, enqueuer)

	if _, err := task.Do(7, model.SpiderJobKindManual, " AtCoder ", "manual", 3); err != nil {
		t.Fatalf("Do() error = %v", err)
	}
	got := store.created[0]
	if got.Platform != "AtCoder" {
		t.Fatalf("platform = %q, want AtCoder（应 TrimSpace）", got.Platform)
	}
	if len(store.queuedPlatforms) != 1 || store.queuedPlatforms[0] != "AtCoder" {
		t.Fatalf("queuedPlatforms = %v, want [AtCoder]（单平台 job 建单时写该平台 queued）", store.queuedPlatforms)
	}
	_, tasks := enqueuer.stats()
	if payload := decodePayload(t, tasks[0]); payload.Platform != "AtCoder" {
		t.Fatalf("payload.Platform = %q, want AtCoder", payload.Platform)
	}
}

func TestDo_BindPayloadCompatibility(t *testing.T) {
	store := &fakeSpiderJobStore{}
	enqueuer := &fakeAsynqEnqueuer{}
	task := newTestSpiderTask(store, enqueuer)

	if _, err := task.Do(7, model.SpiderJobKindBind, "", "bind", 0); err != nil {
		t.Fatalf("Do() error = %v", err)
	}
	_, tasks := enqueuer.stats()
	if payload := decodePayload(t, tasks[0]); !payload.AllowShrink || !payload.NeedAll {
		t.Fatalf("bind payload = %+v, want needAll/allowShrink 兼容近似 true/true", payload)
	}
}

func TestDo_RejectsInvalidUser(t *testing.T) {
	store := &fakeSpiderJobStore{}
	enqueuer := &fakeAsynqEnqueuer{}
	task := newTestSpiderTask(store, enqueuer)

	if _, err := task.Do(0, model.SpiderJobKindManual, "", "manual", 3); !errors.Is(err, ErrInvalidUserID) {
		t.Fatalf("Do() error = %v, want ErrInvalidUserID", err)
	}
	if _, err := task.Do(7, "wat", "", "manual", 3); !errors.Is(err, ErrInvalidJobKind) {
		t.Fatalf("Do() error = %v, want ErrInvalidJobKind", err)
	}
	if store.createCalls != 0 || store.expireCalls != 0 {
		t.Fatalf("createCalls=%d expireCalls=%d, want 0/0", store.createCalls, store.expireCalls)
	}
	if n, _ := enqueuer.stats(); n != 0 {
		t.Fatalf("enqueue calls = %d, want 0", n)
	}
}

func TestDo_ActiveJobConflictReturnsErrActiveRefreshJob(t *testing.T) {
	store := &fakeSpiderJobStore{
		createErrs:  []error{errActiveJobConflict(), errActiveJobConflict()},
		activeJobID: 42,
	}
	enqueuer := &fakeAsynqEnqueuer{}
	task := newTestSpiderTask(store, enqueuer)

	jobId, err := task.Do(7, model.SpiderJobKindManual, "", "manual", 3)
	if !errors.Is(err, ErrActiveRefreshJob) {
		t.Fatalf("Do() error = %v, want ErrActiveRefreshJob", err)
	}
	if jobId != 42 {
		t.Fatalf("Do() jobId = %d, want 42（返回冲突的活跃任务 id 供上层提示）", jobId)
	}
	if store.createCalls != 2 || store.expireCalls != 1 {
		t.Fatalf("createCalls=%d expireCalls=%d, want 2/1（冲突后过期卡死任务重试一次）", store.createCalls, store.expireCalls)
	}
	if n, _ := enqueuer.stats(); n != 0 {
		t.Fatalf("enqueue calls = %d, want 0", n)
	}
}

func TestDo_ExpiresStaleActiveJobThenSucceeds(t *testing.T) {
	store := &fakeSpiderJobStore{createErrs: []error{errActiveJobConflict()}}
	enqueuer := &fakeAsynqEnqueuer{}
	task := newTestSpiderTask(store, enqueuer)

	jobId, err := task.Do(7, model.SpiderJobKindManual, "QOJ", "manual", 3)
	if err != nil {
		t.Fatalf("Do() error = %v", err)
	}
	if jobId != 1 || store.expireCalls != 1 {
		t.Fatalf("jobId=%d expireCalls=%d, want 1/1", jobId, store.expireCalls)
	}
	if store.expireUserIds[0] != 7 || store.expirePlatforms[0] != "QOJ" {
		t.Fatalf("expire(%d,%q), want (7,QOJ)", store.expireUserIds[0], store.expirePlatforms[0])
	}
}

func TestDo_CreateErrorPropagates(t *testing.T) {
	dbErr := errors.New("db down")
	store := &fakeSpiderJobStore{createErrs: []error{dbErr}}
	enqueuer := &fakeAsynqEnqueuer{}
	task := newTestSpiderTask(store, enqueuer)

	if _, err := task.Do(7, model.SpiderJobKindManual, "", "manual", 3); !errors.Is(err, dbErr) {
		t.Fatalf("Do() error = %v, want %v", err, dbErr)
	}
	if store.expireCalls != 0 {
		t.Fatalf("expireCalls = %d, want 0（非活跃冲突不做过期重试）", store.expireCalls)
	}
}

func TestDo_ExpireErrorPropagates(t *testing.T) {
	expireErr := errors.New("db down")
	store := &fakeSpiderJobStore{createErrs: []error{errActiveJobConflict()}, expireErr: expireErr}
	task := newTestSpiderTask(store, &fakeAsynqEnqueuer{})

	if _, err := task.Do(7, model.SpiderJobKindManual, "", "manual", 3); !errors.Is(err, expireErr) {
		t.Fatalf("Do() error = %v, want %v", err, expireErr)
	}
	if store.createCalls != 1 {
		t.Fatalf("createCalls = %d, want 1", store.createCalls)
	}
}

func TestDo_EnqueueFailureMarksJobFailedAndRollsBackQueued(t *testing.T) {
	enqueueErr := errors.New("redis down")
	store := &fakeSpiderJobStore{}
	enqueuer := &fakeAsynqEnqueuer{errs: []error{enqueueErr}}
	task := newTestSpiderTask(store, enqueuer)

	jobId, err := task.Do(7, model.SpiderJobKindManual, "AtCoder", "manual", 3)
	if !errors.Is(err, enqueueErr) {
		t.Fatalf("Do() error = %v, want %v", err, enqueueErr)
	}
	if jobId != 1 {
		t.Fatalf("Do() jobId = %d, want 1", jobId)
	}
	if len(store.marked) != 1 || store.marked[0].JobID != 1 || store.marked[0].Code != "enqueue_failed" {
		t.Fatalf("marked = %+v, want [job=1 code=enqueue_failed]", store.marked)
	}
	if !strings.Contains(store.marked[0].Text, "redis down") {
		t.Fatalf("markedErr = %q, want 含原始错误", store.marked[0].Text)
	}
	if len(store.idlePlatforms) != 1 || store.idlePlatforms[0] != "AtCoder" {
		t.Fatalf("idlePlatforms = %v, want [AtCoder]（入队失败要把 queued 回滚 idle）", store.idlePlatforms)
	}
}

func TestDo_NilEnqueuerMarksJobFailed(t *testing.T) {
	store := &fakeSpiderJobStore{}
	task := newTestSpiderTask(store, nil)

	if _, err := task.Do(7, model.SpiderJobKindManual, "", "manual", 3); !errors.Is(err, ErrNilAsynqClient) {
		t.Fatalf("Do() error = %v, want ErrNilAsynqClient", err)
	}
	if len(store.marked) != 1 {
		t.Fatalf("marked = %+v, want 1 条 failed 兜底", store.marked)
	}
}

func TestDo_DuplicateEnqueueIsIdempotentSuccess(t *testing.T) {
	store := &fakeSpiderJobStore{}
	enqueuer := &fakeAsynqEnqueuer{errs: []error{fmt.Errorf("%w", asynq.ErrTaskIDConflict)}}
	task := newTestSpiderTask(store, enqueuer)

	if _, err := task.Do(7, model.SpiderJobKindManual, "", "manual", 3); err != nil {
		t.Fatalf("Do() error = %v, want nil（asynq TaskID 去重视为已入队）", err)
	}
	if len(store.marked) != 0 {
		t.Fatalf("marked = %+v, want none", store.marked)
	}
}

func TestIsActiveJobConflict(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "sentinel", err: ErrActiveRefreshJob, want: true},
		{name: "sqlstate 23505", err: fakeSQLStateError{code: "23505"}, want: true},
		{name: "sqlstate 23503 is not active conflict", err: fakeSQLStateError{code: "23503"}, want: false},
		{name: "index name in text", err: errors.New(`duplicate key value violates unique constraint "uq_spider_jobs_active"`), want: true},
		{name: "plain error", err: errors.New("dial tcp: i/o timeout"), want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isActiveJobConflict(tc.err); got != tc.want {
				t.Fatalf("isActiveJobConflict(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestEnsureBindJob_CreatesMergedJob(t *testing.T) {
	store := &fakeSpiderJobStore{}
	enqueuer := &fakeAsynqEnqueuer{}
	task := newTestSpiderTask(store, enqueuer)

	jobId, err := task.EnsureBindJob(7, "bind", 3)
	if err != nil || jobId != 1 {
		t.Fatalf("EnsureBindJob() = (%d,%v), want (1,nil)", jobId, err)
	}
	got := store.created[0]
	if got.Kind != model.SpiderJobKindBind || got.Platform != "" || got.Source != "bind" || got.RequestedBy != 3 {
		t.Fatalf("created bind job = %+v（必须是 kind=bind/platform='' 的合并任务）", got)
	}
	if len(store.queuedPlatforms) != 0 {
		t.Fatalf("queuedPlatforms = %v, want none（全平台任务不预写 queued）", store.queuedPlatforms)
	}
	if n, _ := enqueuer.stats(); n != 1 {
		t.Fatalf("enqueue calls = %d, want 1", n)
	}
}

func TestEnsureBindJob_SkipsWhenActiveBindExists(t *testing.T) {
	store := &fakeSpiderJobStore{activeBindID: 9}
	enqueuer := &fakeAsynqEnqueuer{}
	task := newTestSpiderTask(store, enqueuer)

	jobId, err := task.EnsureBindJob(7, "bind", 3)
	if err != nil || jobId != 0 {
		t.Fatalf("EnsureBindJob() = (%d,%v), want (0,nil)", jobId, err)
	}
	if store.createCalls != 0 {
		t.Fatalf("createCalls = %d, want 0（已有活跃 bind 任务不新建）", store.createCalls)
	}
}

func TestEnsureBindJob_SkipsOnOtherActiveConflict(t *testing.T) {
	store := &fakeSpiderJobStore{createErrs: []error{errActiveJobConflict(), errActiveJobConflict()}}
	enqueuer := &fakeAsynqEnqueuer{}
	task := newTestSpiderTask(store, enqueuer)

	jobId, err := task.EnsureBindJob(7, "bind", 3)
	if err != nil || jobId != 0 {
		t.Fatalf("EnsureBindJob() = (%d,%v), want (0,nil)（其它范围活跃任务收尾会补投/cron 兜底）", jobId, err)
	}
	if n, _ := enqueuer.stats(); n != 0 {
		t.Fatalf("enqueue calls = %d, want 0", n)
	}
}

func TestDispatchBindFollowup_NoPending(t *testing.T) {
	store := &fakeSpiderJobStore{pending: false}
	task := newTestSpiderTask(store, &fakeAsynqEnqueuer{})

	jobId, err := task.DispatchBindFollowup(7)
	if err != nil || jobId != 0 || store.createCalls != 0 {
		t.Fatalf("DispatchBindFollowup() = (%d,%v) createCalls=%d, want (0,nil,0)", jobId, err, store.createCalls)
	}
}

func TestDispatchBindFollowup_CreatesMergedJob(t *testing.T) {
	store := &fakeSpiderJobStore{pending: true}
	enqueuer := &fakeAsynqEnqueuer{}
	task := newTestSpiderTask(store, enqueuer)

	jobId, err := task.DispatchBindFollowup(7)
	if err != nil || jobId != 1 {
		t.Fatalf("DispatchBindFollowup() = (%d,%v), want (1,nil)", jobId, err)
	}
	got := store.created[0]
	if got.Source != SourceBindFollowup || got.Kind != model.SpiderJobKindBind || got.Platform != "" || got.RequestedBy != 0 {
		t.Fatalf("followup job = %+v", got)
	}
	if n, _ := enqueuer.stats(); n != 1 {
		t.Fatalf("enqueue calls = %d, want 1", n)
	}
}

func TestDispatchBindFollowup_SkipsWhenActiveJobExists(t *testing.T) {
	store := &fakeSpiderJobStore{pending: true, activeJobID: 5}
	task := newTestSpiderTask(store, &fakeAsynqEnqueuer{})

	jobId, err := task.DispatchBindFollowup(7)
	if err != nil || jobId != 0 || store.createCalls != 0 {
		t.Fatalf("DispatchBindFollowup() = (%d,%v) createCalls=%d, want (0,nil,0)", jobId, err, store.createCalls)
	}
}

func TestDispatchBindFollowup_SkipsWithinMinInterval(t *testing.T) {
	store := &fakeSpiderJobStore{pending: true, lastBindAt: time.Now().Add(-30 * time.Second)}
	task := newTestSpiderTask(store, &fakeAsynqEnqueuer{})

	jobId, err := task.DispatchBindFollowup(7)
	if err != nil || jobId != 0 || store.createCalls != 0 {
		t.Fatalf("DispatchBindFollowup() = (%d,%v) createCalls=%d, want (0,nil,0)（60s 防自激）", jobId, err, store.createCalls)
	}
}

func TestDispatchBindFollowup_AllowsAfterMinInterval(t *testing.T) {
	store := &fakeSpiderJobStore{pending: true, lastBindAt: time.Now().Add(-2 * time.Minute)}
	task := newTestSpiderTask(store, &fakeAsynqEnqueuer{})

	jobId, err := task.DispatchBindFollowup(7)
	if err != nil || jobId != 1 {
		t.Fatalf("DispatchBindFollowup() = (%d,%v), want (1,nil)", jobId, err)
	}
}

func TestDispatchBindFollowup_StoreErrorPropagates(t *testing.T) {
	pendingErr := errors.New("db down")
	store := &fakeSpiderJobStore{pending: true, pendingErr: pendingErr}
	task := newTestSpiderTask(store, &fakeAsynqEnqueuer{})

	if _, err := task.DispatchBindFollowup(7); !errors.Is(err, pendingErr) {
		t.Fatalf("DispatchBindFollowup() error = %v, want %v", err, pendingErr)
	}
}

func TestDispatchBindFollowup_SkipsInvalidUser(t *testing.T) {
	store := &fakeSpiderJobStore{pending: true}
	task := newTestSpiderTask(store, &fakeAsynqEnqueuer{})

	if jobId, err := task.DispatchBindFollowup(0); jobId != 0 || err != nil {
		t.Fatalf("DispatchBindFollowup(0) = (%d,%v), want (0,nil)", jobId, err)
	}
	if store.pendingCalls != 0 {
		t.Fatalf("pendingCalls = %d, want 0", store.pendingCalls)
	}
}

func TestExpireStaleActiveJobsAll(t *testing.T) {
	store := &fakeSpiderJobStore{}
	task := newTestSpiderTask(store, &fakeAsynqEnqueuer{})
	task.ExpireStaleActiveJobsAll()
	if store.expireAllCalls != 1 {
		t.Fatalf("expireAllCalls = %d, want 1", store.expireAllCalls)
	}
}

// ---------------------------------------------------------------------------
// pending_full_sync 过滤（无服务端凭据平台不得触发 bind 合并补跑）
// ---------------------------------------------------------------------------

type fakeTaskProvider struct{ name string }

func (p fakeTaskProvider) Name() string { return p.name }

type fakeTaskCredentialProvider struct {
	name       string
	hasCredits bool
}

func (p fakeTaskCredentialProvider) Name() string               { return p.name }
func (p fakeTaskCredentialProvider) HasServerCredentials() bool { return p.hasCredits }

var registerTaskTestProvidersOnce sync.Once

func registerTaskTestProviders() {
	registerTaskTestProvidersOnce.Do(func() {
		spiderpkg.Register(fakeTaskProvider{name: spiderpkg.CodeForces})
		spiderpkg.Register(fakeTaskCredentialProvider{name: spiderpkg.LuoGu, hasCredits: false})
		spiderpkg.Register(fakeTaskCredentialProvider{name: spiderpkg.QOJ, hasCredits: false})
	})
}

func TestHasPendingFullSyncIgnoresClientSyncOnlyPlatform(t *testing.T) {
	registerTaskTestProviders()
	store := &fakeSpiderJobStore{pendingPlatforms: []string{spiderpkg.LuoGu}}
	task := newTestSpiderTask(store, &fakeAsynqEnqueuer{})

	pending, err := task.store.HasPendingFullSync(7)
	if err != nil || pending {
		t.Fatalf("HasPendingFullSync = (%v,%v), want (false,nil)（洛谷脏标不得触发补跑）", pending, err)
	}
	jobId, err := task.DispatchBindFollowup(7)
	if err != nil || jobId != 0 {
		t.Fatalf("DispatchBindFollowup() = (%d,%v), want (0,nil)", jobId, err)
	}
	if store.createCalls != 0 {
		t.Fatalf("createCalls = %d, want 0（不得补投任务）", store.createCalls)
	}
}

func TestHasPendingFullSyncKeepsServerPlatform(t *testing.T) {
	registerTaskTestProviders()
	store := &fakeSpiderJobStore{pendingPlatforms: []string{spiderpkg.QOJ, spiderpkg.CodeForces}}
	task := newTestSpiderTask(store, &fakeAsynqEnqueuer{})

	pending, err := task.store.HasPendingFullSync(7)
	if err != nil || !pending {
		t.Fatalf("HasPendingFullSync = (%v,%v), want (true,nil)", pending, err)
	}
	jobId, err := task.DispatchBindFollowup(7)
	if err != nil || jobId != 1 {
		t.Fatalf("DispatchBindFollowup() = (%d,%v), want (1,nil)", jobId, err)
	}
	if len(store.created) != 1 || store.created[0].Source != SourceBindFollowup {
		t.Fatalf("created = %+v, want 1 个 bind_followup 合并任务", store.created)
	}
}

// TestHasRunnablePendingFullSync 是过滤逻辑的纯函数矩阵：
// 含任一服务端可抓取平台即为 true；全是无凭据平台/未知平台则为 false。
func TestHasRunnablePendingFullSync(t *testing.T) {
	registerTaskTestProviders()
	cases := []struct {
		name      string
		platforms []string
		want      bool
	}{
		{name: "仅洛谷脏标", platforms: []string{spiderpkg.LuoGu}, want: false},
		{name: "仅 QOJ 脏标", platforms: []string{spiderpkg.QOJ}, want: false},
		{name: "洛谷 + CodeForces", platforms: []string{spiderpkg.LuoGu, spiderpkg.CodeForces}, want: true},
		{name: "CodeForces 在前", platforms: []string{spiderpkg.CodeForces, spiderpkg.LuoGu}, want: true},
		{name: "空列表", platforms: nil, want: false},
		{name: "未知平台不触发", platforms: []string{"UnknownOJ"}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := hasRunnablePendingFullSync(tc.platforms); got != tc.want {
				t.Fatalf("hasRunnablePendingFullSync(%v) = %v, want %v", tc.platforms, got, tc.want)
			}
		})
	}
}
