package task

import (
	"cwxu-algo/app/common/event"
	"cwxu-algo/app/core_data/internal/data/model"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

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

	activeJobID    int64
	activeJobErr   error
	activeJobCalls int

	markedJobIds []int64
	markedErrs   []string

	pending      bool
	pendingErr   error
	pendingCalls int

	nextID uint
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

func (f *fakeSpiderJobStore) ActiveJobID(userId int64, platform string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.activeJobCalls++
	return f.activeJobID, f.activeJobErr
}

func (f *fakeSpiderJobStore) MarkJobFailed(jobId int64, errText string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.markedJobIds = append(f.markedJobIds, jobId)
	f.markedErrs = append(f.markedErrs, errText)
}

func (f *fakeSpiderJobStore) HasPendingFullSync(userId int64) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pendingCalls++
	return f.pending, f.pendingErr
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
	return &SpiderTask{client: enqueuer, store: store}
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

	jobId, err := task.Do(7, true, "manual", 3, "", false)
	if err != nil {
		t.Fatalf("Do() error = %v", err)
	}
	if jobId != 1 {
		t.Fatalf("Do() jobId = %d, want 1", jobId)
	}
	if store.expireCalls != 0 {
		t.Fatalf("expireCalls = %d, want 0（正常路径必须先直接 INSERT，不做先查后插）", store.expireCalls)
	}
	if len(store.created) != 1 {
		t.Fatalf("created = %d, want 1", len(store.created))
	}
	got := store.created[0]
	if got.UserID != 7 || got.RequesterID != 3 || got.Source != "manual" {
		t.Fatalf("created job = %+v", got)
	}
	if got.Status != jobStatusQueued {
		t.Fatalf("status = %q, want %q", got.Status, jobStatusQueued)
	}
	if !got.NeedAll || got.AllowShrink {
		t.Fatalf("needAll=%v allowShrink=%v, want true/false", got.NeedAll, got.AllowShrink)
	}
	if got.TargetPlatform != "" || got.CurrentPlatform != "" || got.TotalPlatforms != 0 {
		t.Fatalf("full scope job = %+v, want empty target/current & 0 total", got)
	}

	n, tasks := enqueuer.stats()
	if n != 1 {
		t.Fatalf("enqueue calls = %d, want 1", n)
	}
	payload := decodePayload(t, tasks[0])
	if payload.JobId != 1 || payload.UserId != 7 || !payload.NeedAll || payload.Platform != "" || payload.AllowShrink {
		t.Fatalf("payload = %+v", payload)
	}
	if tasks[0].Type() != event.TypeSpiderRefresh {
		t.Fatalf("task type = %q, want %q", tasks[0].Type(), event.TypeSpiderRefresh)
	}
	if len(store.markedJobIds) != 0 {
		t.Fatalf("marked = %v, want none", store.markedJobIds)
	}
}

func TestDo_PlatformScopeJob(t *testing.T) {
	store := &fakeSpiderJobStore{}
	enqueuer := &fakeAsynqEnqueuer{}
	task := newTestSpiderTask(store, enqueuer)

	if _, err := task.Do(7, true, "manual", 3, " AtCoder ", false); err != nil {
		t.Fatalf("Do() error = %v", err)
	}
	got := store.created[0]
	if got.TargetPlatform != "AtCoder" || got.CurrentPlatform != "AtCoder" {
		t.Fatalf("target/current = %q/%q, want AtCoder（应 TrimSpace）", got.TargetPlatform, got.CurrentPlatform)
	}
	if got.TotalPlatforms != 1 {
		t.Fatalf("totalPlatforms = %d, want 1", got.TotalPlatforms)
	}
	_, tasks := enqueuer.stats()
	if payload := decodePayload(t, tasks[0]); payload.Platform != "AtCoder" {
		t.Fatalf("payload.Platform = %q, want AtCoder", payload.Platform)
	}
}

func TestDo_RejectsInvalidUser(t *testing.T) {
	store := &fakeSpiderJobStore{}
	enqueuer := &fakeAsynqEnqueuer{}
	task := newTestSpiderTask(store, enqueuer)

	if _, err := task.Do(0, true, "manual", 3, "", false); !errors.Is(err, ErrInvalidUserID) {
		t.Fatalf("Do() error = %v, want ErrInvalidUserID", err)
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

	jobId, err := task.Do(7, true, "manual", 3, "", false)
	if !errors.Is(err, ErrActiveRefreshJob) {
		t.Fatalf("Do() error = %v, want ErrActiveRefreshJob", err)
	}
	if jobId != 42 {
		t.Fatalf("Do() jobId = %d, want 42（返回冲突的活跃任务 id 供上层提示）", jobId)
	}
	if store.createCalls != 2 {
		t.Fatalf("createCalls = %d, want 2（冲突后过期僵尸任务重试一次）", store.createCalls)
	}
	if store.expireCalls != 1 {
		t.Fatalf("expireCalls = %d, want 1", store.expireCalls)
	}
	if n, _ := enqueuer.stats(); n != 0 {
		t.Fatalf("enqueue calls = %d, want 0", n)
	}
}

func TestDo_ExpiresStaleActiveJobThenSucceeds(t *testing.T) {
	store := &fakeSpiderJobStore{createErrs: []error{errActiveJobConflict()}}
	enqueuer := &fakeAsynqEnqueuer{}
	task := newTestSpiderTask(store, enqueuer)

	jobId, err := task.Do(7, true, "manual", 3, "QOJ", false)
	if err != nil {
		t.Fatalf("Do() error = %v", err)
	}
	if jobId != 1 {
		t.Fatalf("Do() jobId = %d, want 1", jobId)
	}
	if store.expireCalls != 1 {
		t.Fatalf("expireCalls = %d, want 1", store.expireCalls)
	}
	if store.expireUserIds[0] != 7 || store.expirePlatforms[0] != "QOJ" {
		t.Fatalf("expire(%d,%q), want (7,QOJ)", store.expireUserIds[0], store.expirePlatforms[0])
	}
	if n, _ := enqueuer.stats(); n != 1 {
		t.Fatalf("enqueue calls = %d, want 1", n)
	}
}

func TestDo_TextFallbackRecognizesUniqueViolation(t *testing.T) {
	textErr := errors.New(`ERROR: duplicate key value violates unique constraint "uq_spider_jobs_active"`)
	store := &fakeSpiderJobStore{createErrs: []error{textErr, textErr}, activeJobID: 8}
	task := newTestSpiderTask(store, &fakeAsynqEnqueuer{})

	if _, err := task.Do(7, true, "manual", 3, "", false); !errors.Is(err, ErrActiveRefreshJob) {
		t.Fatalf("Do() error = %v, want ErrActiveRefreshJob（错误文本兜底）", err)
	}
	if store.activeJobCalls != 1 {
		t.Fatalf("activeJobCalls = %d, want 1", store.activeJobCalls)
	}
}

func TestDo_CreateErrorPropagates(t *testing.T) {
	dbErr := errors.New("db down")
	store := &fakeSpiderJobStore{createErrs: []error{dbErr}}
	enqueuer := &fakeAsynqEnqueuer{}
	task := newTestSpiderTask(store, enqueuer)

	if _, err := task.Do(7, true, "manual", 3, "", false); !errors.Is(err, dbErr) {
		t.Fatalf("Do() error = %v, want %v", err, dbErr)
	}
	if store.expireCalls != 0 {
		t.Fatalf("expireCalls = %d, want 0（非唯一冲突不做过期重试）", store.expireCalls)
	}
	if n, _ := enqueuer.stats(); n != 0 {
		t.Fatalf("enqueue calls = %d, want 0", n)
	}
}

func TestDo_ExpireErrorPropagates(t *testing.T) {
	expireErr := errors.New("db down")
	store := &fakeSpiderJobStore{createErrs: []error{errActiveJobConflict()}, expireErr: expireErr}
	enqueuer := &fakeAsynqEnqueuer{}
	task := newTestSpiderTask(store, enqueuer)

	if _, err := task.Do(7, true, "manual", 3, "", false); !errors.Is(err, expireErr) {
		t.Fatalf("Do() error = %v, want %v", err, expireErr)
	}
	if store.createCalls != 1 {
		t.Fatalf("createCalls = %d, want 1", store.createCalls)
	}
	if n, _ := enqueuer.stats(); n != 0 {
		t.Fatalf("enqueue calls = %d, want 0", n)
	}
}

func TestDo_EnqueueFailureMarksJobFailed(t *testing.T) {
	enqueueErr := errors.New("redis down")
	store := &fakeSpiderJobStore{}
	enqueuer := &fakeAsynqEnqueuer{errs: []error{enqueueErr}}
	task := newTestSpiderTask(store, enqueuer)

	jobId, err := task.Do(7, true, "manual", 3, "", false)
	if !errors.Is(err, enqueueErr) {
		t.Fatalf("Do() error = %v, want %v", err, enqueueErr)
	}
	if jobId != 1 {
		t.Fatalf("Do() jobId = %d, want 1", jobId)
	}
	if len(store.markedJobIds) != 1 || store.markedJobIds[0] != 1 {
		t.Fatalf("marked = %v, want [1]（投递失败必须立即落 failed）", store.markedJobIds)
	}
	if !strings.Contains(store.markedErrs[0], "redis down") {
		t.Fatalf("markedErr = %q, want 含原始错误", store.markedErrs[0])
	}
}

func TestDo_NilEnqueuerMarksJobFailed(t *testing.T) {
	store := &fakeSpiderJobStore{}
	task := newTestSpiderTask(store, nil)

	if _, err := task.Do(7, true, "manual", 3, "", false); !errors.Is(err, ErrNilAsynqClient) {
		t.Fatalf("Do() error = %v, want ErrNilAsynqClient", err)
	}
	if len(store.markedJobIds) != 1 {
		t.Fatalf("marked = %v, want 1 条 failed 兜底", store.markedJobIds)
	}
}

func TestDo_DuplicateEnqueueIsIdempotentSuccess(t *testing.T) {
	store := &fakeSpiderJobStore{}
	enqueuer := &fakeAsynqEnqueuer{errs: []error{fmt.Errorf("%w", asynq.ErrTaskIDConflict)}}
	task := newTestSpiderTask(store, enqueuer)

	if _, err := task.Do(7, true, "manual", 3, "", false); err != nil {
		t.Fatalf("Do() error = %v, want nil（asynq TaskID 去重视为已入队）", err)
	}
	if len(store.markedJobIds) != 0 {
		t.Fatalf("marked = %v, want none", store.markedJobIds)
	}
}

func TestIsActiveJobUniqueViolation(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "sqlstate 23505", err: fakeSQLStateError{code: "23505"}, want: true},
		{name: "sqlstate 23503 is not active conflict", err: fakeSQLStateError{code: "23503"}, want: false},
		{name: "index name in text", err: errors.New(`duplicate key value violates unique constraint "uq_spider_jobs_active"`), want: true},
		{name: "generic duplicate text", err: errors.New("ERROR: duplicate key value violates unique constraint"), want: true},
		{name: "plain error", err: errors.New("dial tcp: i/o timeout"), want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isActiveJobUniqueViolation(tc.err); got != tc.want {
				t.Fatalf("isActiveJobUniqueViolation(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestDispatchPendingFullSync_NoPendingBinding(t *testing.T) {
	store := &fakeSpiderJobStore{pending: false}
	enqueuer := &fakeAsynqEnqueuer{}
	task := newTestSpiderTask(store, enqueuer)

	jobId, err := task.DispatchPendingFullSync(7)
	if err != nil || jobId != 0 {
		t.Fatalf("DispatchPendingFullSync() = (%d, %v), want (0, nil)", jobId, err)
	}
	if store.createCalls != 0 {
		t.Fatalf("createCalls = %d, want 0", store.createCalls)
	}
	if n, _ := enqueuer.stats(); n != 0 {
		t.Fatalf("enqueue calls = %d, want 0", n)
	}
}

func TestDispatchPendingFullSync_QueuesFullFollowupJob(t *testing.T) {
	store := &fakeSpiderJobStore{pending: true}
	enqueuer := &fakeAsynqEnqueuer{}
	task := newTestSpiderTask(store, enqueuer)

	jobId, err := task.DispatchPendingFullSync(7)
	if err != nil {
		t.Fatalf("DispatchPendingFullSync() error = %v", err)
	}
	if jobId != 1 {
		t.Fatalf("jobId = %d, want 1", jobId)
	}
	if store.pendingCalls != 1 {
		t.Fatalf("pendingCalls = %d, want 1", store.pendingCalls)
	}
	got := store.created[0]
	if got.Source != SourceBindFollowup {
		t.Fatalf("source = %q, want %q", got.Source, SourceBindFollowup)
	}
	if !got.NeedAll || !got.AllowShrink {
		t.Fatalf("needAll=%v allowShrink=%v, want true/true（换绑新账号允许缩水）", got.NeedAll, got.AllowShrink)
	}
	if got.RequesterID != 0 || got.TargetPlatform != "" || got.Status != jobStatusQueued {
		t.Fatalf("followup job = %+v", got)
	}
	_, tasks := enqueuer.stats()
	if len(tasks) != 1 {
		t.Fatalf("enqueue calls = %d, want 1", len(tasks))
	}
	payload := decodePayload(t, tasks[0])
	if payload.JobId != 1 || payload.UserId != 7 || !payload.NeedAll || !payload.AllowShrink || payload.Platform != "" {
		t.Fatalf("payload = %+v", payload)
	}
}

func TestDispatchPendingFullSync_ActiveJobIsNotAnError(t *testing.T) {
	store := &fakeSpiderJobStore{
		pending:     true,
		createErrs:  []error{errActiveJobConflict(), errActiveJobConflict()},
		activeJobID: 9,
	}
	task := newTestSpiderTask(store, &fakeAsynqEnqueuer{})

	jobId, err := task.DispatchPendingFullSync(7)
	if err != nil {
		t.Fatalf("DispatchPendingFullSync() error = %v, want nil（已有活跃任务时交给后续收尾）", err)
	}
	if jobId != 9 {
		t.Fatalf("jobId = %d, want 9", jobId)
	}
}

func TestDispatchPendingFullSync_StoreErrorPropagates(t *testing.T) {
	pendingErr := errors.New("db down")
	store := &fakeSpiderJobStore{pending: true, pendingErr: pendingErr}
	enqueuer := &fakeAsynqEnqueuer{}
	task := newTestSpiderTask(store, enqueuer)

	if _, err := task.DispatchPendingFullSync(7); !errors.Is(err, pendingErr) {
		t.Fatalf("DispatchPendingFullSync() error = %v, want %v", err, pendingErr)
	}
	if store.createCalls != 0 {
		t.Fatalf("createCalls = %d, want 0", store.createCalls)
	}
}

func TestDispatchPendingFullSync_DoErrorPropagates(t *testing.T) {
	createErr := errors.New("db down")
	store := &fakeSpiderJobStore{pending: true, createErrs: []error{createErr}}
	task := newTestSpiderTask(store, &fakeAsynqEnqueuer{})

	if _, err := task.DispatchPendingFullSync(7); !errors.Is(err, createErr) {
		t.Fatalf("DispatchPendingFullSync() error = %v, want %v", err, createErr)
	}
}

func TestDispatchPendingFullSync_SkipsInvalidUser(t *testing.T) {
	store := &fakeSpiderJobStore{pending: true}
	task := newTestSpiderTask(store, &fakeAsynqEnqueuer{})

	if jobId, err := task.DispatchPendingFullSync(0); jobId != 0 || err != nil {
		t.Fatalf("DispatchPendingFullSync(0) = (%d, %v), want (0, nil)", jobId, err)
	}
	if store.pendingCalls != 0 {
		t.Fatalf("pendingCalls = %d, want 0", store.pendingCalls)
	}
}
