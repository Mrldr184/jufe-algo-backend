package service

import (
	"context"
	"errors"
	"fmt"
	"jufe-algo/app/common/event"
	"jufe-algo/app/core_data/internal/data/model"
	"jufe-algo/app/core_data/internal/spider"
	"sync"
	"testing"
	"time"

	"github.com/hibiken/asynq"
	"gorm.io/gorm"
)

type fakeSpiderLoader struct {
	mu          sync.Mutex
	calls       int
	inflight    int
	maxInflight int
	err         error
	block       chan struct{}

	lastJobId    int64
	lastUserId   int64
	lastKind     string
	lastPlatform string
}

func (f *fakeSpiderLoader) LoadData(jobId int64, userId int64, kind string, targetPlatform string) error {
	f.mu.Lock()
	f.calls++
	f.inflight++
	f.lastJobId, f.lastUserId, f.lastKind, f.lastPlatform = jobId, userId, kind, targetPlatform
	if f.inflight > f.maxInflight {
		f.maxInflight = f.inflight
	}
	block := f.block
	err := f.err
	f.mu.Unlock()

	if block != nil {
		<-block
	}

	f.mu.Lock()
	f.inflight--
	f.mu.Unlock()
	return err
}

func (f *fakeSpiderLoader) stats() (calls int, maxInflight int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, f.maxInflight
}

type fakeJobStore struct {
	mu           sync.Mutex
	job          spiderJobSnapshot
	jobErr       error
	requeued     bool
	requeueErr   error
	requeueCalls int
	jobCalls     int
}

func (f *fakeJobStore) Job(jobId int64) (spiderJobSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.jobCalls++
	return f.job, f.jobErr
}

func (f *fakeJobStore) RequeueFailed(jobId int64) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requeueCalls++
	return f.requeued, f.requeueErr
}

// fakeFollowupDispatcher 记录 bind 合并补投调用（生产实现 task.BindFollowupDispatcher）。
type fakeFollowupDispatcher struct {
	mu       sync.Mutex
	calls    int
	userIds  []int64
	jobId    int64
	err      error
	closed   int
	closeErr error
}

func (f *fakeFollowupDispatcher) DispatchBindFollowup(userId int64) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.userIds = append(f.userIds, userId)
	return f.jobId, f.err
}

func (f *fakeFollowupDispatcher) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed++
	return f.closeErr
}

func (f *fakeFollowupDispatcher) stats() (calls int, userIds []int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, append([]int64(nil), f.userIds...)
}

func newFakeConsumer(spider SpiderLoader, jobs spiderJobStore, retryCount int) *Consumer {
	return &Consumer{
		spider:       spider,
		jobs:         jobs,
		retryCountFn: func(context.Context) int { return retryCount },
	}
}

// newFakeConsumerWithFollowup 构造带 bind 补投 fake 的消费者。
func newFakeConsumerWithFollowup(spider SpiderLoader, jobs spiderJobStore, retryCount int, followup PendingFullSyncDispatcher) *Consumer {
	c := newFakeConsumer(spider, jobs, retryCount)
	c.followup = followup
	return c
}

func mustSpiderTask(t *testing.T, jobId int64) *asynq.Task {
	t.Helper()
	task, err := event.NewSpiderRefreshTask(event.SpiderRefreshPayload{UserId: 1, JobId: jobId, NeedAll: true})
	if err != nil {
		t.Fatalf("NewSpiderRefreshTask() error = %v", err)
	}
	return task
}

func queuedJob(userId int64, kind, platform string) spiderJobSnapshot {
	return spiderJobSnapshot{UserID: userId, Kind: kind, Platform: platform, Status: model.SpiderJobStatusQueued}
}

func TestShouldSkipSpiderJob(t *testing.T) {
	cases := []struct {
		name    string
		status  string
		retried bool
		want    bool
	}{
		{name: "success always skipped", status: model.SpiderJobStatusSuccess, retried: false, want: true},
		{name: "success skipped even on retry", status: model.SpiderJobStatusSuccess, retried: true, want: true},
		{name: "expired always skipped", status: model.SpiderJobStatusExpired, retried: false, want: true},
		{name: "expired skipped even on retry", status: model.SpiderJobStatusExpired, retried: true, want: true},
		{name: "failed duplicate skipped", status: model.SpiderJobStatusFailed, retried: false, want: true},
		{name: "failed asynq retry allowed", status: model.SpiderJobStatusFailed, retried: true, want: false},
		{name: "queued runs", status: model.SpiderJobStatusQueued, retried: false, want: false},
		{name: "running runs", status: model.SpiderJobStatusRunning, retried: false, want: false},
		{name: "unknown status runs", status: "", retried: false, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := shouldSkipSpiderJob(tc.status, tc.retried)
			if got != tc.want {
				t.Fatalf("shouldSkipSpiderJob(%q, %v) = %v, want %v", tc.status, tc.retried, got, tc.want)
			}
		})
	}
}

func TestIsPermanentSpiderError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "rebind empty fetch", err: ErrRebindEmptyFetch, want: true},
		{name: "wrapped rebind empty fetch", err: fmt.Errorf("%w：旧数据已保留", ErrRebindEmptyFetch), want: true},
		{name: "credentials not configured", err: spider.ErrCredentialsNotConfigured, want: true},
		{name: "wrapped credentials not configured", err: fmt.Errorf("洛谷: %w", spider.ErrCredentialsNotConfigured), want: true},
		{name: "unbound platform", err: errors.New("未绑定 OJ 平台"), want: true},
		{name: "missing plugin", err: errors.New("平台插件不存在"), want: true},
		{name: "flattened credentials error", err: errors.New("LuoGu: 洛谷未配置服务端抓取账号，请使用浏览器同步插件上传提交记录"), want: true},
		{name: "transient network error", err: errors.New("dial tcp: i/o timeout"), want: false},
		{name: "http 502", err: errors.New("CodeForces API 502"), want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isPermanentSpiderError(tc.err); got != tc.want {
				t.Fatalf("isPermanentSpiderError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestHandleSpiderRefresh_InvalidPayloadIsPermanent(t *testing.T) {
	c := newFakeConsumer(&fakeSpiderLoader{}, &fakeJobStore{}, 0)
	task := asynq.NewTask(event.TypeSpiderRefresh, []byte("{invalid-json"))
	err := c.HandleSpiderRefresh(context.Background(), task)
	if !errors.Is(err, asynq.SkipRetry) {
		t.Fatalf("HandleSpiderRefresh() error = %v, want SkipRetry", err)
	}
}

func TestHandleSpiderRefresh_JobNotFoundIsPermanent(t *testing.T) {
	loader := &fakeSpiderLoader{}
	c := newFakeConsumer(loader, &fakeJobStore{jobErr: gorm.ErrRecordNotFound}, 0)
	err := c.HandleSpiderRefresh(context.Background(), mustSpiderTask(t, 11))
	if !errors.Is(err, asynq.SkipRetry) {
		t.Fatalf("HandleSpiderRefresh() error = %v, want SkipRetry", err)
	}
	if calls, _ := loader.stats(); calls != 0 {
		t.Fatalf("LoadData calls = %d, want 0", calls)
	}
}

func TestHandleSpiderRefresh_SkipsSucceededJob(t *testing.T) {
	loader := &fakeSpiderLoader{}
	job := queuedJob(1, model.SpiderJobKindManual, "")
	job.Status = model.SpiderJobStatusSuccess
	c := newFakeConsumer(loader, &fakeJobStore{job: job}, 0)
	if err := c.HandleSpiderRefresh(context.Background(), mustSpiderTask(t, 12)); err != nil {
		t.Fatalf("HandleSpiderRefresh() error = %v", err)
	}
	if calls, _ := loader.stats(); calls != 0 {
		t.Fatalf("LoadData calls = %d, want 0", calls)
	}
}

func TestHandleSpiderRefresh_SkipsExpiredJob(t *testing.T) {
	loader := &fakeSpiderLoader{}
	job := queuedJob(1, model.SpiderJobKindManual, "")
	job.Status = model.SpiderJobStatusExpired
	c := newFakeConsumer(loader, &fakeJobStore{job: job}, 0)
	if err := c.HandleSpiderRefresh(context.Background(), mustSpiderTask(t, 13)); err != nil {
		t.Fatalf("HandleSpiderRefresh() error = %v", err)
	}
	if calls, _ := loader.stats(); calls != 0 {
		t.Fatalf("LoadData calls = %d, want 0（expired 终态直接跳过）", calls)
	}
}

func TestHandleSpiderRefresh_SkipsFailedDuplicateWithoutRetry(t *testing.T) {
	loader := &fakeSpiderLoader{}
	job := queuedJob(1, model.SpiderJobKindManual, "")
	job.Status = model.SpiderJobStatusFailed
	jobs := &fakeJobStore{job: job}
	c := newFakeConsumer(loader, jobs, 0)
	if err := c.HandleSpiderRefresh(context.Background(), mustSpiderTask(t, 14)); err != nil {
		t.Fatalf("HandleSpiderRefresh() error = %v", err)
	}
	if calls, _ := loader.stats(); calls != 0 {
		t.Fatalf("LoadData calls = %d, want 0", calls)
	}
	if jobs.requeueCalls != 0 {
		t.Fatalf("RequeueFailed calls = %d, want 0", jobs.requeueCalls)
	}
}

func TestHandleSpiderRefresh_RerunsFailedJobOnAsynqRetry(t *testing.T) {
	loader := &fakeSpiderLoader{}
	job := queuedJob(1, model.SpiderJobKindManual, "")
	job.Status = model.SpiderJobStatusFailed
	jobs := &fakeJobStore{job: job, requeued: true}
	c := newFakeConsumer(loader, jobs, 1)
	if err := c.HandleSpiderRefresh(context.Background(), mustSpiderTask(t, 15)); err != nil {
		t.Fatalf("HandleSpiderRefresh() error = %v", err)
	}
	if calls, _ := loader.stats(); calls != 1 {
		t.Fatalf("LoadData calls = %d, want 1", calls)
	}
	if jobs.requeueCalls != 1 {
		t.Fatalf("RequeueFailed calls = %d, want 1", jobs.requeueCalls)
	}
}

// TestHandleSpiderRefresh_UsesJobRowAsTruth 验证执行行为取自 job 行（kind/platform），
// 而不是 payload 里兼容保留的旧字段（needAll/allowShrink）。
func TestHandleSpiderRefresh_UsesJobRowAsTruth(t *testing.T) {
	loader := &fakeSpiderLoader{}
	job := queuedJob(7, model.SpiderJobKindBind, "")
	c := newFakeConsumer(loader, &fakeJobStore{job: job}, 0)
	if err := c.HandleSpiderRefresh(context.Background(), mustSpiderTask(t, 16)); err != nil {
		t.Fatalf("HandleSpiderRefresh() error = %v", err)
	}
	if loader.lastJobId != 16 || loader.lastUserId != 7 || loader.lastKind != model.SpiderJobKindBind || loader.lastPlatform != "" {
		t.Fatalf("LoadData args = (%d,%d,%q,%q), want (16,7,bind,empty)", loader.lastJobId, loader.lastUserId, loader.lastKind, loader.lastPlatform)
	}
}

func TestHandleSpiderRefresh_TransientErrorPropagatesForRetry(t *testing.T) {
	transient := errors.New("dial tcp: i/o timeout")
	loader := &fakeSpiderLoader{err: transient}
	c := newFakeConsumer(loader, &fakeJobStore{job: queuedJob(1, model.SpiderJobKindCron, "")}, 0)
	err := c.HandleSpiderRefresh(context.Background(), mustSpiderTask(t, 17))
	if !errors.Is(err, transient) {
		t.Fatalf("HandleSpiderRefresh() error = %v, want %v", err, transient)
	}
	if errors.Is(err, asynq.SkipRetry) {
		t.Fatalf("瞬态错误不应返回 SkipRetry，否则不会被指数退避重试")
	}
}

func TestHandleSpiderRefresh_PermanentErrorReturnsSkipRetry(t *testing.T) {
	loader := &fakeSpiderLoader{err: fmt.Errorf("%w：新账号返回 0 条", ErrRebindEmptyFetch)}
	c := newFakeConsumer(loader, &fakeJobStore{job: queuedJob(1, model.SpiderJobKindManual, "")}, 0)
	err := c.HandleSpiderRefresh(context.Background(), mustSpiderTask(t, 18))
	if !errors.Is(err, asynq.SkipRetry) {
		t.Fatalf("HandleSpiderRefresh() error = %v, want SkipRetry", err)
	}
}

func TestHandleSpiderRefresh_CredentialsNotConfiguredReturnsSkipRetry(t *testing.T) {
	loader := &fakeSpiderLoader{err: fmt.Errorf("洛谷: %w", spider.ErrCredentialsNotConfigured)}
	c := newFakeConsumer(loader, &fakeJobStore{job: queuedJob(1, model.SpiderJobKindManual, "")}, 0)
	err := c.HandleSpiderRefresh(context.Background(), mustSpiderTask(t, 19))
	if !errors.Is(err, asynq.SkipRetry) {
		t.Fatalf("HandleSpiderRefresh() error = %v, want SkipRetry", err)
	}
	if !errors.Is(err, spider.ErrCredentialsNotConfigured) {
		t.Fatalf("HandleSpiderRefresh() error = %v, want 保留 ErrCredentialsNotConfigured（多 %%w 包装）", err)
	}
}

func TestHandleSpiderRefresh_SerializesDuplicateDeliveries(t *testing.T) {
	block := make(chan struct{})
	loader := &fakeSpiderLoader{block: block}
	job := queuedJob(1, model.SpiderJobKindCron, "")
	job.Status = model.SpiderJobStatusRunning
	c := newFakeConsumer(loader, &fakeJobStore{job: job}, 0)
	task := mustSpiderTask(t, 20)

	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = c.HandleSpiderRefresh(context.Background(), task)
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(block)
	wg.Wait()

	calls, maxInflight := loader.stats()
	if calls != 2 {
		t.Fatalf("LoadData calls = %d, want 2", calls)
	}
	if maxInflight != 1 {
		t.Fatalf("并发执行数 = %d, want 1（同一 job 必须串行）", maxInflight)
	}
}

func TestJobLocks_ReleaseCleansUp(t *testing.T) {
	var locks jobLocks
	release := locks.acquire(3)
	release()
	release2 := locks.acquire(3)
	locks.mu.Lock()
	n := len(locks.locks)
	locks.mu.Unlock()
	release2()
	if n != 1 {
		t.Fatalf("acquire 后 locks 数量 = %d, want 1", n)
	}
	locks.mu.Lock()
	defer locks.mu.Unlock()
	if len(locks.locks) != 0 {
		t.Fatalf("release 后 locks 数量 = %d, want 0", len(locks.locks))
	}
}

func TestStart_RequiresDependencies(t *testing.T) {
	if err := (&Consumer{}).Start(); err == nil {
		t.Fatal("Start() error = nil, want error（依赖缺失必须显式失败）")
	}
}

// TestStart_FailsFastWhenRedisUnreachable 验证 Redis 不可用时启动阶段就报错（而不是带病监听 HTTP）。
func TestStart_FailsFastWhenRedisUnreachable(t *testing.T) {
	c := NewConsumer(
		asynq.RedisClientOpt{Addr: "127.0.0.1:1", DialTimeout: 300 * time.Millisecond},
		&fakeSpiderLoader{},
		nil,
	)
	err := c.Start()
	if err == nil {
		c.Shutdown()
		t.Fatal("Start() error = nil, want Redis 连接失败错误")
	}
	// 失败后 server 不能残留在 Consumer 上，允许调用方重试或直接退出。
	c.Shutdown()
}

// TestHandleSpiderRefresh_DispatchesBindFollowupOnSuccess：
// 任务成功（finishJob 已释放活跃唯一键）后必须检查 pending_full_sync 并补投合并 bind 任务。
func TestHandleSpiderRefresh_DispatchesBindFollowupOnSuccess(t *testing.T) {
	jobs := &fakeJobStore{job: queuedJob(7, model.SpiderJobKindManual, "")}
	followup := &fakeFollowupDispatcher{jobId: 88}
	c := newFakeConsumerWithFollowup(&fakeSpiderLoader{}, jobs, 0, followup)

	if err := c.HandleSpiderRefresh(context.Background(), mustSpiderTask(t, 21)); err != nil {
		t.Fatalf("HandleSpiderRefresh() error = %v", err)
	}
	calls, userIds := followup.stats()
	if calls != 1 {
		t.Fatalf("DispatchBindFollowup calls = %d, want 1", calls)
	}
	if len(userIds) != 1 || userIds[0] != 7 {
		t.Fatalf("DispatchBindFollowup userIds = %v, want [7]", userIds)
	}
}

// TestHandleSpiderRefresh_FollowupAfterBindJobSuccess：
// bind 任务自身成功后仍会再检查 pending（防换绑期间又变更），由 60s 间隔+活跃任务检查防自激。
func TestHandleSpiderRefresh_FollowupAfterBindJobSuccess(t *testing.T) {
	jobs := &fakeJobStore{job: queuedJob(7, model.SpiderJobKindBind, "")}
	followup := &fakeFollowupDispatcher{}
	c := newFakeConsumerWithFollowup(&fakeSpiderLoader{}, jobs, 0, followup)

	if err := c.HandleSpiderRefresh(context.Background(), mustSpiderTask(t, 22)); err != nil {
		t.Fatalf("HandleSpiderRefresh() error = %v", err)
	}
	if calls, _ := followup.stats(); calls != 1 {
		t.Fatalf("DispatchBindFollowup calls = %d, want 1", calls)
	}
}

// TestHandleSpiderRefresh_FollowupErrorDoesNotFailJob：补投失败只记日志，主任务仍算成功。
func TestHandleSpiderRefresh_FollowupErrorDoesNotFailJob(t *testing.T) {
	jobs := &fakeJobStore{job: queuedJob(7, model.SpiderJobKindManual, "")}
	followup := &fakeFollowupDispatcher{err: errors.New("redis down")}
	c := newFakeConsumerWithFollowup(&fakeSpiderLoader{}, jobs, 0, followup)

	if err := c.HandleSpiderRefresh(context.Background(), mustSpiderTask(t, 23)); err != nil {
		t.Fatalf("HandleSpiderRefresh() error = %v, want nil（补投失败不得影响主任务）", err)
	}
	if calls, _ := followup.stats(); calls != 1 {
		t.Fatalf("DispatchBindFollowup calls = %d, want 1", calls)
	}
}

// TestHandleSpiderRefresh_NoFollowupOnJobFailure：主任务失败时由 asynq 重试，不做补投。
func TestHandleSpiderRefresh_NoFollowupOnJobFailure(t *testing.T) {
	jobs := &fakeJobStore{job: queuedJob(7, model.SpiderJobKindManual, "")}
	followup := &fakeFollowupDispatcher{}
	c := newFakeConsumerWithFollowup(&fakeSpiderLoader{err: errors.New("dial tcp: i/o timeout")}, jobs, 0, followup)

	if err := c.HandleSpiderRefresh(context.Background(), mustSpiderTask(t, 24)); err == nil {
		t.Fatal("HandleSpiderRefresh() error = nil, want transient error")
	}
	if calls, _ := followup.stats(); calls != 0 {
		t.Fatalf("DispatchBindFollowup calls = %d, want 0（失败任务不补投）", calls)
	}
}

// TestConsumerShutdown_ClosesFollowupDispatcher：停机时释放补跑投递器的连接（幂等委托）。
func TestConsumerShutdown_ClosesFollowupDispatcher(t *testing.T) {
	followup := &fakeFollowupDispatcher{}
	c := &Consumer{followup: followup}
	c.Shutdown()
	c.Shutdown()
	followup.mu.Lock()
	closed := followup.closed
	followup.mu.Unlock()
	if closed < 1 {
		t.Fatalf("Close calls = %d, want >= 1", closed)
	}
}
