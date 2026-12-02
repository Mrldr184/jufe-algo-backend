package service

import (
	"context"
	"cwxu-algo/app/common/event"
	"errors"
	"fmt"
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
}

func (f *fakeSpiderLoader) LoadData(jobId int64, userId int64, needAll bool, targetPlatform string, allowShrink bool) error {
	f.mu.Lock()
	f.calls++
	f.inflight++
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
	status       string
	statusErr    error
	requeued     bool
	requeueErr   error
	requeueCalls int
}

func (f *fakeJobStore) Status(jobId int64) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status, f.statusErr
}

func (f *fakeJobStore) RequeueFailed(jobId int64) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requeueCalls++
	return f.requeued, f.requeueErr
}

func newFakeConsumer(spider SpiderLoader, jobs spiderJobStore, retryCount int) *Consumer {
	return &Consumer{
		spider:       spider,
		jobs:         jobs,
		retryCountFn: func(context.Context) int { return retryCount },
	}
}

func mustSpiderTask(t *testing.T, jobId int64) *asynq.Task {
	t.Helper()
	task, err := event.NewSpiderRefreshTask(event.SpiderRefreshPayload{UserId: 1, JobId: jobId, NeedAll: true})
	if err != nil {
		t.Fatalf("NewSpiderRefreshTask() error = %v", err)
	}
	return task
}

func TestShouldSkipSpiderJob(t *testing.T) {
	cases := []struct {
		name    string
		status  string
		retried bool
		want    bool
	}{
		{name: "success always skipped", status: jobStatusSuccess, retried: false, want: true},
		{name: "success skipped even on retry", status: jobStatusSuccess, retried: true, want: true},
		{name: "failed duplicate skipped", status: jobStatusFailed, retried: false, want: true},
		{name: "failed asynq retry allowed", status: jobStatusFailed, retried: true, want: false},
		{name: "queued runs", status: jobStatusQueued, retried: false, want: false},
		{name: "running runs", status: jobStatusRunning, retried: false, want: false},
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
		{name: "unbound platform", err: errors.New("未绑定 OJ 平台"), want: true},
		{name: "missing plugin", err: errors.New("平台插件不存在"), want: true},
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
	c := newFakeConsumer(loader, &fakeJobStore{statusErr: gorm.ErrRecordNotFound}, 0)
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
	c := newFakeConsumer(loader, &fakeJobStore{status: jobStatusSuccess}, 0)
	if err := c.HandleSpiderRefresh(context.Background(), mustSpiderTask(t, 12)); err != nil {
		t.Fatalf("HandleSpiderRefresh() error = %v", err)
	}
	if calls, _ := loader.stats(); calls != 0 {
		t.Fatalf("LoadData calls = %d, want 0", calls)
	}
}

func TestHandleSpiderRefresh_SkipsFailedDuplicateWithoutRetry(t *testing.T) {
	loader := &fakeSpiderLoader{}
	jobs := &fakeJobStore{status: jobStatusFailed}
	c := newFakeConsumer(loader, jobs, 0)
	if err := c.HandleSpiderRefresh(context.Background(), mustSpiderTask(t, 13)); err != nil {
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
	jobs := &fakeJobStore{status: jobStatusFailed, requeued: true}
	c := newFakeConsumer(loader, jobs, 1)
	if err := c.HandleSpiderRefresh(context.Background(), mustSpiderTask(t, 14)); err != nil {
		t.Fatalf("HandleSpiderRefresh() error = %v", err)
	}
	if calls, _ := loader.stats(); calls != 1 {
		t.Fatalf("LoadData calls = %d, want 1", calls)
	}
	if jobs.requeueCalls != 1 {
		t.Fatalf("RequeueFailed calls = %d, want 1", jobs.requeueCalls)
	}
}

func TestHandleSpiderRefresh_TransientErrorPropagatesForRetry(t *testing.T) {
	transient := errors.New("dial tcp: i/o timeout")
	loader := &fakeSpiderLoader{err: transient}
	c := newFakeConsumer(loader, &fakeJobStore{status: jobStatusQueued}, 0)
	err := c.HandleSpiderRefresh(context.Background(), mustSpiderTask(t, 15))
	if !errors.Is(err, transient) {
		t.Fatalf("HandleSpiderRefresh() error = %v, want %v", err, transient)
	}
	if errors.Is(err, asynq.SkipRetry) {
		t.Fatalf("瞬态错误不应返回 SkipRetry，否则不会被指数退避重试")
	}
}

func TestHandleSpiderRefresh_PermanentErrorReturnsSkipRetry(t *testing.T) {
	loader := &fakeSpiderLoader{err: fmt.Errorf("%w：新账号返回 0 条", ErrRebindEmptyFetch)}
	c := newFakeConsumer(loader, &fakeJobStore{status: jobStatusQueued}, 0)
	err := c.HandleSpiderRefresh(context.Background(), mustSpiderTask(t, 16))
	if !errors.Is(err, asynq.SkipRetry) {
		t.Fatalf("HandleSpiderRefresh() error = %v, want SkipRetry", err)
	}
}

// TestHandleSpiderRefresh_SerializesDuplicateDeliveries 验证同一 job 的重复投递不会并发执行（At-Least-Once 幂等前提）。
func TestHandleSpiderRefresh_SerializesDuplicateDeliveries(t *testing.T) {
	block := make(chan struct{})
	loader := &fakeSpiderLoader{block: block}
	c := newFakeConsumer(loader, &fakeJobStore{status: jobStatusRunning}, 0)
	task := mustSpiderTask(t, 17)

	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = c.HandleSpiderRefresh(context.Background(), task)
		}()
	}
	// 等两个 goroutine 都进入 handler，再放行 LoadData。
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
