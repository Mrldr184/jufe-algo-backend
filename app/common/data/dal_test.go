package data

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cwxu-algo/app/common/utils"

	"github.com/redis/go-redis/v9"
)

// fakeCache 是最小内存版 cacheClient，用于覆盖命中 / 未命中 / 脏缓存 / Redis 故障分支。
type fakeCache struct {
	mu       sync.Mutex
	kv       map[string]string
	getErr   error
	setCalls int
	delCalls int
	lastTTL  time.Duration
	setErr   error
}

func newFakeCache() *fakeCache {
	return &fakeCache{kv: map[string]string{}}
}

func (f *fakeCache) Get(ctx context.Context, key string) *redis.StringCmd {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.getErr != nil {
		return redis.NewStringResult("", f.getErr)
	}
	val, ok := f.kv[key]
	if !ok {
		return redis.NewStringResult("", redis.Nil)
	}
	return redis.NewStringResult(val, nil)
}

func (f *fakeCache) Set(ctx context.Context, key string, value interface{}, expiration time.Duration) *redis.StatusCmd {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.setErr != nil {
		return redis.NewStatusResult("", f.setErr)
	}
	var encoded string
	switch v := value.(type) {
	case []byte:
		encoded = string(v)
	case string:
		encoded = v
	default:
		return redis.NewStatusResult("", fmt.Errorf("fakeCache: unsupported value type %T", value))
	}
	f.kv[key] = encoded
	f.setCalls++
	f.lastTTL = expiration
	return redis.NewStatusResult("OK", nil)
}

func (f *fakeCache) Del(ctx context.Context, keys ...string) *redis.IntCmd {
	f.mu.Lock()
	defer f.mu.Unlock()
	var removed int64
	for _, key := range keys {
		if _, ok := f.kv[key]; ok {
			delete(f.kv, key)
			removed++
		}
	}
	f.delCalls++
	return redis.NewIntResult(removed, nil)
}

func (f *fakeCache) counts() (setCalls, delCalls int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.setCalls, f.delCalls
}

func (f *fakeCache) get(key string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.kv[key]
	return v, ok
}

type cachedPayload struct {
	Days []string
}

func TestGetCacheDalWithTTL_CacheHitSkipsDB(t *testing.T) {
	cache := newFakeCache()
	encoded, err := utils.GobEncoder(&cachedPayload{Days: []string{"2026-01-01"}})
	if err != nil {
		t.Fatalf("GobEncoder() error = %v", err)
	}
	cache.kv["k:hit"] = string(encoded)

	dbCalls := 0
	got, hit, err := getCacheDalWithStore[cachedPayload](context.Background(), cache, "k:hit", time.Minute, func(data *cachedPayload) error {
		dbCalls++
		return nil
	})
	if err != nil {
		t.Fatalf("getCacheDalWithStore() error = %v", err)
	}
	if !hit || dbCalls != 0 {
		t.Fatalf("hit = %v, dbCalls = %d, want hit=true dbCalls=0", hit, dbCalls)
	}
	if len(got.Days) != 1 || got.Days[0] != "2026-01-01" {
		t.Fatalf("got = %+v", got)
	}
}

func TestGetCacheDalWithTTL_MissWritesBackWithFiniteTTL(t *testing.T) {
	cache := newFakeCache()
	ttl := 30 * time.Second
	dbCalls := 0
	dbFunc := func(data *cachedPayload) error {
		dbCalls++
		data.Days = []string{"2026-02-02"}
		return nil
	}

	got, hit, err := getCacheDalWithStore[cachedPayload](context.Background(), cache, "k:miss", ttl, dbFunc)
	if err != nil {
		t.Fatalf("first call error = %v", err)
	}
	if hit || dbCalls != 1 {
		t.Fatalf("hit = %v, dbCalls = %d, want hit=false dbCalls=1", hit, dbCalls)
	}
	if got.Days[0] != "2026-02-02" {
		t.Fatalf("got = %+v", got)
	}
	setCalls, _ := cache.counts()
	if setCalls != 1 || cache.lastTTL != ttl {
		t.Fatalf("setCalls = %d, lastTTL = %v, want 1 / %v", setCalls, cache.lastTTL, ttl)
	}

	// 第二次请求命中缓存，不再回源。
	_, hit, err = getCacheDalWithStore[cachedPayload](context.Background(), cache, "k:miss", ttl, dbFunc)
	if err != nil {
		t.Fatalf("second call error = %v", err)
	}
	if !hit || dbCalls != 1 {
		t.Fatalf("second call hit = %v, dbCalls = %d, want hit=true dbCalls=1", hit, dbCalls)
	}
}

func TestGetCacheDalWithTTL_DirtyCacheDeletedAndRefetched(t *testing.T) {
	cache := newFakeCache()
	cache.kv["k:dirty"] = "not-a-gob-payload"
	dbCalls := 0
	got, hit, err := getCacheDalWithStore[cachedPayload](context.Background(), cache, "k:dirty", time.Minute, func(data *cachedPayload) error {
		dbCalls++
		data.Days = []string{"fresh"}
		return nil
	})
	if err != nil {
		t.Fatalf("getCacheDalWithStore() error = %v (脏缓存必须降级回源而不是报错)", err)
	}
	if hit || dbCalls != 1 || got.Days[0] != "fresh" {
		t.Fatalf("hit = %v, dbCalls = %d, got = %+v", hit, dbCalls, got)
	}
	_, delCalls := cache.counts()
	if delCalls == 0 {
		t.Fatal("脏缓存必须被删除，避免每次请求都解析失败")
	}
	if _, ok := cache.get("k:dirty"); !ok {
		t.Fatal("回源后应重新写入有效缓存")
	}
}

func TestGetCacheDalWithTTL_DBErrorIsNotCached(t *testing.T) {
	cache := newFakeCache()
	wantErr := errors.New("db 连接失败")
	dbCalls := 0
	dbFunc := func(data *cachedPayload) error {
		dbCalls++
		return wantErr
	}

	_, _, err := getCacheDalWithStore[cachedPayload](context.Background(), cache, "k:err", time.Minute, dbFunc)
	if !errors.Is(err, wantErr) {
		t.Fatalf("error = %v, want %v（禁止吞错成假 0 缓存）", err, wantErr)
	}
	setCalls, _ := cache.counts()
	if setCalls != 0 {
		t.Fatalf("setCalls = %d, want 0（DB 出错不能写缓存）", setCalls)
	}
	// 失败不缓存，下一次仍会回源重试。
	if _, _, err = getCacheDalWithStore[cachedPayload](context.Background(), cache, "k:err", time.Minute, dbFunc); !errors.Is(err, wantErr) {
		t.Fatalf("second call error = %v, want %v", err, wantErr)
	}
	if dbCalls != 2 {
		t.Fatalf("dbCalls = %d, want 2（失败不应被缓存）", dbCalls)
	}
}

func TestGetCacheDalWithTTL_SingleflightDeduplicatesMisses(t *testing.T) {
	cache := newFakeCache()
	cache.getErr = errors.New("redis: connection refused") // 始终未命中，强制走回源路径
	var dbCalls int32

	dbFunc := func(data *cachedPayload) error {
		atomic.AddInt32(&dbCalls, 1)
		time.Sleep(200 * time.Millisecond) // 拉长回源窗口，保证并发请求能合并
		data.Days = []string{"once"}
		return nil
	}

	const goroutines = 16
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make([]error, goroutines)
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, _, errs[idx] = getCacheDalWithStore[cachedPayload](context.Background(), cache, "k:flight", time.Minute, dbFunc)
		}(i)
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("goroutine %d error = %v", i, err)
		}
	}
	if got := atomic.LoadInt32(&dbCalls); got != 1 {
		t.Fatalf("dbCalls = %d, want 1（singleflight 必须合并并发回源）", got)
	}
}

// BenchmarkGetCacheDalWithTTL_CacheHit 衡量命中路径的开销（不进入 singleflight）。
func BenchmarkGetCacheDalWithTTL_CacheHit(b *testing.B) {
	cache := newFakeCache()
	encoded, err := utils.GobEncoder(&cachedPayload{Days: []string{"2026-01-01"}})
	if err != nil {
		b.Fatalf("GobEncoder() error = %v", err)
	}
	cache.kv["bench:hit"] = string(encoded)
	dbFunc := func(*cachedPayload) error { return nil }

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, hit, err := getCacheDalWithStore[cachedPayload](context.Background(), cache, "bench:hit", time.Minute, dbFunc)
		if err != nil || !hit {
			b.Fatalf("hit=%v err=%v", hit, err)
		}
	}
}

// BenchmarkGetCacheDalWithTTL_MissSingleflight64 模拟热点缓存过期瞬间的 64 并发：
// 每轮只有 1 次 DB 回源（singleflight 合并），用于证明防击穿生效。
func BenchmarkGetCacheDalWithTTL_MissSingleflight64(b *testing.B) {
	const concurrency = 64
	var dbCalls int64
	dbFunc := func(data *cachedPayload) error {
		atomic.AddInt64(&dbCalls, 1)
		time.Sleep(time.Millisecond) // 模拟 DB 延迟，保证并发窗口重叠
		data.Days = []string{"2026-01-01"}
		return nil
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		// 每轮独立 key，确保每轮都是真实未命中。
		cache := newFakeCache()
		key := fmt.Sprintf("bench:miss:%d", i)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for j := 0; j < concurrency; j++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, _, _ = getCacheDalWithStore[cachedPayload](context.Background(), cache, key, time.Minute, dbFunc)
			}()
		}
		close(start)
		wg.Wait()
	}
	if got := atomic.LoadInt64(&dbCalls); got != int64(b.N) {
		b.Fatalf("dbCalls = %d, want %d（每轮 64 并发只允许 1 次回源）", got, b.N)
	}
}

func TestGetCacheDalWithTTL_NilClientDegradesToDB(t *testing.T) {
	dbCalls := 0
	got, hit, err := getCacheDalWithStore[cachedPayload](context.Background(), nil, "k:nil", time.Minute, func(data *cachedPayload) error {
		dbCalls++
		data.Days = []string{"direct"}
		return nil
	})
	if err != nil || hit || dbCalls != 1 || got.Days[0] != "direct" {
		t.Fatalf("err=%v hit=%v dbCalls=%d got=%+v", err, hit, dbCalls, got)
	}
}
